package openairesponses

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"sync"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	api "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func canCarry(item *j.Object) bool {
	switch canonicalItemType(item) {
	case "reasoning", "program", "agent_message":
		return true
	case "compaction":
		return !isShimItem(item)
	}
	return false
}
func canCarryValue(item any) bool {
	o, ok := item.(*j.Object)
	return ok && o != nil && canCarry(o)
}
func inOperatorError(value string) error {
	return j.TypeErrorf("Cannot use 'in' operator to search for 'encrypted_content' in %s", value)
}
func opaqueSlotsFor(item any) ([]opaqueSlot, error) {
	if o, ok := item.(*j.Object); ok {
		if o == nil {
			return nil, inOperatorError("null")
		}
		return opaqueSlots(o)
	}
	switch value := item.(type) {
	case *j.Array:
		return nil, nil
	case j.Number:
		if value.IsRaw() {
			return nil, nil
		}
		return nil, inOperatorError(value.String())
	case string:
		return nil, inOperatorError(value)
	case bool:
		return nil, inOperatorError(strconv.FormatBool(value))
	}
	if item == nil {
		return nil, inOperatorError("null")
	}
	if item == j.Undefined {
		return nil, inOperatorError("undefined")
	}
	return nil, nil
}
func sequenceOffset(e *j.Object, offset int64) *j.Object {
	if n, ok := j.ReadSafeInteger(e.Field("sequence_number")); ok && offset != 0 {
		return with(e, "sequence_number", j.Int(n+offset))
	}
	return e
}
func replaceSlots(item *j.Object, slots []opaqueSlot) *j.Object {
	out := item.ShallowCopy()
	var parts *j.Array
	for _, slot := range slots {
		if slot.part < 0 {
			out.Set(slot.key, slot.value)
			continue
		}
		if parts == nil {
			parts = arr(item, "content").ShallowCopy()
			out.Set("content", parts)
		}
		parts.Set(slot.part, with(parts.At(slot.part).(*j.Object), "encrypted_content", slot.value))
	}
	return out
}

type carrierKey struct {
	index       int64
	slot, value string
	natural     bool
}
type affinityWriter struct {
	options chat.AffinityEgressOptions
	cache   map[carrierKey]string
	first   *int64
	carry   bool
	prefix  *j.Object
	offset  int64
}

