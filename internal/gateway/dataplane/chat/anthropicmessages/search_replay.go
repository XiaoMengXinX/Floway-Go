package anthropicmessages

import (
	"slices"
	"strings"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	js "github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
)

func exactKeys(o *j.Object, keys ...string) bool {
	if o.Len() != len(keys) {
		return false
	}
	for _, k := range keys {
		if !o.Has(k) {
			return false
		}
	}
	return true
}

func decodeResult(s string) *j.Array {
	o := object(chat.DecodeBase64URLJSON(s))
	a, ok := o.Array("content")
	if !ok || !exactKeys(o, "content") {
		return nil
	}
	for _, v := range a.Items() {
		b := object(v)
		if _, ok := b.String("text"); !ok || b.Field("type") != "text" {
			return nil
		}
	}
	return a
}

const (
	resultIndex = "search_result_index"
	startIndex  = "start_block_index"
	endIndex    = "end_block_index"
)

func decodeCitation(s string) *j.Object {
	o := object(chat.DecodeBase64URLJSON(s))
	if !exactKeys(o, resultIndex, startIndex, endIndex) {
		return nil
	}
	i, ok := j.ReadSafeInteger(o.Field(resultIndex))
	start, sok := j.ReadSafeInteger(o.Field(startIndex))
	end, eok := j.ReadSafeInteger(o.Field(endIndex))
	if !ok || !sok || !eok || i < 0 || start < 0 || end < start {
		return nil
	}
	return citationIndexes(i, start, end)
}

func citationIndexes(i, start, end int64) *j.Object {
	return j.NewObject(j.M(resultIndex, j.Int(i)), j.M(startIndex, j.Int(start)), j.M(endIndex, j.Int(end)))
}

func encodeSearchPayload(o *j.Object) (string, error) { return chat.EncodeBase64URLJSON(o) }
func upstreamID(id string) string {
	if strings.HasPrefix(id, "srvtoolu_") {
		return id[3:]
	}
	return id
}

func nativeID(id string) string {
	if strings.HasPrefix(id, "toolu_") {
		return "srv" + id
	}
	return id
}

func isSearchError(o *j.Object) bool {
	return o.Field("type") == "web_search_tool_result_error" && slices.Contains(wire.WebSearchErrorCodes, str(o, "error_code"))
}

func upstreamResult(r *j.Object) *j.Object {
	content := decodeResult(str(r, "encrypted_content"))
	if content == nil {
		return nil
	}
	return j.NewObject(j.M("type", "search_result"),
		j.M("source", r.Field("url")),
		j.M("title", r.Field("title")),
		j.M("content", content),
		j.M("citations", j.NewObject(j.M("enabled", true))))
}

func decodeToolResult(b *j.Object) *j.Object {
	if isSearchError(child(b, "content")) {
		return nil
	}
	a, ok := b.Array("content")
	if !ok {
		return nil
	}
	content := j.NewArray()
	for _, v := range a.Items() {
		r := upstreamResult(object(v))
		if r == nil {
			return nil
		}
		content.Append(r)
	}
	return j.NewObject(j.M("type", "tool_result"), j.M("tool_use_id", upstreamID(str(b, "tool_use_id"))), j.M("content", content))
}

func ownedResults(blocks *j.Array) map[string]*j.Object {
	uses := map[string]bool{}
	for _, v := range blocks.Items() {
		b := object(v)
		if b.Field("type") == "server_tool_use" && b.Field("name") == searchName {
			uses[str(b, "id")] = true
		}
	}
	owned := map[string]*j.Object{}
	for _, v := range blocks.Items() {
		b := object(v)
		id := str(b, "tool_use_id")
		if b.Field("type") == "web_search_tool_result" && uses[id] {
			if result := decodeToolResult(b); result != nil {
				owned[id] = result
			}
		}
	}
	return owned
}

func citedText(o *j.Object) any {
	if v := o.Field("cited_text"); js.Truthy(v) {
		return v
	}
	return ""
}

func replayCitation(value any) any {
	c := object(value)
	if c.Field("type") != "web_search_result_location" {
		return value
	}
	indices := decodeCitation(str(c, "encrypted_index"))
	if indices == nil {
		return value
	}
	out := j.NewObject(j.M("cited_text", citedText(c)), j.M("type", "search_result_location"), j.M("source", c.Field("url")), j.M("title", c.Field("title")))
	out.Assign(indices)
	return out
}

