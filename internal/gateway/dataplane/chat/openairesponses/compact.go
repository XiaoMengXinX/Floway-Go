package openairesponses

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	api "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/google/uuid"
)

// Summarization instructions from openai/codex (Apache-2.0).
const (
	summarizationPrompt = `You are performing a CONTEXT CHECKPOINT COMPACTION. Create a handoff summary for another LLM that will resume the task.

Include:
- Current progress and key decisions made
- Important context, constraints, or user preferences
- What remains to be done (clear next steps)
- Any critical data, examples, or references needed to continue

Be concise, structured, and focused on helping the next LLM seamlessly continue the work.`
	cacheSharingPrompt = summarizationPrompt + "\n\nDo not call any tools while writing this summary; respond with text only."
	summaryPrefix      = "Another language model started to solve this problem and produced a summary of its thinking process. You also have access to the state of the tools that were used by that language model. Use this to build on the work that has already been done and avoid duplicating work. Here is the summary produced by the other language model, use the information in this summary to assist with your own analysis:"
	repeatPrefix       = "Repeat the following text exactly, which may contain a compaction summary, character for character."
	repeatSuffix       = "Output only the exact summary text, with no preface, explanation, markdown fence, or changes."
)

func isShimPayload(a *j.Array) bool {
	if a == nil {
		return false
	}
	for _, v := range a.All() {
		o, _ := v.(*j.Object)
		if _, ok := o.String("type"); !ok {
			return false
		}
	}
	return true
}
func shimPayload(item *j.Object) *j.Array {
	if api.IsCompactionItem(item) {
		if s, ok := item.String("encrypted_content"); ok {
			a, _ := chat.DecodeBase64URLJSON(s).(*j.Array)
			if isShimPayload(a) {
				return a
			}
		}
	}
	return nil
}
func isShimItem(item *j.Object) bool { return shimPayload(item) != nil }
func summaryMessage(role, text string) *j.Object {
	return j.NewObject(j.M("type", "message"), j.M("role", role), j.M("content", j.NewArray(j.NewObject(j.M("type", "input_text"), j.M("text", text)))))
}
func encodeShim(text string) (string, error) {
	return chat.EncodeBase64URLJSON(j.NewArray(summaryMessage("user", text)))
}
func expandShimItems(payload *j.Object) *j.Object {
	input := arr(payload, "input")
	var out *j.Array
	for i, v := range input.All() {
		if a := shimPayload(v.(*j.Object)); a != nil {
			if out == nil {
				out = j.NewArray(input.Items()[:i:i]...)
			}
			out.Append(a.Items()...)
		} else if out != nil {
			out.Append(v)
		}
	}
	if out == nil {
		return payload
	}
	return with(payload, "input", out)
}
func hasTrigger(input *j.Array) bool {
	for _, v := range input.All() {
		if v.(*j.Object).Field("type") == "compaction_trigger" {
			return true
		}
	}
	return false
}
func summaryText(items *j.Array) (string, error) {
	var b strings.Builder
	for _, v := range items.All() {
		item := v.(*j.Object)
		if item.Field("type") != "message" {
			continue
		}
		content := arr(item, "content")
		if content == nil {
			if _, ok := item.String("content"); ok {
				continue
			}
			return "", j.TypeErrorf("item.content is not iterable")
		}
		for _, part := range content.All() {
			o, _ := part.(*j.Object)
			if o.Field("type") == "output_text" {
				if v := o.Field("text"); !nullish(v) {
					text, err := protocol.ToString(v)
					if err != nil {
						return "", err
					}
					b.WriteString(text)
				}
			}
		}
	}
	return b.String(), nil
}
func compactWarning() string {
	return "Floway: OpenAI Responses compact shim cache-sharing summarization returned no assistant text; retrying with the legacy system-prompt summarizer"
}
func compactEnvelope(id, text string, upstream *j.Object) (*j.Object, error) {
	encoded, err := encodeShim(summaryPrefix + "\n" + text)
	if err != nil {
		return nil, err
	}
	r := with(upstream, "id", "resp_compact_shim_"+uuid.NewString())
	r.Set("object", "response.compaction")
	r.Set("output", j.NewArray(j.NewObject(j.M("type", "compaction"), j.M("id", id), j.M("encrypted_content", encoded))))
	return r, nil
}
func missingCompactionUsage() error {
	return &core.ContractError{Message: "OpenAI Responses compaction upstream reported no token usage; the compaction resource requires it", Status: 200, ContentType: new("application/json")}
}
func completeCompaction(r *j.Object, at int64) (*j.Object, error) {
	u := r.Field("usage")
	if nullish(u) {
		return nil, missingCompactionUsage()
	}
	out := with(r, "object", "response.compaction")
	out.Set("created_at", j.Int(at))
	out.Set("usage", completeUsage(u))
	return out, nil
}
func collectResult(s *p.StageScope, stream chat.EventStream) (*j.Object, error) {
	reader, err := stream.Open(s)
	if err != nil {
		return nil, err
	}
	defer reader.Discard()
	a := api.NewEventAccumulator()
	for item, err := range reader.All() {
		if err != nil {
			return nil, err
		}
		if item.Err != nil {
			if c.IsAbortedOperationStreamError(item.Err) {
				return nil, &core.OperationError{Kind: core.FailureAborted, Cause: c.AbortedOperationStreamReason(item.Err)}
			}
			return nil, c.OperationStreamErrorToError(item.Err)
		}
		if err = a.Accept(item.Value); err != nil {
			return nil, err
		}
	}
	v, err := a.Result()
	if err != nil {
		return nil, err
	}
	return v.(*j.Object), nil
}
func syntheticStream(s *p.StageScope, result *j.Object, terminal string) (chat.EventStream, error) {
	return p.NewStream(s, p.StreamOptions{}, func(ctx context.Context, _ *p.StageScope, yield p.Yield[*j.Object]) error {
		events, err := api.ResultToEvents(result, api.ExpandOptions{GenericItems: true, Terminal: terminal})
		if err != nil {
			return err
		}
		for _, event := range events {
			if ctx.Err() != nil {
				return nil
			}
			yield.Ok(event)
		}
		return nil
	})
}

