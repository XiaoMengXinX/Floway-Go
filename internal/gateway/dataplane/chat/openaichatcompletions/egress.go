package openaichatcompletions

import (
	"context"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func optionalChunkField(key string) bool {
	switch key {
	case "id", "object", "created", "model", "choices":
		return false
	}
	return true
}

func eventWithChoices(event *j.Object, choices *j.Array, extras bool) *j.Object {
	keys := [...]string{"id", "object", "created", "model"}
	capacity := len(keys) + 1
	if extras {
		capacity = max(capacity, event.Len())
	}
	out := j.NewObjectWithCapacity(capacity)
	for _, k := range keys {
		out.Set(k, event.Field(k))
	}
	out.Define("choices", choices)
	if extras {
		for k, v := range event.All() {
			if optionalChunkField(k) {
				out.Define(k, v)
			}
		}
	}
	return out
}

func hasOptionalChunkFields(event *j.Object) bool {
	for k := range event.All() {
		if optionalChunkField(k) {
			return true
		}
	}
	return false
}

func wrapArrayAffinity(delta *j.Object, carrier arrayAffinityCarrier, options chat.AffinityEgressOptions) error {
	details := array(delta, carrier.field)
	var indices []int
	for i, v := range details.All() {
		if carrier.matches(v) {
			indices = append(indices, i)
		}
	}
	if len(indices) == 0 {
		return nil
	}
	out := details.ShallowCopy()
	err := wrapBatch(len(indices), func(n int) error {
		i := indices[n]
		detail := object(details.At(i)).ShallowCopy()
		value := text(detail, "data")
		wrapped, err := options.Codec.Wrap(&value, options.Affinity, carrier.domain, chat.AffinityWrapOptions{})
		if err != nil {
			return err
		}
		detail.Set("data", wrapped)
		out.Set(i, detail)
		return nil
	})
	if err == nil {
		delta.Set(carrier.field, out)
	}
	return err
}

func wrapBatch(n int, wrap func(int) error) error {
	if n == 1 {
		return wrap(0)
	}
	results := make(chan error, n)
	for i := range n {
		go func() { results <- wrap(i) }()
	}
	for range n {
		if err := <-results; err != nil {
			return err
		}
	}
	return nil
}

type choiceState struct {
	index  j.Value
	opaque *string
	closed bool
}

type egressStream struct {
	options chat.AffinityEgressOptions
	mode    string
	choices map[int64]*choiceState
	order   []int64
}

func (s *egressStream) carriers(event *j.Object, states []*choiceState) (*j.Object, error) {
	out := make([]any, len(states))
	err := wrapBatch(len(states), func(i int) error {
		state := states[i]
		value, err := s.options.Codec.Wrap(state.opaque, s.options.Affinity, opaqueDomain, chat.AffinityWrapOptions{})
		if err != nil {
			return err
		}
		out[i] = j.NewObject(j.M("index", state.index), j.M("delta", j.NewObject(j.M("reasoning_opaque", value))), j.M("finish_reason", nil))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return eventWithChoices(event, j.NewArray(out...), false), nil
}

func visibleChoice(choice *j.Object, size int, index j.Value, delta *j.Object) *j.Object {
	out := j.NewObjectWithCapacity(size)
	out.Define("index", index)
	if size > 3 {
		for k, value := range choice.All() {
			switch k {
			case "index", "delta", "finish_reason":
			default:
				out.Define(k, value)
			}
		}
	}
	out.Define("delta", delta)
	out.Define("finish_reason", nil)
	return out
}

func (s *egressStream) emit(event *j.Object, yield p.Yield[*j.Object]) error {
	choices, ok := event.Array("choices")
	if !ok {
		if value, isString := event.Field("choices").(string); isString {
			if value == "" {
				choices = j.NewArray()
			} else {
				_, err := j.RequireNonNegativeSafeInteger(j.Undefined, "Chat Completions choice index")
				return err
			}
		} else {
			return j.TypeErrorf("event.choices is not iterable")
		}
	}
	var visible []any
	var finished []*choiceState
	var end []any
	for _, v := range choices.All() {
		choice, err := protocol.ReadableObject(v, "index")
		if err != nil {
			return err
		}
		index, err := j.RequireNonNegativeSafeInteger(choice.Field("index"), "Chat Completions choice index")
		if err != nil {
			return err
		}
		state := s.choices[index]
		if state == nil {
			s.order = append(s.order, index)
		}
		if state == nil || state.closed {
			state = &choiceState{index: j.Int(index)}
			s.choices[index] = state
		}
		source := choice.Field("delta")
		if source == nil || source == j.Undefined {
			return j.TypeErrorf("Cannot destructure property 'reasoning_opaque' of 'sourceDelta' as it is %s.", protocol.StringOf(source))
		}
		delta, _ := jsvalue.OwnProperties(source)
		originalDelta := delta
		synthesize := s.mode != "thinking_blocks"
		if opaque, present := delta.Get("reasoning_opaque"); present {
			value, valid := opaque.(string)
			if synthesize || valid {
				delta = delta.ShallowCopyWithout("reasoning_opaque")
				if valid {
					state.opaque = new(value)
				}
			}
		}
		for _, carrier := range arrayAffinityCarriers {
			if delta.Has(carrier.field) {
				delta = delta.ShallowCopy()
				if err := wrapArrayAffinity(delta, carrier, s.options); err != nil {
					return err
				}
			}
		}
		reason, hasReason := choice.Get("finish_reason")
		size := choice.Len()
		if !hasReason {
			size++
		}
		terminal := wire.IsTerminalFinishReason(reason)
		if terminal && !synthesize && state.opaque == nil {
			if delta == originalDelta {
				delta = delta.ShallowCopy()
			}
			state.closed = true
			frame := visibleChoice(choice, size, state.index, delta)
			frame.Set("finish_reason", reason)
			visible = append(visible, frame)
			continue
		}
		if size > 3 || delta.Len() > 0 {
			if delta == originalDelta {
				delta = delta.ShallowCopy()
			}
			visible = append(visible, visibleChoice(choice, size, state.index, delta))
		}
		if wire.IsTerminalFinishReason(reason) {
			finished = append(finished, state)
			end = append(end, j.NewObject(j.M("index", state.index), j.M("delta", j.NewObject()), j.M("finish_reason", reason)))
		}
	}
	if len(visible) > 0 || choices.Len() == 0 || hasOptionalChunkFields(event) {
		yield.Ok(eventWithChoices(event, j.NewArray(visible...), true))
	}
	if len(finished) > 0 {
		carrier, err := s.carriers(event, finished)
		if err != nil {
			return err
		}
		yield.Ok(carrier)
		for _, state := range finished {
			state.closed = true
		}
		yield.Ok(eventWithChoices(event, j.NewArray(end...), false))
	}
	return nil
}

func wrapAffinityEgress(scope *p.StageScope, source chat.EventStream, options chat.AffinityEgressOptions) (chat.EventStream, error) {
	return wrapAffinityEgressMode(scope, source, options, "")
}
func wrapAffinityEgressMode(scope *p.StageScope, source chat.EventStream, options chat.AffinityEgressOptions, mode string) (chat.EventStream, error) {
	return p.NewStream(scope, p.StreamOptions{MoveResources: []p.Resource{source}}, func(ctx context.Context, producer *p.StageScope, yield p.Yield[*j.Object]) (resultErr error) {
		reader, err := source.Open(producer)
		if err != nil {
			return err
		}
		defer func() {
			if err := reader.Discard(); err != nil {
				resultErr = err
			}
		}()
		stream := egressStream{options: options, mode: mode, choices: make(map[int64]*choiceState)}
		var last *j.Object
		failed := false
		for item, err := range reader.All() {
			if err != nil {
				return err
			}
			if item.Err != nil {
				yield(item)
				return nil
			}
			if wire.IsErrorEvent(item.Value) {
				failed = true
				yield(item)
				continue
			}
			last = item.Value
			if err := stream.emit(last, yield); err != nil {
				return err
			}
		}
		if !failed && ctx.Err() == nil && last != nil {
			var pending []*choiceState
			for _, index := range stream.order {
				if state := stream.choices[index]; !state.closed && (mode != "thinking_blocks" || state.opaque != nil) {
					pending = append(pending, state)
				}
			}
			if len(pending) > 0 {
				carrier, err := stream.carriers(last, pending)
				if err != nil {
					return err
				}
				yield.Ok(carrier)
			}
		}
		return nil
	})
}

// Disabled round-trip sidecars cannot expose unwrapped provider-bound data.
// Otherwise preserve the upstream frame verbatim (including empty chunks,
// extra fields and terminal positions), without the affinity reassembly.
func scrubDisabledSidecarDelta(delta *j.Object) *j.Object {
	out := delta
	copyDelta := func() {
		if out == delta {
			out = delta.ShallowCopy()
		}
	}
	if delta.Has("reasoning_opaque") {
		copyDelta()
		out.Delete("reasoning_opaque")
	}
	for _, carrier := range arrayAffinityCarriers {
		if !delta.Has(carrier.field) {
			continue
		}
		entries, ok := delta.Array(carrier.field)
		if !ok {
			copyDelta()
			out.Delete(carrier.field)
			continue
		}
		var kept *j.Array
		for i, v := range entries.All() {
			entry, isObject := v.(*j.Object)
			// Malformed entries are not safe to forward as disabled sidecars. A
			// protected discriminator must be removed even if its data is not a string.
			remove := !isObject || entry == nil || entry.Field("type") == carrier.entry
			if remove {
				if kept == nil {
					kept = j.NewArray()
					for pos := 0; pos < i; pos++ {
						kept.Append(entries.At(pos))
					}
				}
			} else if kept != nil {
				kept.Append(v)
			}
		}
		if kept != nil {
			copyDelta()
			if kept.Len() == 0 {
				out.Delete(carrier.field)
			} else {
				out.Set(carrier.field, kept)
			}
		}
	}
	return out
}
func scrubDisabledSidecarEvent(event *j.Object) *j.Object {
	choices, ok := event.Array("choices")
	if !ok {
		return event
	}
	mapped := choices
	for i, value := range choices.All() {
		choice, ok := value.(*j.Object)
		if !ok || choice == nil {
			continue
		}
		delta, ok := choice.Object("delta")
		if !ok {
			continue
		}
		clean := scrubDisabledSidecarDelta(delta)
		if clean == delta {
			continue
		}
		if mapped == choices {
			mapped = choices.ShallowCopy()
		}
		out := choice.ShallowCopy()
		out.Set("delta", clean)
		mapped.Set(i, out)
	}
	if mapped == choices {
		return event
	}
	out := event.ShallowCopy()
	out.Set("choices", mapped)
	return out
}
func wrapDisabledSidecarEgress(scope *p.StageScope, source chat.EventStream) (chat.EventStream, error) {
	return p.NewStream(scope, p.StreamOptions{MoveResources: []p.Resource{source}}, func(ctx context.Context, producer *p.StageScope, yield p.Yield[*j.Object]) (resultErr error) {
		reader, err := source.Open(producer)
		if err != nil {
			return err
		}
		defer func() {
			if e := reader.Discard(); e != nil {
				resultErr = e
			}
		}()
		for item, e := range reader.AllContext(ctx) {
			if e != nil {
				return e
			}
			if item.Err != nil {
				yield(item)
				return nil
			}
			if item.Value != nil {
				item.Value = scrubDisabledSidecarEvent(item.Value)
			}
			yield(item)
		}
		return nil
	})
}

var StampAffinityEgressStage = p.MustStep(p.StepDef{
	Name:    prefix + ":stamp-affinity-egress",
	Request: p.Edge{Needs: p.Spec{common.Candidate.Required(), core.Upstream.Required(), core.RequestModel.Required()}}, Response: responseEdge,
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		return wrapResponse(scope.Next(req), func(source chat.EventStream) (chat.EventStream, error) {
			auth := p.ServicesOf[*common.GatewayServices](scope).Auth
			mode := ""
			if auth != nil && auth.ClientSettings != nil {
				mode = auth.ClientSettings.OpenAIChatCompletionsRoundTripSidecar.Value
			}
			if mode == "off" {
				return wrapDisabledSidecarEgress(&scope.StageScope, source)
			}
			codec, err := chat.AffinityCodecFor(auth)
			if err != nil {
				return chat.EventStream{}, err
			}
			identity := chat.NewAffinityIdentity(core.Upstream.Get(req), core.RequestModel.Get(req), common.Candidate.Get(req).Rules)
			return wrapAffinityEgressMode(&scope.StageScope, source, chat.AffinityEgressOptions{Codec: codec, Affinity: identity}, mode)
		})
	},
})