func newAffinityWriter(opts chat.AffinityEgressOptions) *affinityWriter {
	return &affinityWriter{options: opts, cache: map[carrierKey]string{}}
}
func (w *affinityWriter) wrapItem(item any, index int64) (any, error) {
	slots, err := opaqueSlotsFor(item)
	if err != nil {
		return nil, err
	}
	if len(slots) == 0 {
		return item, nil
	}
	object := item.(*j.Object)
	errs := make([]error, len(slots))
	keys := make([]carrierKey, len(slots))
	var wg sync.WaitGroup
	for i, slot := range slots {
		k := carrierKey{index, slot.key, slot.value, true}
		keys[i] = k
		if cached, ok := w.cache[k]; ok {
			slots[i].value = cached
			continue
		}
		wg.Go(func() {
			slots[i].value, errs[i] = w.options.Codec.Wrap(&slot.value, w.options.Affinity, carrierDomain(object, slot.key), chat.AffinityWrapOptions{})
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			return nil, err
		}
		w.cache[keys[i]] = slots[i].value
	}
	return replaceSlots(object, slots), nil
}
func (w *affinityWriter) ensureCarrier(item any, index int64) (any, error) {
	slots, err := opaqueSlotsFor(item)
	if err != nil {
		return nil, err
	}
	if len(slots) > 0 {
		return item, nil
	}
	if !canCarryValue(item) {
		rawType, err := jsProperty(item, "type")
		if err != nil {
			return nil, err
		}
		text, err := protocol.ToString(rawType)
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("OpenAI Responses item type %s cannot carry affinity", text)
	}
	object := item.(*j.Object)
	key := "encrypted_content"
	var parts *j.Array
	switch object.Field("type") {
	case "program":
		key = "fingerprint"
	case "agent_message":
		parts = arr(object, "content")
		if parts != nil {
			key = partKey(parts.Len())
		}
	}
	k := carrierKey{index: index, slot: key}
	value, ok := w.cache[k]
	if !ok {
		var err error
		value, err = w.options.Codec.Wrap(nil, w.options.Affinity, carrierDomain(object, key), chat.AffinityWrapOptions{})
		if err != nil {
			return nil, err
		}
		w.cache[k] = value
	}
	if parts != nil {
		a := parts.ShallowCopy()
		a.Append(j.NewObject(j.M("type", "encrypted_content"), j.M("encrypted_content", value)))
		return with(object, "content", a), nil
	}
	return with(object, key, value), nil
}
func (w *affinityWriter) start(item any, index int64, e *j.Object, out *p.Emitter[*j.Object]) error {
	if w.first != nil {
		return nil
	}
	w.first = &index
	w.carry = canCarryValue(item)
	if w.carry {
		return nil
	}
	prefix := j.NewObject(j.M("type", "reasoning"), j.M("id", api.GenerateItemID(api.ReasoningItem)), j.M("summary", j.NewArray()))
	blob, err := w.options.Codec.Wrap(nil, w.options.Affinity, carrierDomain(prefix, "encrypted_content"), chat.AffinityWrapOptions{SyntheticItem: true})
	if err != nil {
		return err
	}
	w.prefix = with(prefix, "encrypted_content", blob)
	emit := func(typ string, item *j.Object) {
		event := j.NewObject(j.M("type", typ), j.M("output_index", j.Int(index)), j.M("item", item))
		if n, ok := j.ReadSafeInteger(e.Field("sequence_number")); ok {
			event.Set("sequence_number", j.Int(n+w.offset))
		}
		w.offset++
		out.Emit(event)
	}
	emit("response.output_item.added", prefix)
	emit("response.output_item.done", w.prefix)
	return nil
}
func (w *affinityWriter) event(e *j.Object, out *p.Emitter[*j.Object]) error {
	typ := str(e, "type")
	switch {
	case typ == "response.output_item.added" || typ == "response.output_item.done":
		index, err := outputIndex(e)
		if err != nil {
			return err
		}
		item, err := w.wrapItem(e.Field("item"), index)
		if err != nil {
			return err
		}
		if err = w.start(item, index, e, out); err != nil {
			return err
		}
		if typ == "response.output_item.done" && index == *w.first && w.carry {
			item, err = w.ensureCarrier(item, index)
			if err != nil {
				return err
			}
		}
		e = with(e, "item", item)
	case lifecycle(typ):
		rawResponse := e.Field("response")
		if nullish(rawResponse) {
			kind := "undefined"
			if rawResponse == nil {
				kind = "null"
			}
			return j.TypeErrorf("Cannot read properties of %s (reading 'output')", kind)
		}
		response, _ := rawResponse.(*j.Object)
		if response == nil {
			return j.TypeErrorf("Cannot read properties of undefined (reading 'map')")
		}
		rawOutput := response.Field("output")
		if nullish(rawOutput) {
			kind := "undefined"
			if rawOutput == nil {
				kind = "null"
			}
			return j.TypeErrorf("Cannot read properties of %s (reading 'map')", kind)
		}
		items, ok := rawOutput.(*j.Array)
		if !ok {
			return j.TypeErrorf("response.output.map is not a function")
		}
		output := j.NewArray()
		for i, v := range items.All() {
			item, err := w.wrapItem(v, int64(i))
			if err != nil {
				return err
			}
			output.Append(item)
		}
		final := typ == "response.completed" || typ == "response.incomplete"
		if w.first == nil && (final || (typ == "response.created" || typ == "response.in_progress") && output.Len() != 0) {
			first := any(j.Undefined)
			if output.Len() > 0 {
				first = output.At(0)
			}
			if err := w.start(first, 0, e, out); err != nil {
				return err
			}
		}
		if final && w.carry && *w.first < int64(output.Len()) {
			i := int(*w.first)
			item, err := w.ensureCarrier(output.At(i), *w.first)
			if err != nil {
				return err
			}
			output.Set(i, item)
		}
		if w.prefix != nil {
			index := min(output.Len(), int(*w.first))
			output = j.NewArray(slices.Insert(output.Items(), index, any(w.prefix))...)
		}
		e = with(e, "response", with(response, "output", output))
	}
	if !lifecycle(typ) && w.prefix != nil && e.Has("output_index") {
		i, err := outputIndex(e)
		if err != nil {
			return err
		}
		if i >= *w.first {
			e = with(e, "output_index", j.Int(i+1))
		}
	}
	out.Emit(sequenceOffset(e, w.offset))
	return nil
}
func wrapAffinity(scope *p.StageScope, source chat.EventStream, opts chat.AffinityEgressOptions) (chat.EventStream, error) {
	return p.TransformStream(scope, source, newAffinityWriter(opts).event)
}

var stampStage = p.MustStep(p.StepDef{Name: baseName + ":stamp-affinity-egress", Request: p.Edge{Needs: p.Spec{c.Candidate.Required(), core.Upstream.Required(), core.RequestModel.Required()}}, Response: responseEdge,
	Execute: func(_ context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		return nextStream(s, req, func(source chat.EventStream) (chat.EventStream, error) {
			codec, err := chat.AffinityCodecFor(p.ServicesOf[*c.GatewayServices](s).Auth)
			if err != nil {
				return chat.EventStream{}, err
			}
			identity := chat.NewAffinityIdentity(core.Upstream.Get(req), core.RequestModel.Get(req), c.Candidate.Get(req).Rules)
			return wrapAffinity(&s.StageScope, source, chat.AffinityEgressOptions{Codec: codec, Affinity: identity})
		})
	}})
