package anthropicmessages

import (
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	up "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const (
	signatureDomain = "anthropic-messages.thinking.signature"
	redactedDomain  = "anthropic-messages.redacted_thinking.data"
)

func thinking(v any) bool { return object(v).Field("type") == "thinking" }
func carrierSlot(b *j.Object) (string, string) {
	switch b.Field("type") {
	case "thinking":
		if str(b, "signature") != "" {
			return "signature", signatureDomain
		}
	case "redacted_thinking":
		return "data", redactedDomain
	}
	return "", ""
}

func unwrapAffinity(payload *j.Object, codec *chat.AffinityCodec) (chat.AffinityUnwrapResult, error) {
	var empty chat.AffinityUnwrapResult
	messages, ok := payload.Array("messages")
	if !ok {
		if _, err := protocol.ReadableObject(payload.Field("messages"), "entries"); err != nil {
			return empty, err
		}
		return empty, j.TypeErrorf("payload.messages.entries is not a function or its return value is not iterable")
	}
	decoded := map[int]map[int]chat.DecodedAffinityBlob{}
	updated := messages
	for i, v := range messages.Items() {
		m, err := protocol.ReadableObject(v, "role")
		if err != nil {
			return empty, err
		}
		if m.Field("role") != "assistant" {
			continue
		}
		blocks, _ := m.Array("content")
		next := blocks
		for k, item := range blocks.Items() {
			b, err := protocol.ReadableObject(item, "type")
			if err != nil {
				return empty, err
			}
			slot, domain := carrierSlot(b)
			if slot == "" {
				continue
			}
			value, ok := b.String(slot)
			if !ok {
				return empty, j.TypeErrorf("Cannot destructure property 'length' of 'value' as it is %s.", protocol.StringOf(b.Field(slot)))
			}
			blob, err := codec.Unwrap(value, domain)
			if err != nil {
				return empty, err
			}
			if decoded[i] == nil {
				decoded[i] = map[int]chat.DecodedAffinityBlob{}
			}
			decoded[i][k] = blob
			if blob.Kind == "owned" {
				if next == blocks {
					next = blocks.ShallowCopy()
				}
				next.Set(k, chat.WithOpaqueBlobAffinity(b, chat.OpaqueBlobAffinitySlots{slot: chat.ToOpaqueBlobAffinity(blob)}))
			}
		}
		if next != blocks {
			if updated == messages {
				updated = messages.ShallowCopy()
			}
			updated.Set(i, with(m, "content", next))
		}
	}
	if updated == messages {
		return chat.AffinityUnwrapResult{Payload: payload, Analysis: chat.AcceptAllAffinityAnalysis}, nil
	}
	analysis := chat.DefineAffinityAnalysis(nil, func(c catalog.ModelCandidate) chat.CandidateAffinityRanking {
		preferred, degrades := true, false
		for i, blobs := range decoded {
			blocks, ok := object(updated.At(i)).Array("content")
			if !ok {
				panic(errors.New("Anthropic Messages affinity expected content blocks"))
			}
			projections := map[int]chat.AffinityProjection{}
			for k, blob := range blobs {
				proj := chat.ProjectOptionalAffinityBlob(blob, c)
				projections[k] = proj
				preferred = preferred && proj.Preferred
				degrades = degrades || proj.Kind == "remove" && proj.Degrades
			}
			if len(chat.IncompatibleReasoningParts(blocks.Items(), projections, thinking)) > 0 {
				degrades = true
			}
		}
		return chat.CandidateAffinityRanking{Kind: "accepted", Preferred: &preferred, Degrades: degrades}
	})
	return chat.AffinityUnwrapResult{Payload: with(payload, "messages", updated), Analysis: analysis}, nil
}

func projectMessage(m *j.Object, target up.OpaqueBlobIdentity) *j.Object {
	if m.Field("role") != "assistant" {
		return m
	}
	blocks, _ := m.Array("content")
	projections := map[int]chat.AffinityProjection{}
	annotated := false
	for i, v := range blocks.Items() {
		b := object(v)
		slot, _ := carrierSlot(b)
		if a := chat.ReadOpaqueBlobAffinitySlots(b)[slot]; a != nil {
			projections[i] = chat.ProjectOpaqueBlobForTarget(a, target)
			annotated = true
		} else if slot == "signature" {
			projections[i] = chat.AffinityProjection{Kind: "preserve"}
		}
	}
	if !annotated {
		return m
	}
	drop := chat.IncompatibleReasoningParts(blocks.Items(), projections, thinking)
	out := j.NewArray()
	for i, v := range blocks.Items() {
		if drop[i] {
			continue
		}
		b := object(v)
		if !chat.HasOpaqueBlobAffinity(b) {
			out.Append(v)
			continue
		}
		slot, _ := carrierSlot(b)
		b = chat.StripOpaqueBlobAffinity(b)
		if proj := projections[i]; proj.Kind == "preserve" {
			b.Set(slot, proj.Value)
		} else if slot == "data" {
			continue
		} else {
			b.Delete(slot)
		}
		out.Append(b)
	}
	if out.Len() == 0 {
		return nil
	}
	return with(m, "content", out)
}

func projectAffinity(payload *j.Object, target up.OpaqueBlobIdentity) (*j.Object, error) {
	messages, _ := payload.Array("messages")
	var out *j.Array
	for i, v := range messages.Items() {
		m := object(v)
		next := projectMessage(m, target)
		if out == nil && next != m {
			out = j.NewArray(messages.Items()[:i:i]...)
		}
		if out != nil && next != nil {
			out.Append(next)
		}
	}
	if out == nil {
		return payload, nil
	}
	return with(payload, "messages", out), nil
}
