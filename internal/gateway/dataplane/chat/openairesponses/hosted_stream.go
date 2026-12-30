package openairesponses

import (
	"errors"
	"fmt"
	"iter"
	"strconv"
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/google/uuid"
)

type mergeState struct {
	sequence, index         int64
	output                  map[int64]*j.Object
	usage, snapshot         *j.Object
	model, id               string
	tools, choice, maxCalls any
}

func createMergeState() *mergeState {
	return &mergeState{output: make(map[int64]*j.Object), id: "resp_shim_" + strings.ReplaceAll(uuid.NewString(), "-", ""), choice: j.Undefined, maxCalls: j.Undefined}
}
func (m *mergeState) allocate() int64 { i := m.index; m.index++; return i }
func (m *mergeState) materializeAccumulatedOutput() *j.Array {
	out := j.NewArray()
	for i := range m.index {
		if item := m.output[i]; item != nil {
			out.Append(item)
		}
	}
	return out
}

type hostedRound struct {
	*hostedLoop
	iteration            int
	payload              *j.Object
	open                 map[int64]*openHostedItem
	intercepted          []int64
	slots                []*hostedSlot
	clientCall, sawError bool
	answer, rejected     bool
	status               string
	detail               any
	usage                *j.Object
	streamErr            error
	terminalDrain        *p.PendingRead[*j.Object]
}
type openHostedItem struct {
	index    int64
	id       any
	tool     *hostedTool
	added    *j.Object
	buffered []*j.Object
}
type hostedSlot struct {
	id, kind, activity  string
	index, carrierIndex int64
	call, carrier       *j.Object
	run                 func(emit func(*j.Object)) hostedOutcome
}
type hostedOutcome struct {
	item, data     *j.Object
	completedEvent bool
	aborted        error
}

func deferHostedCallBatch(reader *p.Reader[*j.Object], round *hostedRound) iter.Seq2[p.Result[*j.Object], error] {
	return func(yield func(p.Result[*j.Object], error) bool) {
		var order []int64
		groups := make(map[int64][]p.Result[*j.Object])
		flush := func() bool {
			for _, idx := range order {
				for _, event := range groups[idx] {
					if !yield(event, nil) {
						return false
					}
				}
			}
			for _, idx := range order {
				groups[idx] = nil
			}
			order = order[:0]
			return true
		}
		for result, err := range reader.All() {
			event := result.Value
			if err != nil || result.Err != nil || wire.IsTerminalEvent(event) || hType(event) == "error" {
				if !flush() {
					// A terminal has already reached metering. Let it finish before reporting
					// an error discovered while replaying the deferred calls.
					if wire.IsTerminalEvent(event) {
						round.terminalDrain = reader.Start()
					}
					return
				}
				if !yield(result, err) {
					return
				}
				continue
			}
			idx, ok := j.ReadSafeInteger(event.Field("output_index"))
			if ok && idx >= 0 {
				item := obj(event, "item")
				batch, deferred := groups[idx]
				if deferred || hType(event) == "response.output_item.added" && isCallBatchItem(item) && (len(groups) > 0 || hType(item) == "function_call" && item.Field("namespace") == j.Undefined && round.dispatchers[str(item, "name")] != nil) {
					if len(batch) == 0 {
						order = append(order, idx)
					}
					groups[idx] = append(batch, result)
					continue
				}
			}
			if !yield(result, nil) {
				return
			}
		}
		flush()
	}
}
func (r *hostedRound) read(call *p.Call, body any) error {
	stream, _ := p.AsStream[*j.Object](body)
	reader, err := stream.Open(r.scope)
	defer func() {
		r.scope.Cancel(call)
		if r.terminalDrain != nil {
			select {
			case <-r.terminalDrain.Done():
			case <-r.ctx.Done():
			}
		}
		if reader != nil {
			reader.Discard()
		}
	}()
	if err != nil {
		return err
	}
	return r.consumeTurnStreaming(reader)
}

