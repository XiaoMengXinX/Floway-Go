package openaichatcompletions

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const (
	opaqueDomain   = "openai-chat-completions.reasoning_opaque"
	detailDomain   = "openai-chat-completions.reasoning_details.reasoning.encrypted.data"
	thinkingDomain = "openai-chat-completions.thinking_blocks.redacted_thinking.data"
)

var reasoningFields = []string{"reasoning_text", "reasoning_content", "reasoning", "reasoning_details", "reasoning_items", "thinking_blocks"}

type arrayAffinityCarrier struct{ field, entry, domain string }

var arrayAffinityCarriers = [...]arrayAffinityCarrier{
	{"reasoning_details", "reasoning.encrypted", detailDomain},
	{"thinking_blocks", "redacted_thinking", thinkingDomain},
}

func (c arrayAffinityCarrier) matches(v any) bool {
	o, ok := v.(*j.Object)
	if !ok || o == nil {
		return false
	}
	_, ok = o.String("data")
	return ok && o.Field("type") == c.entry
}
func IsEncryptedReasoningDetail(v any) bool { return arrayAffinityCarriers[0].matches(v) }

func hasReasoning(m *j.Object) bool {
	for _, key := range reasoningFields {
		v := m.Field(key)
		if j.IsText(v) {
			if j.IsTextNonEmpty(v) {
				return true
			}
			continue
		}
		if a, ok := v.(*j.Array); ok && a.Len() == 0 {
			continue
		}
		if v != nil && v != j.Undefined {
			return true
		}
	}
	return false
}

type messageAffinity struct {
	reasoning bool
	blobs     []chat.DecodedAffinityBlob
}

func unwrapMessage(m *j.Object, codec *chat.AffinityCodec) (*j.Object, messageAffinity, error) {
	var state messageAffinity
	out := m
	if value, ok := m.String("reasoning_opaque"); ok {
		d, err := codec.Unwrap(value, opaqueDomain)
		if err != nil {
			return nil, state, err
		}
		state.blobs = append(state.blobs, d)
		if d.Kind == "owned" {
			out = chat.WithOpaqueBlobAffinity(m, chat.OpaqueBlobAffinitySlots{"reasoning_opaque": chat.ToOpaqueBlobAffinity(d)})
		}
	}
	for _, carrier := range arrayAffinityCarriers {
		details := array(m, carrier.field)
		mapped := details
		for i, v := range details.All() {
			if !carrier.matches(v) {
				continue
			}
			detail := object(v)
			d, err := codec.Unwrap(text(detail, "data"), carrier.domain)
			if err != nil {
				return nil, state, err
			}
			state.blobs = append(state.blobs, d)
			if d.Kind == "owned" {
				if mapped == details {
					mapped = details.ShallowCopy()
				}
				mapped.Set(i, chat.WithOpaqueBlobAffinity(detail, chat.OpaqueBlobAffinitySlots{"data": chat.ToOpaqueBlobAffinity(d)}))
			}
		}
		if mapped != details {
			if out == m {
				out = m.ShallowCopy()
			}
			out.Set(carrier.field, mapped)
		}
	}
	if out != m {
		state.reasoning = hasReasoning(m)
	}
	return out, state, nil
}

