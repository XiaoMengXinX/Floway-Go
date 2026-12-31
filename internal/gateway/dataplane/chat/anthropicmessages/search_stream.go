package anthropicmessages

import (
	"context"
	"errors"
	"fmt"
	"strings"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
)

const maxQueryLength = 1000

var emptyUsageDelta = wire.UsageDelta(wire.NewUsage(nil, j.Int(0)))

func nativeCitation(c *j.Object, ownership []string) (*j.Object, error) {
	if c.Field("type") != "search_result_location" {
		return c, nil
	}
	i, ok := j.ReadSafeInteger(c.Field(resultIndex))
	start, sok := j.ReadSafeInteger(c.Field(startIndex))
	end, eok := j.ReadSafeInteger(c.Field(endIndex))
	if !ok || !sok || !eok || i < 0 || i >= int64(len(ownership)) || ownership[i] != "owned" {
		return c, nil
	}
	encoded, err := encodeSearchPayload(citationIndexes(i, start, end))
	if err != nil {
		return nil, err
	}
	return j.NewObject(j.M("cited_text", citedText(c)), j.M("type", "web_search_result_location"), j.M("url", c.Field("source")), j.M("title", c.Field("title")), j.M("encrypted_index", encoded)), nil
}

func (s *searchState) startCitations(e *j.Object) (*j.Object, error) {
	b := child(e, "content_block")
	a, _ := b.Array("citations")
	if b.Field("type") != "text" || a.Len() == 0 {
		return e, nil
	}
	out := j.NewArray()
	for _, v := range a.Items() {
		c, err := nativeCitation(object(v), s.ownership)
		if err != nil {
			return nil, err
		}
		out.Append(c)
	}
	return with(e, "content_block", with(b, "citations", out)), nil
}

func (s *searchState) deltaCitations(e *j.Object) (*j.Object, error) {
	d := child(e, "delta")
	if d.Field("type") != "citations_delta" {
		return e, nil
	}
	c, err := nativeCitation(child(d, "citation"), s.ownership)
	if err != nil {
		return nil, err
	}
	return with(e, "delta", j.NewObject(j.M("type", "citations_delta"), j.M("citation", c))), nil
}

func serverUse(id, query string) *j.Object {
	return j.NewObject(j.M("caller", j.NewObject(j.M("type", "direct"))),
		j.M("type", "server_tool_use"),
		j.M("id", nativeID(id)),
		j.M("name", searchName),
		j.M("input", j.NewObject(j.M("query", query))))
}

func nativeResult(item *j.Object) (*j.Object, error) {
	encoded, err := encodeSearchPayload(j.NewObject(j.M("content", item.Field("content"))))
	if err != nil {
		return nil, err
	}
	age := item.Field("pageAge")
	if !present(age) {
		age = nil
	}
	return j.NewObject(j.M("type", "web_search_result"), j.M("url", item.Field("source")), j.M("title", item.Field("title")), j.M("encrypted_content", encoded), j.M("page_age", age)), nil
}

func toolResult(id string, content any) *j.Object {
	return j.NewObject(j.M("caller", j.NewObject(j.M("type", "direct"))),
		j.M("type", "web_search_tool_result"),
		j.M("tool_use_id", nativeID(id)),
		j.M("content", content))
}

func errorResult(id, code string) *j.Object {
	return toolResult(id, j.NewObject(j.M("type", "web_search_tool_result_error"), j.M("error_code", code)))
}

func backendResult(result websearch.SearchOutcome, id string) (*j.Object, error) {
	if result.Status == websearch.SearchFailed {
		return errorResult(id, result.Error.Code), nil
	}
	content := j.NewArray()
	for _, hit := range result.Hits {
		r, err := nativeResult(hit.Object())
		if err != nil {
			return nil, err
		}
		content.Append(r)
	}
	return toolResult(id, content), nil
}

type searchBlock struct {
	index                   int64
	kind, id                string
	initialQuery            string
	excluded, hasInputDelta bool
	input                   strings.Builder
}