const missingHostedModel = "Server-tool shim cannot synthesize an OpenAI Responses envelope because upstream `response.created` did not report a `model` field."

func (r *hostedRound) captureUpstreamSnapshot(response *j.Object) {
	r.merge.snapshot = response
	if r.iteration == 1 {
		if nullish(r.merge.tools) {
			r.merge.tools = response.Field("tools")
		}
		r.merge.choice = response.Field("tool_choice")
		r.merge.maxCalls = response.Field("max_tool_calls")
	}
}
func (m *mergeState) echoedTools(active []*hostedTool) (any, error) {
	tools := m.tools
	if nullish(tools) {
		tools = m.snapshot.Field("tools")
	}
	return restoreEchoedTools(tools, active)
}
func (r *hostedRound) captureTerminalEvent(event *j.Object) {
	response := obj(event, "response")
	r.captureUpstreamSnapshot(response)
	r.status = strings.TrimPrefix(hType(event), "response.")
	r.usage = obj(response, "usage")
	if r.status != "completed" && r.merge.model == "" {
		r.merge.model = str(response, "model")
	}
	switch r.status {
	case "failed":
		r.detail = response.Field("error")
	case "incomplete":
		r.detail = response.Field("incomplete_details")
	}
}
func (r *hostedRound) syntheticPrologueResponse(status string) (*j.Object, error) {
	m := r.merge
	if m.snapshot == nil {
		return nil, errors.New("Server-tool shim cannot synthesize an OpenAI Responses prologue envelope before an upstream response snapshot is captured.")
	}
	out := m.snapshot.ShallowCopy()
	out.Set("id", m.id)
	out.Set("object", "response")
	out.Set("model", m.model)
	out.Set("output", j.NewArray())
	out.Set("status", status)
	out.Set("error", nil)
	out.Set("incomplete_details", nil)
	tools, err := m.echoedTools(r.active)
	if err != nil {
		return nil, err
	}
	out.Set("tools", tools)
	out.Set("tool_choice", restoreEchoedToolChoice(out.Field("tool_choice"), r.active))
	return out, nil
}
func (r *hostedRound) rewriteOutputIndex(event *j.Object) *j.Object {
	index, ok := j.ReadSafeInteger(event.Field("output_index"))
	if !ok {
		return nil
	}
	entry := r.open[index]
	if entry == nil {
		entry = &openHostedItem{index: r.merge.allocate(), id: j.Undefined}
		r.open[index] = entry
	}
	out := with(event, "output_index", j.Int(entry.index))
	if _, has := event.String("item_id"); has && entry.id != j.Undefined {
		out.Set("item_id", entry.id)
	}
	return out
}
func hostedFailure(message string) *j.Object {
	return j.NewObject(j.M("message", message), j.M("code", "server_error"))
}
func (r *hostedRound) consumeTurnStreaming(reader *p.Reader[*j.Object]) error {
	for result, err := range deferHostedCallBatch(reader, r) {
		if err != nil {
			return err
		}
		if result.Err != nil {
			r.streamErr = result.Err
			return nil
		}
		if err := r.consumeEvent(result.Value); err != nil {
			return err
		}
	}
	if r.status == "" {
		switch {
		case r.ctx.Err() != nil:
			r.streamErr = abortedStreamErrorFromSignal(r.ctx)
			return nil
		case r.sawError:
			r.status = "error"
		case r.merge.model == "":
			r.status = "bare-error-pre-shell"
			r.detail = hostedFailure("Upstream stream ended without a terminal event (no response.created observed)")
		default:
			r.status = "failed"
			r.detail = hostedFailure("Upstream stream ended without a terminal event.")
		}
	}
	var unclosed []string
	for _, idx := range r.intercepted {
		if entry := r.open[idx]; entry != nil && entry.tool != nil {
			unclosed = append(unclosed, strconv.FormatInt(idx, 10))
		}
	}
	if len(unclosed) > 0 {
		if r.merge.model == "" {
			return errors.New(missingHostedModel)
		}
		label := "response." + r.status
		if r.status == "error" {
			label = "an error event"
		} else if r.status == "bare-error-pre-shell" {
			label = "a pre-shell bare error"
		}
		r.status = "failed"
		r.detail = hostedFailure(fmt.Sprintf("Upstream emitted %s without closing shim call items at upstream output_index %s.", label, strings.Join(unclosed, ", ")))
	}
	return nil
}
func (r *hostedRound) consumeEvent(event *j.Object) error {
	kind := hType(event)
	item := obj(event, "item")
	switch kind {
	case "response.created", "response.queued", "response.in_progress":
		if kind != "response.in_progress" {
			response := obj(event, "response")
			if model := str(response, "model"); model != "" {
				r.merge.model = model
			}
			r.captureUpstreamSnapshot(response)
		} else if r.iteration != 1 {
			return nil
		}
		if r.merge.model == "" {
			return errors.New(missingHostedModel)
		}
		if r.iteration == 1 {
			status := "in_progress"
			if kind == "response.queued" {
				status = "queued"
			}
			response, err := r.syntheticPrologueResponse(status)
			if err != nil {
				return err
			}
			r.emit(j.NewObject(j.M("type", kind), j.M("response", response)))
		}
		return nil
	case "response.completed", "response.failed", "response.incomplete":
		r.captureTerminalEvent(event)
		return nil
	case "error":
		r.sawError = true
		r.emit(event)
		return nil
	case "response.output_item.added", "response.output_item.done":
		idx, err := j.RequireNonNegativeSafeInteger(event.Field("output_index"), "OpenAI Responses output_index")
		if err != nil {
			return err
		}
		if kind == "response.output_item.added" {
			if hType(item) == "message" && str(item, "id") == "" {
				item = with(item, "id", wire.GenerateItemID(wire.MessageItem))
			}
			entry := &openHostedItem{id: item.Field("id"), added: item}
			r.open[idx] = entry
			if hType(item) == "function_call" {
				entry.tool = r.dispatchers[str(item, "name")]
			}
			if entry.tool != nil {
				r.intercepted = append(r.intercepted, idx)
				return nil
			}
			if isNativeHostedToolOrCall(item) {
				r.reserveHostedCall()
			}
			if hType(item) != "reasoning" {
				r.answer = true
			}
			entry.index = r.merge.allocate()
			if itemID(item) == "" {
				entry.id = j.Undefined
			}
			if isCallBatchItem(item) {
				r.clientCall = true
			}
			r.itemFrame("added", entry.index, item)
		} else {
			entry := r.open[idx]
			if entry == nil {
				return nil
			}
			if entry.tool != nil {
				if item.Field("namespace") == j.Undefined {
					delete(r.open, idx)
				} else {
					entry.tool = nil
				}
				return r.closeHostedCall(entry, item)
			}
			if entry.id != j.Undefined && item.Field("id") != entry.id {
				item = with(item, "id", entry.id)
			}
			r.itemFrame("done", entry.index, item)
		}
		return nil
	}
	if index, ok := j.ReadSafeInteger(event.Field("output_index")); ok {
		if entry := r.open[index]; entry != nil && entry.tool != nil {
			entry.buffered = append(entry.buffered, event)
			return nil
		}
	}
	if kind == "ping" || kind == "keepalive" {
		return nil
	}
	if changed := r.rewriteOutputIndex(event); changed != nil {
		if item != nil && (strings.HasSuffix(kind, ".added") || strings.HasSuffix(kind, ".done")) {
			idx, _ := j.ReadSafeInteger(changed.Field("output_index"))
			r.merge.output[idx] = item
		}
		r.emit(changed)
	} else if kind != "response.function_call_arguments.delta" && kind != "response.function_call_arguments.done" {
		r.emit(event)
	}
	return nil
}
func (r *hostedRound) closeHostedCall(entry *openHostedItem, item *j.Object) error {
	if hType(item) != "function_call" || item.Field("name") != entry.added.Field("name") || item.Field("call_id") != entry.added.Field("call_id") || item.Field("id") != entry.id {
		return errors.New("Upstream changed a server-tool function identity before closing its call.")
	}
	if item.Field("namespace") != j.Undefined {
		r.clientCall = true
		r.answer = true
		entry.index = r.merge.allocate()
		start := with(item, "arguments", "")
		start.Set("status", "in_progress")
		r.itemFrame("added", entry.index, start)
		for _, e := range entry.buffered {
			r.emit(r.rewriteOutputIndex(e))
		}
		entry.buffered = nil
		r.itemFrame("done", entry.index, item)
		return nil
	}
	if !allowsHostedCall(r.payload.Field("tool_choice"), entry.tool.name) || !r.reserveHostedCall() {
		r.rejected = true
		return nil
	}
	slot, err := entry.tool.dispatch(r, parseServerToolArguments(str(item, "arguments")))
	if err != nil {
		return err
	}
	slot.call = item
	slot.carrierIndex = r.merge.allocate()
	slot.index = r.merge.allocate()
	slot.carrier = j.NewObject(j.M("type", "reasoning"), j.M("id", wire.GenerateItemID(wire.ReasoningItem)), j.M("summary", j.NewArray()))
	r.slots = append(r.slots, slot)
	r.itemFrame("added", slot.carrierIndex, slot.carrier)
	r.serverToolStartFrames(slot)
	return nil
}
func (r *hostedRound) itemFrame(phase string, index int64, item *j.Object) {
	if phase == "done" {
		r.merge.output[index] = item
	}
	r.emit(j.NewObject(j.M("type", "response.output_item."+phase), j.M("output_index", j.Int(index)), j.M("item", item)))
}
func (r *hostedRound) stampServerToolEvent(s *hostedSlot, event *j.Object) {
	frame := with(event, "output_index", j.Int(s.index))
	frame.Set("item_id", s.id)
	r.emit(frame)
}
func attachServerToolItemID(item *j.Object, id string) *j.Object { return with(item, "id", id) }
func (r *hostedRound) serverToolStartFrames(s *hostedSlot) {
	start := j.NewObject(j.M("type", s.kind), j.M("status", "in_progress"))
	r.itemFrame("added", s.index, attachServerToolItemID(start, s.id))
	for _, phase := range []string{"in_progress", s.activity} {
		r.stampServerToolEvent(s, j.NewObject(j.M("type", "response."+s.kind+"."+phase)))
	}
}
func (r *hostedRound) serverToolEndFrames(s *hostedSlot, result hostedOutcome) {
	if result.completedEvent {
		r.stampServerToolEvent(s, j.NewObject(j.M("type", "response."+s.kind+".completed")))
	}
	r.itemFrame("done", s.index, attachServerToolItemID(result.item, s.id))
}
func (r *hostedRound) materializeServerToolItems() (bool, error) {
	for _, s := range r.slots {
		result := s.run(func(event *j.Object) { r.stampServerToolEvent(s, event) })
		if result.aborted != nil {
			r.yield.Err(result.aborted)
			return true, nil
		}
		payload := j.NewObject(j.M("v", j.Int(serverToolReplayVersion)), j.M("type", result.item.Field("type")), j.M("functionCall", s.call))
		if result.data != nil {
			payload.Set("data", result.data)
		}
		encoded, err := r.codec.Encode(payload)
		if err != nil {
			return false, err
		}
		r.itemFrame("done", s.carrierIndex, with(s.carrier, "encrypted_content", encoded))
		r.serverToolEndFrames(s, result)
	}
	return false, nil
}