func UnwrapAffinity(payload *j.Object, codec *chat.AffinityCodec) (chat.AffinityUnwrapResult, error) {
	messages, ok := payload.Array("messages")
	if !ok {
		_, err := protocol.ReadableObject(payload.Field("messages"), "entries")
		if err == nil {
			err = j.TypeErrorf("payload.messages.entries is not a function or its return value is not iterable")
		}
		return chat.AffinityUnwrapResult{}, err
	}
	var states []messageAffinity
	out := messages
	for i, v := range messages.All() {
		m, err := protocol.ReadableObject(v, "role")
		if err != nil {
			return chat.AffinityUnwrapResult{}, err
		}
		if m.Field("role") != "assistant" {
			continue
		}
		updated, state, err := unwrapMessage(m, codec)
		if err != nil {
			return chat.AffinityUnwrapResult{}, err
		}
		if updated == m {
			continue
		}
		if out == messages {
			out = messages.ShallowCopy()
		}
		out.Set(i, updated)
		states = append(states, state)
	}
	if out == messages {
		return chat.AffinityUnwrapResult{Payload: payload, Analysis: chat.AcceptAllAffinityAnalysis}, nil
	}
	analysis := chat.DefineAffinityAnalysis(nil, func(candidate catalog.ModelCandidate) chat.CandidateAffinityRanking {
		preferred, degrades := true, false
		for _, m := range states {
			for _, blob := range m.blobs {
				projection := chat.ProjectOptionalAffinityBlob(blob, candidate)
				preferred = preferred && projection.Preferred
				if projection.Degrades || m.reasoning && chat.IsIncompatibleAffinityProjection(projection) {
					degrades = true
				}
			}
		}
		return chat.CandidateAffinityRanking{Kind: "accepted", Degrades: degrades, Preferred: &preferred}
	})
	updated := payload.ShallowCopy()
	updated.Set("messages", out)
	return chat.AffinityUnwrapResult{Payload: updated, Analysis: analysis}, nil
}

func hasAssistantAffinityAnnotation(m *j.Object) bool {
	if m.Field("role") != "assistant" {
		return false
	}
	if chat.HasOpaqueBlobAffinity(m) {
		return true
	}
	for _, carrier := range arrayAffinityCarriers {
		for _, v := range array(m, carrier.field).All() {
			if carrier.matches(v) && chat.HasOpaqueBlobAffinity(object(v)) {
				return true
			}
		}
	}
	return false
}

func projectMessage(m *j.Object, target shared.OpaqueBlobIdentity) (*j.Object, error) {
	out := chat.StripOpaqueBlobAffinity(m)
	if out == m {
		out = m.ShallowCopy()
	}
	incompatible := false
	if slot := chat.ReadOpaqueBlobAffinitySlots(m)["reasoning_opaque"]; slot != nil {
		projection := chat.ProjectOpaqueBlobForTarget(slot, target)
		incompatible = projection.Incompatible
		if projection.Kind == "remove" {
			out.Delete("reasoning_opaque")
		} else {
			out.Set("reasoning_opaque", projection.Value)
		}
	}
	for _, carrier := range arrayAffinityCarriers {
		details := array(m, carrier.field)
		if details.Len() == 0 {
			continue
		}
		mapped := j.NewArray()
		changed := false
		for _, v := range details.All() {
			if !carrier.matches(v) {
				mapped.Append(v)
				continue
			}
			d := object(v)
			slot := chat.ReadOpaqueBlobAffinitySlots(d)["data"]
			if slot == nil {
				mapped.Append(v)
				continue
			}
			changed = true
			projection := chat.ProjectOpaqueBlobForTarget(slot, target)
			incompatible = incompatible || projection.Incompatible
			if projection.Kind == "preserve" {
				projected := chat.StripOpaqueBlobAffinity(d)
				projected.Set("data", projection.Value)
				mapped.Append(projected)
			}
		}
		if changed {
			if mapped.Len() == 0 {
				out.Delete(carrier.field)
			} else {
				out.Set(carrier.field, mapped)
			}
		}
	}
	if incompatible {
		out.Delete("reasoning_opaque")
		for _, key := range reasoningFields {
			out.Delete(key)
		}
	}
	return out, nil
}

func ProjectAffinityIngress(payload *j.Object, target shared.OpaqueBlobIdentity) (*j.Object, error) {
	messages := array(payload, "messages")
	out := messages
	for i, v := range messages.All() {
		m := object(v)
		if !hasAssistantAffinityAnnotation(m) {
			continue
		}
		mapped, err := projectMessage(m, target)
		if err != nil {
			return nil, err
		}
		if out == messages {
			out = messages.ShallowCopy()
		}
		out.Set(i, mapped)
	}
	if out == messages {
		return payload, nil
	}
	updated := payload.ShallowCopy()
	updated.Set("messages", out)
	return updated, nil
}
