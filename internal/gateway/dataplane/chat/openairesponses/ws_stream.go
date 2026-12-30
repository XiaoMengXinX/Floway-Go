package openairesponses

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	api "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const (
	keepAliveType = "floway:keep_alive"
	ackTimeout    = 1500 * time.Millisecond
	drainTimeout  = 5 * time.Second
	abortWarning  = 5 * time.Second
)

type delivery struct {
	*wsTurn
	seq                                     sequence
	terminalEvent, lastResponse             *j.Object
	pending                                 map[int64]string
	done                                    map[int64]*j.Object
	streamed, sourceFailed, stopped, normal bool
	control                                 interruptState
}

func (t *wsTurn) deliver() {
	d := &delivery{wsTurn: t, pending: map[int64]string{}, done: map[int64]*j.Object{}}
	d.control.init(d)
	retainedStop := false
	defer func() {
		d.control.stop()
		t.mu.Lock()
		t.created = false
		t.mu.Unlock()
		failed := d.stopped || d.sourceFailed || !d.normal
		status := 200
		if failed {
			status = 500
			if retainedStop {
				status = 499
			}
			t.evict()
		}
		t.status = &status
	}()
	err := d.consume()
	if t.ws.Scope.Context().Err() != nil {
		d.stopped = true
		err = nil
	}
	retainedStop = d.stopped && !d.sourceFailed && t.gateway.Retained()
	if err != nil {
		d.normal = false
		_ = t.fail(500, serverErrorEnvelope(err), nil)
		if t.dump != nil {
			_ = t.dump.Failed(err)
		}
	} else if !retainedStop && (d.stopped || d.sourceFailed || !d.normal) {
		if t.dump != nil {
			_ = t.dump.Failed(fmt.Sprintf("responses ws turn failed (stopped=%t, source-failed=%t)", d.stopped, d.sourceFailed))
		}
	}
}
func (d *delivery) send(event *j.Object, id *string) error {
	ok, err := emitJSON(d.ws, event, id, d.dump)
	if !ok {
		d.stopped = true
	}
	return err
}
func (d *delivery) markTerminal() { d.mu.Lock(); d.terminal = true; d.mu.Unlock(); d.control.stop() }
func (d *delivery) observe(raw *j.Object) error {
	e, terminal, err := d.committer.apply(d.ws.Scope.Context(), raw)
	if err != nil {
		return err
	}
	if raw.Field("type") == "response.output_item.added" {
		if index, ok := j.ReadSafeInteger(raw.Field("output_index")); ok {
			rawID, err := jsProperty(raw.Field("item"), "id")
			if err != nil {
				return err
			}
			if id, ok := rawID.(string); ok {
				d.pending[index] = id
			}
		}
	}
	e, err = completeEvent(e, d.sources, time.Now())
	if err != nil {
		return err
	}
	recordFrame(d.dump, e)
	if r := obj(e, "response"); r != nil {
		d.lastResponse = r
	}
	switch e.Field("type") {
	case "error", "response.failed":
		d.sourceFailed = true
	case "response.created":
		d.mu.Lock()
		d.created = true
		d.mu.Unlock()
	case "response.output_item.done":
		index, _ := outputIndex(e)
		delete(d.pending, index)
		d.done[index] = obj(e, "item")
	case "response.output_item.interrupted":
		if index, ok := j.ReadSafeInteger(e.Field("output_index")); ok {
			delete(d.pending, index)
		}
	}
	if terminal {
		d.markTerminal()
		select {
		case eventID := <-d.interrupts:
			d.control.requested = true
			d.control.eventID = eventID
		default:
		}
		d.terminalEvent = e
		return nil
	}
	d.streamed = true
	return d.send(d.seq.renumber(e), d.frame.eventID)
}
func (d *delivery) consume() error {
	ctx := d.ws.Scope.Context()
	keep := time.NewTimer(c.DownstreamKeepAliveInterval)
	defer keep.Stop()
	for !d.stopped {
		if ctx.Err() != nil {
			d.stopped = true
			return nil
		}
		pending := d.reader.Start()
		keep.Reset(c.DownstreamKeepAliveInterval)
	wait:
		for {
			select {
			case <-ctx.Done():
				d.stopped = true
				return nil
			case eventID := <-d.interrupts:
				if d.terminalEvent == nil {
					if err := d.control.request(eventID); err != nil {
						return err
					}
				}
			case accepted := <-d.control.ack:
				if err := d.control.answer(accepted); err != nil {
					return err
				}
			case <-d.control.deadline:
				if err := d.control.timeout(); err != nil {
					return err
				}
			case <-keep.C:
				if d.streamed {
					if err := d.send(j.NewObject(j.M("type", keepAliveType), j.M("sequence_number", d.seq.take())), d.frame.eventID); err != nil || d.stopped {
						return err
					}
				}
				keep.Reset(c.DownstreamKeepAliveInterval)
			case <-pending.Done():
				break wait
			}
		}
		item, ok, err := pending.Wait()
		if err != nil {
			if d.control.requested {
				break
			}
			return err
		}
		if !ok {
			d.normal = true
			break
		}
		if item.Err != nil {
			if d.control.requested {
				break
			}
			if c.IsAbortedOperationStreamError(item.Err) || ctx.Err() != nil {
				d.stopped = true
				return nil
			}
			return c.OperationStreamErrorToError(item.Err)
		}
		if d.control.hard {
			break
		}
		if d.terminalEvent == nil {
			if err := d.observe(item.Value); err != nil {
				return err
			}
		}
	}
	d.control.stop()
	if d.stopped || ctx.Err() != nil {
		return nil
	}
	if d.control.requested {
		if err := d.control.accept(); err != nil {
			return err
		}
		if d.terminalEvent == nil {
			return d.finishInterrupted()
		}
	}
	if d.terminalEvent != nil {
		return d.send(d.seq.renumber(d.terminalEvent), d.frame.eventID)
	}
	if !d.sourceFailed {
		return errors.New(api.MissingTerminalMessage)
	}
	d.markTerminal()
	return nil
}
func (d *delivery) finishInterrupted() error {
	d.teardown()
	for _, i := range slices.Sorted(maps.Keys(d.pending)) {
		e := j.NewObject(j.M("type", "response.output_item.interrupted"), j.M("response_id", d.id), j.M("item_id", d.pending[i]), j.M("output_index", j.Int(i)), j.M("sequence_number", d.seq.take()))
		recordFrame(d.dump, e)
		if err := d.send(e, d.frame.eventID); err != nil || d.stopped {
			return err
		}
	}
	if err := d.committer.commit(d.ws.Scope.Context()); err != nil {
		return err
	}
	output := j.NewArray()
	for _, i := range slices.Sorted(maps.Keys(d.done)) {
		output.Append(d.done[i])
	}
	object := any("response")
	if d.lastResponse != nil {
		if v := d.lastResponse.Field("object"); !nullish(v) {
			object = v
		}
	}
	r := with(d.lastResponse, "id", d.id)
	r.Set("object", object)
	r.Set("model", stated("model", d.lastResponse, nil, d.frame.model))
	r.Set("status", "incomplete")
	r.Set("output", output)
	r.Set("error", nil)
	r.Set("incomplete_details", j.NewObject(j.M("reason", "interrupted")))
	sources := d.sources
	sources.stored = true
	resource, err := completeResource(r, sources, true, time.Now())
	if err != nil {
		return err
	}
	event := j.NewObject(j.M("type", "response.incomplete"), j.M("sequence_number", d.seq.take()), j.M("response", resource))
	d.markTerminal()
	recordFrame(d.dump, event)
	d.normal = true
	return d.send(event, d.frame.eventID)
}