type searchStream struct {
	searchState
	search                     searchFunc
	offset, executed           int64
	intercepted, excluded      int64
	answer, clientTool, failed bool
	blocks                     map[int64]*searchBlock
	active                     *searchBlock
	deferred                   []*j.Object
}

func (s *searchStream) execute(ctx context.Context, id, query string) (*j.Object, error) {
	if s.mode != "active" {
		return nil, errors.New("web-search shim entered intercept path without active state.")
	}
	switch {
	case s.remainingUses != nil && s.intercepted > *s.remainingUses:
		return errorResult(id, "max_uses_exceeded"), nil
	case query == "":
		return errorResult(id, "invalid_tool_input"), nil
	case j.UTF16Len(query) > maxQueryLength:
		return errorResult(id, "query_too_long"), nil
	}
	q := j.NewObject(j.M("query", query))
	q.Assign(s.filters)
	result, err := s.search(ctx, q)
	if ctx.Err() != nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if result.Status != websearch.SearchSkipped {
		s.executed++
	}
	return backendResult(result, id)
}

func (s *searchStream) stopSearch(ctx context.Context, b *searchBlock, y p.Yield[*j.Object]) error {
	if ctx.Err() != nil {
		return nil
	}
	q := b.initialQuery
	if b.hasInputDelta {
		v, _ := j.Parse(b.input.String())
		q = j.Trim(str(object(v), "query"))
	}
	s.intercepted++
	y.Ok(blockStart(b.index, serverUse(b.id, q)))
	if ctx.Err() != nil {
		return nil
	}
	y.Ok(blockStop(b.index))
	if ctx.Err() != nil {
		return nil
	}
	result, err := s.execute(ctx, b.id, q)
	if err != nil {
		return err
	}
	if result == nil || ctx.Err() != nil {
		return nil
	}
	result.Delete("caller")
	y.Ok(blockStart(b.index+1, result))
	if ctx.Err() != nil {
		return nil
	}
	y.Ok(blockStop(b.index + 1))
	s.offset++
	s.active = nil
	return nil
}

func (s *searchStream) messageDelta(e *j.Object) *j.Object {
	delta := child(e, "delta")
	if s.excluded > 0 && s.intercepted == 0 && !s.answer {
		s.failed = true
		return errorEvent("api_error", "Upstream model only invoked disallowed web_search tool calls and produced no answer.", nil)
	}
	if s.intercepted > 0 {
		reason := "pause_turn"
		if s.clientTool {
			reason = "tool_use"
		}
		delta = with(delta, "stop_reason", reason)
	} else if s.mode == "excluded" && !s.clientTool && delta.Field("stop_reason") == "tool_use" {
		delta = with(delta, "stop_reason", "end_turn")
	}
	usage := child(e, "usage")
	if usage == nil {
		usage = emptyUsageDelta
	}
	if s.executed > 0 {
		fetched := child(usage, "server_tool_use").Field("web_fetch_requests")
		if !present(fetched) {
			fetched = j.Int(0)
		}
		usage = with(usage, "server_tool_use", j.NewObject(j.M("web_search_requests", j.Int(s.executed)), j.M("web_fetch_requests", fetched)))
	}
	return j.NewObject(j.M("type", "message_delta"), j.M("delta", delta), j.M("usage", usage))
}