type compactTurn struct {
	record p.Record
	result *j.Object
	text   string
}
type generateSummary func(*j.Object) (compactTurn, error)

func collectSummary(s *p.StepScope, req p.Record) (compactTurn, error) {
	call := s.Next(req)
	defer s.Cancel(call)
	record, err := call.Wait()
	turn := compactTurn{record: record}
	if err != nil {
		return turn, err
	}
	r := core.Response.Get(record)
	if !r.OK() {
		return turn, nil
	}
	stream, _ := p.AsStream[*j.Object](r.Value.Body)
	turn.result, err = collectResult(&s.StageScope, stream)
	if failure, ok := err.(*core.OperationError); ok && failure.Kind == core.FailureAborted {
		turn.record = record.With(core.Response.Of(p.Err[core.OperationResponse](failure)))
		return turn, nil
	}
	if err == nil {
		turn.text, err = summaryText(arr(turn.result, "output"))
	}
	return turn, err
}
func simulatedCompaction(original *j.Object, run generateSummary, warn func(string)) (compactTurn, error) {
	history := j.NewArray()
	for _, v := range arr(original, "input").All() {
		if v.(*j.Object).Field("type") != "compaction_trigger" {
			history.Append(v)
		}
	}
	generate := func(input *j.Array) (compactTurn, error) {
		payload := with(original, "input", input)
		payload.Set("store", false)
		return run(payload)
	}
	input := history.ShallowCopy()
	input.Append(summaryMessage("user", cacheSharingPrompt))
	turn, err := generate(input)
	if err != nil || turn.result == nil {
		return turn, err
	}
	if j.Trim(turn.text) == "" {
		warn(compactWarning())
		first := turn
		input = j.NewArray(summaryMessage("system", summarizationPrompt))
		input.Append(history.Items()...)
		input.Append(summaryMessage("user", "<system-reminder>Produce the handoff summary now per the instructions above.</system-reminder>"))
		turn, err = generate(input)
		if err != nil || turn.result == nil {
			return turn, err
		}
		if j.Trim(turn.text) == "" {
			return turn, errors.New("OpenAI Responses compact shim: the summarization turn closed no assistant text to summarize")
		}
		u, err := SumUsage(obj(first.result, "usage"), obj(turn.result, "usage"))
		if err != nil {
			return turn, err
		}
		turn.result = withUsage(turn.result, u)
	}
	turn.result, err = compactEnvelope(api.GenerateItemID(api.CompactionItem), turn.text, turn.result)
	return turn, err
}
func withUsage(r, u *j.Object) *j.Object {
	if u == nil {
		return r
	}
	return with(r, "usage", u)
}
func decryptCompaction(native compactTurn, run generateSummary) (compactTurn, error) {
	output := j.NewArray()
	usage := obj(native.result, "usage")
	found := false
	for _, v := range arr(native.result, "output").All() {
		item := v.(*j.Object)
		if _, ok := item.String("encrypted_content"); !ok || !api.IsCompactionItem(item) {
			output.Append(v)
			continue
		}
		found = true
		payload := j.NewObject(j.M("input", j.NewArray(summaryMessage("system", repeatPrefix), item, summaryMessage("system", repeatSuffix))), j.M("store", false))
		turn, err := run(payload)
		if err != nil || turn.result == nil {
			return turn, err
		}
		if turn.text == "" {
			return turn, errors.New("OpenAI Responses compact decryption: the replay turn closed no assistant text")
		}
		usage, err = SumUsage(usage, obj(turn.result, "usage"))
		if err != nil {
			return turn, err
		}
		encoded, err := encodeShim(turn.text)
		if err != nil {
			return turn, err
		}
		output.Append(with(item, "encrypted_content", encoded))
		native.record = native.record.Without(c.UpstreamTranslation)
		if meta, ok := c.UpstreamTranslation.Lookup(turn.record); ok {
			native.record = native.record.With(c.UpstreamTranslation.Of(meta))
		}
	}
	if !found {
		return compactTurn{}, errors.New("OpenAI Responses compact decryption: native compaction returned no compaction output item")
	}
	native.result = withUsage(with(native.result, "output", output), usage)
	return native, nil
}
func compactSlots() p.Spec { return c.GatewayCoreResponse.With(c.UpstreamTranslation.Optional()) }

