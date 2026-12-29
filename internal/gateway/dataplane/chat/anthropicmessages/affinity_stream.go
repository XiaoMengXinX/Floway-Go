package anthropicmessages

import (
	"context"
	"slices"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func wrapResponse(call *p.Call, wrap func(chat.EventStream) (chat.EventStream, error)) (p.Record, error) {
	res, err := call.Wait()
	if err != nil {
		return p.Record{}, err
	}
	r := core.Response.Get(res)
	if !r.OK() {
		return res, nil
	}
	source, _ := p.AsStream[*j.Object](r.Value.Body)
	stream, err := wrap(source)
	if err != nil {
		return p.Record{}, err
	}
	return res.With(core.Response.Of(core.OperationOK(r.Value.Head, stream))), nil
}

var responseEdge = p.Edge{Needs: common.GatewayCoreResponse, Provides: common.GatewayCoreResponse}
var affinityStage = p.MustStep(p.StepDef{Name: "gateway:anthropic-messages:stamp-affinity-egress",
	Request: p.Edge{Needs: p.Spec{common.Candidate.Required(), core.Upstream.Required(), core.RequestModel.Required()}}, Response: responseEdge,
	Execute: func(_ context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		return wrapResponse(s.Next(req), func(source chat.EventStream) (chat.EventStream, error) {
			codec, err := chat.AffinityCodecFor(p.ServicesOf[*common.GatewayServices](s).Auth)
			if err != nil {
				return chat.EventStream{}, err
			}
			identity := chat.NewAffinityIdentity(core.Upstream.Get(req), core.RequestModel.Get(req), common.Candidate.Get(req).Rules)
			return wrapAffinity(&s.StageScope, source, chat.AffinityEgressOptions{Codec: codec, Affinity: identity})
		})
	}})

func blockStart(i int64, b *j.Object) *j.Object {
	return j.NewObject(j.M("type", "content_block_start"), j.M("index", j.Int(i)), j.M("content_block", b))
}

func blockStop(i int64) *j.Object {
	return j.NewObject(j.M("type", "content_block_stop"), j.M("index", j.Int(i)))
}

func isSignature(e *j.Object) bool {
	return e.Field("type") == "content_block_delta" && child(e, "delta").Field("type") == "signature_delta"
}

func blockIndex(e *j.Object, kind string) (int64, error) {
	return j.RequireNonNegativeSafeInteger(e.Field("index"), "Anthropic "+kind+" index")
}

type affinityBlock struct {
	thinking bool
	initial  *string
	event    *j.Object
}

type affinityStream struct {
	chat.AffinityEgressOptions
	open   map[int64]*affinityBlock
	order  []int64
	seen   bool
	offset int64
}

func wrapAffinity(s *p.StageScope, source chat.EventStream, opts chat.AffinityEgressOptions) (chat.EventStream, error) {
	state := affinityStream{AffinityEgressOptions: opts, open: map[int64]*affinityBlock{}}
	return p.TransformStream(s, source, state.transform)
}

func (a *affinityStream) prefix(out *p.Emitter[*j.Object]) error {
	if a.offset != 0 {
		return nil
	}
	data, err := a.Codec.Wrap(nil, a.Affinity, redactedDomain, chat.AffinityWrapOptions{})
	if err != nil {
		return err
	}
	out.Emit(blockStart(0, j.NewObject(j.M("type", "redacted_thinking"), j.M("data", data))))
	out.Emit(blockStop(0))
	a.offset = 1
	return nil
}

func (a *affinityStream) signature(i int64, b *affinityBlock, out *p.Emitter[*j.Object]) error {
	if b.event == nil && b.initial == nil {
		return nil
	}
	e := b.event
	value := b.initial
	if e == nil {
		e = j.NewObject(j.M("type", "content_block_delta"), j.M("index", j.Int(i)), j.M("delta", j.NewObject(j.M("type", "signature_delta"))))
	} else {
		value = new(str(child(e, "delta"), "signature"))
	}
	wrapped, err := a.Codec.Wrap(value, a.Affinity, signatureDomain, chat.AffinityWrapOptions{})
	if err != nil {
		return err
	}
	out.Emit(signatureEvent(e, i+a.offset, wrapped, b.thinking))
	return nil
}
func signatureEvent(e *j.Object, index int64, wrapped string, delayed bool) *j.Object {
	next := e.ShallowCopy()
	delta := child(e, "delta").ShallowCopy()
	if delayed {
		next.Delete("index")
		next.Delete("delta")
		delta.Delete("signature")
	}
	delta.Set("signature", wrapped)
	next.Set("index", j.Int(index))
	next.Set("delta", delta)
	return next
}

func (a *affinityStream) transform(e *j.Object, out *p.Emitter[*j.Object]) error {
	kind := str(e, "type")
	switch kind {
	case "content_block_start", "content_block_stop", "content_block_delta":
		label := kind
		if isSignature(e) {
			label = "signature_delta"
		}
		i, err := blockIndex(e, label)
		if err != nil {
			return err
		}
		b := a.open[i]
		switch kind {
		case "content_block_start":
			block := child(e, "content_block")
			if b == nil {
				a.order = append(a.order, i)
			}
			b = &affinityBlock{thinking: thinking(block)}
			a.open[i] = b
			if sig, ok := block.String("signature"); ok && b.thinking {
				b.initial = &sig
			}
			if block.Field("type") == "redacted_thinking" {
				var value *string
				if data, ok := block.String("data"); ok {
					value = &data
				}
				wrapped, err := a.Codec.Wrap(value, a.Affinity, redactedDomain, chat.AffinityWrapOptions{})
				if err != nil {
					return err
				}
				e = with(e, "content_block", with(block, "data", wrapped))
			} else if !a.seen && b.initial == nil {
				if err := a.prefix(out); err != nil {
					return err
				}
			}
			a.seen = true
		case "content_block_delta":
			if isSignature(e) {
				if b != nil && b.thinking {
					b.event = e
					return nil
				}
				return a.signature(i, &affinityBlock{event: e}, out)
			}
		case "content_block_stop":
			if b != nil {
				if err := a.signature(i, b, out); err != nil {
					return err
				}
				delete(a.open, i)
				pos := slices.Index(a.order, i)
				a.order = slices.Delete(a.order, pos, pos+1)
			}
		}
		if kind == "content_block_start" || a.offset != 0 {
			e = with(e, "index", j.Int(i+a.offset))
		}
	case "message_delta", "message_stop":
		if kind == "message_stop" || present(child(e, "delta").Field("stop_reason")) {
			for _, i := range a.order {
				if err := a.signature(i, a.open[i], out); err != nil {
					return err
				}
			}
			clear(a.open)
			a.order = nil
			if !a.seen {
				if err := a.prefix(out); err != nil {
					return err
				}
			}
		}
	}
	out.Emit(e)
	return nil
}