func (s *searchStream) handle(ctx context.Context, e *j.Object, y p.Yield[*j.Object]) error {
	if s.failed {
		return nil
	}
	kind := str(e, "type")
	if s.active != nil && kind != "error" && kind != "ping" {
		i, ok := j.ReadSafeInteger(e.Field("index"))
		if (kind != "content_block_delta" && kind != "content_block_stop") || !ok || s.blocks[i] != s.active {
			s.deferred = append(s.deferred, e)
			return nil
		}
	}
	switch kind {
	case "content_block_start":
		i, err := blockIndex(e, kind)
		if err != nil {
			return err
		}
		if s.blocks[i] != nil {
			return fmt.Errorf("upstream Anthropic Messages SSE opened content block %d twice.", i)
		}
		block := child(e, "content_block")
		b := &searchBlock{index: i + s.offset, kind: str(block, "type"), id: str(block, "id")}
		s.blocks[i] = b
		if b.kind == "tool_use" {
			if block.Field("name") == searchName {
				switch s.mode {
				case "active":
					b.initialQuery = j.Trim(str(child(block, "input"), "query"))
					s.active = b
					return nil
				case "excluded":
					b.excluded = true
					s.offset--
					s.excluded++
					return nil
				}
			}
			s.clientTool = true
		}
		if b.kind != "thinking" && b.kind != "redacted_thinking" {
			s.answer = true
		}
		e, err = s.startCitations(e)
		if err != nil {
			return err
		}
		e = with(e, "index", j.Int(b.index))
	case "content_block_delta", "content_block_stop":
		i, err := blockIndex(e, kind)
		if err != nil {
			return err
		}
		b := s.blocks[i]
		if b == nil {
			return fmt.Errorf("upstream Anthropic Messages SSE emitted %s for unopened block %d.", kind, i)
		}
		if kind == "content_block_stop" {
			delete(s.blocks, i)
		}
		if b.excluded {
			return nil
		}
		if kind == "content_block_stop" {
			if b == s.active {
				return s.stopSearch(ctx, b, y)
			}
			e = blockStop(b.index)
		} else {
			if b == s.active {
				d := child(e, "delta")
				if d.Field("type") == "input_json_delta" {
					b.hasInputDelta = true
					b.input.WriteString(str(d, "partial_json"))
				}
				return nil
			}
			if b.kind == "text" {
				e, err = s.deltaCitations(e)
				if err != nil {
					return err
				}
			}
			e = with(e, "index", j.Int(b.index))
		}
	case "message_delta":
		e = s.messageDelta(e)
	case "error":
		s.deferred = nil
		s.failed = true
	}
	y.Ok(e)
	return nil
}

func (s *searchStream) accept(ctx context.Context, e *j.Object, y p.Yield[*j.Object]) error {
	if ctx.Err() != nil {
		return nil
	}
	if err := s.handle(ctx, e, y); err != nil {
		return err
	}
	if ctx.Err() != nil || s.active != nil {
		return nil
	}
	// A deferred search may close during replay. Its queue precedes the
	// unprocessed tail, including deltas for blocks still waiting to open.
	queue := s.deferred
	s.deferred = nil
	for len(queue) > 0 && ctx.Err() == nil {
		e := queue[0]
		queue = queue[1:]
		if err := s.handle(ctx, e, y); err != nil {
			return err
		}
		if s.active == nil && len(s.deferred) > 0 {
			queue = append(s.deferred, queue...)
			s.deferred = nil
		}
	}
	return nil
}

func rewriteSearchStream(scope *p.StageScope, source chat.EventStream, state searchState, search searchFunc) (chat.EventStream, error) {
	if state.mode == "active" && search == nil {
		return chat.EventStream{}, errors.New("Active messages web-search rewrite requires a search backend.")
	}
	return p.NewStream(scope, p.StreamOptions{MoveResources: []p.Resource{source}}, func(ctx context.Context, producer *p.StageScope, y p.Yield[*j.Object]) error {
		reader, err := source.Open(producer)
		if err != nil {
			return err
		}
		defer reader.Discard()
		s := searchStream{searchState: state, search: search, blocks: map[int64]*searchBlock{}}
		if ctx.Err() != nil {
			return nil
		}
		for item, err := range reader.AllContext(ctx) {
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				return err
			}
			if item.Err != nil {
				if !s.failed {
					y(item)
				}
				return nil
			}
			if err := s.accept(ctx, item.Value, y); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return nil
			}
		}
		if !s.failed && ctx.Err() == nil && (s.active != nil || len(s.deferred) > 0) {
			return errors.New("intercepted web search ended before its content block closed.")
		}
		return nil
	})
}