type interruptState struct {
	d                         *delivery
	ack                       chan bool
	requested, accepted, hard bool
	eventID                   *string
	timer                     *time.Timer
	deadline                  <-chan time.Time
}

func (i *interruptState) init(d *delivery) { i.d = d; i.ack = make(chan bool, 1) }
func (i *interruptState) stop() {
	if i.timer != nil {
		i.timer.Stop()
		i.deadline = nil
	}
}
func (i *interruptState) start(timeout time.Duration) {
	if i.timer == nil {
		i.timer = time.NewTimer(timeout)
	} else {
		i.timer.Reset(timeout)
	}
	i.deadline = i.timer.C
}
func (i *interruptState) request(id *string) error {
	i.requested = true
	i.eventID = id
	if !i.d.controller.Trigger(core.InterruptCallbacks{OnAccepted: func() { i.ack <- true }, OnRejected: func() { i.ack <- false }}) {
		return i.escalate()
	}
	i.start(ackTimeout)
	select {
	case accepted := <-i.ack:
		return i.answer(accepted)
	default:
		return nil
	}
}
func (i *interruptState) accept() error {
	if i.accepted {
		return nil
	}
	i.accepted = true
	return i.d.send(j.NewObject(j.M("type", "response.interrupt.accepted"), j.M("response_id", i.d.id), j.M("sequence_number", i.d.seq.take())), i.eventID)
}
func (i *interruptState) answer(accepted bool) error {
	if i.hard || i.d.terminalEvent != nil || i.d.ws.Scope.Context().Err() != nil {
		return nil
	}
	if !accepted {
		return i.escalate()
	}
	if err := i.accept(); err != nil {
		return err
	}
	i.start(drainTimeout)
	return nil
}
func (i *interruptState) escalate() error {
	if i.hard || i.d.terminalEvent != nil || i.d.ws.Scope.Context().Err() != nil {
		return nil
	}
	i.hard = true
	if err := i.accept(); err != nil {
		return err
	}
	i.d.disconnect(errors.New("WebSocket turn interrupted"))
	i.d.gateway.Retained()
	i.d.cancel()
	i.start(abortWarning)
	return nil
}
func (i *interruptState) timeout() error {
	if !i.hard {
		return i.escalate()
	}
	i.stop()
	i.d.ws.Scope.Log().Warn("Floway: Responses WebSocket interrupt is still waiting for the upstream stream to stop after abort", p.F("responseId", i.d.id), p.F("model", i.d.frame.model), p.F("waitedMs", abortWarning.Milliseconds()))
	return nil
}