func validateReplay(messages *j.Array) error {
	for _, v := range messages.Items() {
		m := object(v)
		role := m.Field("role")
		if role != "user" && role != "assistant" {
			continue
		}
		content := m.Field("content")
		if role == "user" && !present(content) {
			value := "undefined"
			if content == nil {
				value = "null"
			}
			return j.TypeErrorf("Cannot read properties of %s (reading 'flatMap')", value)
		}
		if role == "user" && !j.IsText(content) && array(content) == nil {
			return j.TypeErrorf("content.flatMap is not a function")
		}
		for _, item := range array(content).Items() {
			if item == nil {
				return j.TypeErrorf("Cannot read properties of null (reading 'type')")
			}
			b := object(item)
			var nested *j.Array
			if role == "user" && b.Field("type") == "tool_result" {
				nested, _ = b.Array("content")
			}
			if role == "assistant" && b.Field("type") == "text" && js.Truthy(b.Field("citations")) {
				nested, _ = b.Array("citations")
				if nested == nil {
					return j.TypeErrorf("block.citations.map is not a function")
				}
			}
			if slices.Contains(nested.Items(), nil) {
				return j.TypeErrorf("Cannot read properties of null (reading 'type')")
			}
		}
	}
	return nil
}

func hasOwnedMarkers(messages *j.Array) bool {
	for _, v := range messages.Items() {
		m := object(v)
		if m.Field("role") != "assistant" {
			continue
		}
		a, _ := m.Array("content")
		if len(ownedResults(a)) != 0 {
			return true
		}
		for _, v := range a.Items() {
			b := object(v)
			if b.Field("type") != "text" {
				continue
			}
			for _, c := range array(b.Field("citations")).Items() {
				if replayCitation(c) != c {
					return true
				}
			}
		}
	}
	return false
}

func (s *searchState) recordForeign(blocks *j.Array) (results int) {
	for _, v := range blocks.Items() {
		b := object(v)
		if b.Field("type") != "tool_result" {
			continue
		}
		results++
		for _, item := range array(b.Field("content")).Items() {
			if object(item).Field("type") == "search_result" {
				s.ownership = append(s.ownership, "foreign")
			}
		}
	}
	return results
}

func (s *searchState) replay(messages *j.Array) *j.Array {
	out := j.NewArray()
	pending := j.NewArray()
	var prior int64
	for _, v := range messages.Items() {
		m := object(v)
		blocks, _ := m.Array("content")
		if m.Field("role") == "user" {
			results := s.recordForeign(blocks)
			if results == 0 || results != blocks.Len() {
				prior = 0
			}
			if pending.Len() > 0 && results > 0 {
				pending.Append(blocks.Items()...)
				out.Append(userMessage(pending))
				pending = j.NewArray()
				continue
			}
		}
		if pending.Len() != 0 {
			out.Append(userMessage(pending))
			pending = j.NewArray()
		}
		if blocks == nil || m.Field("role") != "assistant" {
			out.Append(m)
			continue
		}
		owned := ownedResults(blocks)
		written := map[string]bool{}
		content := j.NewArray()
		for _, item := range blocks.Items() {
			b := object(item)
			switch b.Field("type") {
			case "server_tool_use":
				caller := child(b, "caller").Field("type")
				if b.Field("name") == searchName && (!present(caller) || caller == "direct") {
					prior++
				}
				id := str(b, "id")
				if result := owned[id]; result != nil {
					b = j.NewObject(j.M("type", "tool_use"), j.M("id", upstreamID(id)), j.M("name", b.Field("name")), j.M("input", b.Field("input")))
				}
			case "web_search_tool_result":
				id := str(b, "tool_use_id")
				if result := owned[id]; result != nil {
					if !written[id] {
						written[id] = true
						pending.Append(result)
						for range array(result.Field("content")).Items() {
							s.ownership = append(s.ownership, "owned")
						}
					}
					continue
				}
			case "text":
				if js.Truthy(b.Field("citations")) {
					citations := j.NewArray()
					for _, c := range array(b.Field("citations")).Items() {
						citations.Append(replayCitation(c))
					}
					b = j.NewObject(j.M("type", "text"), j.M("text", b.Field("text")), j.M("citations", citations))
				}
			}
			content.Append(b)
		}
		out.Append(j.NewObject(j.M("role", "assistant"), j.M("content", content)))
	}
	if pending.Len() > 0 {
		out.Append(userMessage(pending))
	}
	if s.remainingUses != nil {
		*s.remainingUses -= prior
	}
	return out
}