var compactStage = p.MustStep(p.StepDef{Name: baseName + ":shim-compact",
	Request:  p.Edge{Needs: modelPayload.With(core.Action.Required()), Provides: payloadSpec.With(core.Action.Required())},
	Response: p.Edge{Needs: compactSlots(), Provides: compactSlots()}, ShortCircuit: compactSlots(),
	Execute: func(_ context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		payload := expandShimItems(core.ObjectPayload.Get(req))
		action := core.Action.Get(req)
		if action != core.ActionCompact && !hasTrigger(arr(payload, "input")) {
			return nextPayload(s, req, payload)
		}
		model := core.RequestModel.Get(req)
		target, err := TargetPicker.Pick(obj(model, "endpoints"))
		if err != nil {
			return p.Record{}, err
		}
		mode := "shim"
		if target == op {
			mode = str(obj(model, "options"), "openaiResponsesCompaction")
		}
		generate := func(body *j.Object) (compactTurn, error) {
			return collectSummary(s, req.With(core.ObjectPayload.Of(body), core.Action.Of(core.ActionGenerate)))
		}
		var turn compactTurn
		terminal := ""
		switch mode {
		case "native":
			return nextPayload(s, req, payload)
		case "shim":
			turn, err = simulatedCompaction(payload, generate, func(m string) { fmt.Fprintln(os.Stderr, m) })
		default:
			turn, err = collectSummary(s, req.With(core.ObjectPayload.Of(payload)))
			if err == nil && turn.result != nil {
				turn, err = decryptCompaction(turn, generate)
			}
			if action == core.ActionCompact {
				terminal = "response.completed"
			}
		}
		if err != nil {
			return p.Record{}, err
		}
		if turn.result == nil {
			return turn.record, nil
		}
		stream, err := syntheticStream(&s.StageScope, turn.result, terminal)
		if err != nil {
			return p.Record{}, err
		}
		head := core.Response.Get(turn.record).Value.Head
		return turn.record.With(core.Response.Of(core.OperationOK(head, stream))), nil
	}})
