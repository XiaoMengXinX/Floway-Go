package openairesponses

import (
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

type outputUnit struct {
	kind       string
	path       ir.Path
	parts      []*outputPart
	ordinals   ir.UnitIndexAllocator
	opened     bool
	index      int
	id, status string
	callID     any
	state      *jsonx.Object
	pending    map[string]*roundtrip.Provenance
}

func (w *eventWriter) enqueue(k string, path ir.Path) *outputUnit {
	u := &outputUnit{kind: k, path: path}
	i := path[3].(int)
	w.byItem[i] = append(w.byItem[i], u)
	w.pending.Enqueue(u)
	w.registry.Set(path, u)
	return u
}

func (w *eventWriter) register(write ir.Write) error {
	path := write.Path
	if len(path) < 2 || path[0] != "choices" {
		return nil
	}
	if path[1] != 0 {
		return errChoices
	}
	seed, _ := write.Value.(*jsonx.Object)
	k := kind(seed)
	switch {
	case len(path) == 4 && path[2] == "logprobs":
		if part := logprobOwner(seed); part != nil {
			group := path[3].(int)
			w.groups[part.Key()] = group
			w.owners[group] = part
		}
	case ir.IsItemPath(path, w.c.State()):
		if k == "reasoning" || isCall(k) {
			w.enqueue(k, path)
		}
	case ir.IsPartPath(path, w.c.State()):
		switch k {
		case "text", "refusal":
			var u *outputUnit
			if i := path[5].(int); i > 0 {
				previous, _ := w.registry.Get(ir.PartPath(0, path[3].(int), i-1))
				if previous != nil && previous.kind == "message" {
					u = previous
				}
			}
			if u == nil {
				u = w.enqueue("message", path)
			} else {
				w.registry.Set(path, u)
			}
			index, err := u.ordinals.Open(path)
			if err != nil {
				return err
			}
			u.parts = append(u.parts, &outputPart{path: path, index: index, field: k})
		case "image":
			w.enqueue(k, path)
		case "audio":
		default:
			return jsonx.TypeErrorf("Responses part initialization requires a content part")
		}
	}
	return nil
}

func (u *outputUnit) part(path ir.Path) *outputPart {
	return u.parts[path[5].(int)-u.path[5].(int)]
}

func (u *outputUnit) noteText(w *eventWriter, write ir.Write) error {
	text := write.Value.(string)
	if u.opened {
		return u.emitText(w, write.Path, text, write.FragmentIDs)
	}
	if u.pending == nil {
		u.pending = map[string]*roundtrip.Provenance{}
	}
	key := write.Path.Key()
	if u.pending[key] == nil {
		u.pending[key] = &roundtrip.Provenance{}
	}
	_, err := u.pending[key].Append(w.c.Value(write.Path).(string), text, write.FragmentIDs)
	return err
}

func (u *outputUnit) emitText(w *eventWriter, path ir.Path, text string, ids []int) error {
	refs := w.turns.Builder()
	owner := u.state
	field := callField(u.kind)
	if !isCall(u.kind) {
		var name string
		var index int
		if u.kind == "message" {
			part := u.part(path)
			name, index, field = "content", part.index, part.field
		} else {
			if len(path) != 6 {
				return jsonx.TypeErrorf("Responses reasoning text requires a native part")
			}
			name, index, field = path[4].(string), path[5].(int), "text"
		}
		a, ok := owner.Array(name)
		if !ok {
			a = jsonx.NewArray()
			owner.Set(name, a)
		}
		if index >= a.Len() || a.At(index) == jsonx.Undefined {
			roundtrip.SetElement(a, index, jsonx.NewObject(jsonx.M(field, refs.NewEmittedField(roundtrip.TextField))))
		}
		owner = a.At(index).(*jsonx.Object)
	}
	emitted, ok := owner.Field(field).(*roundtrip.EmittedField)
	if !ok {
		if isCall(u.kind) {
			return jsonx.TypeErrorf("Responses tool text requires an opened native field")
		}
		return jsonx.TypeErrorf("Responses %s state has the wrong kind", field)
	}
	return refs.AppendEmitted(emitted, text, ids)
}

func (u *outputUnit) replay(w *eventWriter, path ir.Path, value string) error {
	spans := u.pending[path.Key()]
	if spans == nil {
		if value == "" {
			return nil
		}
		return jsonx.TypeErrorf("Missing Responses pending text")
	}
	return spans.Replay(value, func(s string, ids []int) error { return u.emitText(w, path, s, ids) })
}

func (w *eventWriter) openPending() error {
	if _, ok := w.pending.Head(); !ok {
		return nil
	}
	// Validate the entire batch before publishing its first event.
	w.batch = []*jsonx.Object{}
	if err := w.preparePending(); err != nil {
		return err
	}
	batch := w.batch
	w.batch = nil
	for _, event := range batch {
		if err := w.send(event); err != nil {
			return err
		}
	}
	return nil
}
func (w *eventWriter) preparePending() error {
	for {
		u, ok := w.pending.Head()
		if !ok {
			return nil
		}
		if isCall(u.kind) {
			if name, _ := w.c.Value(u.path.Join("name")).(string); name == "" {
				return jsonx.TypeErrorf("Completed tool calls require a name")
			}
			u.callID = w.c.ValueOrAbsent(u.path.Join("call_id"))
			if u.callID == jsonx.Undefined {
				return nil
			}
		}
		w.pending.DropHead()
		u.index = len(w.output)
		u.opened = true
		w.output = append(w.output, u)
		itemType := wire.GeneratedItemType(u.kind)
		if u.kind == "image" {
			itemType = wire.ImageGenerationCallItem
		} else {
			u.state = jsonx.NewObject()
		}
		u.id = w.opts.ItemID(itemType)
		if isCall(u.kind) {
			if u.callID == ir.Absent {
				u.callID = w.opts.ItemID(wire.FunctionCallItem)
			}
			u.state.Set(callField(u.kind), w.turns.Builder().NewEmittedField(roundtrip.TextField))
		}
		item, err := u.snapshot(w, true)
		if err != nil {
			return err
		}
		if err := w.itemEvent("added", u.index, item); err != nil {
			return err
		}
		if err := u.catchUp(w); err != nil {
			return err
		}
		u.pending = nil
	}
}

func (u *outputUnit) event(k string, fields ...jsonx.Member) *jsonx.Object {
	event := jsonx.NewObject(jsonx.M("type", "response."+k), jsonx.M("item_id", u.id), jsonx.M("output_index", num(u.index)))
	for _, field := range fields {
		event.Set(field.Key, field.Value)
	}
	return event
}

func (u *outputUnit) callEvent(done bool, text, name any) *jsonx.Object {
	prefix := "function_call_arguments"
	if u.kind == "custom_tool_call" {
		prefix = "custom_tool_call_input"
	}
	if !done {
		return u.event(prefix+".delta", jsonx.M("delta", text))
	}
	e := u.event(prefix+".done", jsonx.M(callField(u.kind), text))
	if u.kind == "function_call" {
		e.Set("name", name)
	}
	return e
}

func (u *outputUnit) catchUpText(w *eventWriter, path ir.Path) error {
	text, ok := w.c.Value(path).(string)
	if !ok {
		return jsonx.TypeErrorf("Cannot read properties of undefined (reading 'length')")
	}
	if text == "" {
		return nil
	}
	if err := u.replay(w, path, text); err != nil {
		return err
	}
	return u.write(w, ir.Write{Kind: ir.Append, Path: path, Value: text})
}

func (u *outputUnit) catchUp(w *eventWriter) error {
	switch u.kind {
	case "message":
		for _, p := range u.parts {
			if err := w.send(p.added(u)); err != nil {
				return err
			}
			if err := u.catchUpText(w, p.path.Join(p.field)); err != nil {
				return err
			}
			if err := p.annotations(w, u); err != nil {
				return err
			}
		}
	case "reasoning":
		return u.reasoningEvents(w, false)
	case "function_call", "custom_tool_call":
		return u.catchUpText(w, u.path.Join(callField(u.kind)))
	}
	return nil
}

func (u *outputUnit) write(w *eventWriter, write ir.Write) error {
	path := write.Path
	switch u.kind {
	case "message":
		part := u.part(path)
		switch write.Kind {
		case ir.Initialize:
			if len(path) == 6 {
				return w.send(part.added(u))
			}
		case ir.Append:
			if part.coordinates != nil {
				part.coordinates.Append(write.Value.(string))
			}
			return w.send(part.delta(u, write.Value))
		case ir.Assign:
			if len(path) >= 7 && path[6] == "annotations" {
				return part.annotations(w, u)
			}
		}
	case "reasoning":
		if len(path) == 6 {
			field, index := path[4].(string), path[5].(int)
			if write.Kind == ir.Initialize {
				return w.send(u.reasoningEvent(field, index, "part.added", ""))
			}
			if write.Kind == ir.Append {
				return w.send(u.reasoningEvent(field, index, "delta", write.Value))
			}
		}
	case "function_call", "custom_tool_call":
		if write.Kind == ir.Append {
			return w.send(u.callEvent(false, write.Value, nil))
		}
	}
	return nil
}

func (u *outputUnit) reasoningEvent(field string, i int, action string, text any) *jsonx.Object {
	part, atom, partType := "content_part", "reasoning_text", "reasoning_text"
	if field == "summary" {
		part, atom, partType = "reasoning_summary_part", "reasoning_summary_text", "summary_text"
	}
	index := jsonx.M(field+"_index", num(i))
	switch action {
	case "part.added", "part.done":
		return u.event(part+strings.TrimPrefix(action, "part"), index, jsonx.M("part", jsonx.NewObject(jsonx.M("type", partType), jsonx.M("text", text))))
	case "delta":
		return u.event(atom+".delta", index, jsonx.M("delta", text))
	default:
		return u.event(atom+".done", index, jsonx.M("text", text))
	}
}

func (u *outputUnit) reasoningEvents(w *eventWriter, done bool) error {
	for _, field := range []string{"summary", "content"} {
		path := u.path.Join(field)
		parts, _ := w.c.Value(path).(*jsonx.Array)
		for i, v := range parts.All() {
			if done {
				if err := w.send(u.reasoningEvent(field, i, "done", v)); err != nil {
					return err
				}
				if err := w.send(u.reasoningEvent(field, i, "part.done", v)); err != nil {
					return err
				}
			} else {
				if err := w.send(u.reasoningEvent(field, i, "part.added", "")); err != nil {
					return err
				}
				if v != "" {
					if err := u.replay(w, path.Join(i), v.(string)); err != nil {
						return err
					}
					if err := w.send(u.reasoningEvent(field, i, "delta", v)); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func (u *outputUnit) end(w *eventWriter, incomplete bool) error {
	switch u.kind {
	case "reasoning":
		if err := u.reasoningEvents(w, true); err != nil {
			return err
		}
	case "function_call", "custom_tool_call":
		item := w.c.Value(u.path).(*jsonx.Object)
		if err := w.send(u.callEvent(true, item.Field(callField(u.kind)), item.Field("name"))); err != nil {
			return err
		}
	}
	u.status = "completed"
	if incomplete {
		u.status = "incomplete"
	}
	snapshot, err := u.snapshot(w, false)
	if err != nil {
		return err
	}
	return w.itemEvent("done", u.index, snapshot)
}

var imageOutputFormats = map[string]string{"image/png": "png", "image/jpeg": "jpeg", "image/webp": "webp"}

func (u *outputUnit) snapshot(w *eventWriter, opening bool) (*jsonx.Object, error) {
	status := u.status
	if opening {
		status = "in_progress"
	} else if status == "" {
		return nil, jsonx.TypeErrorf("Responses output snapshot requires a terminal status")
	}
	t := u.kind
	if t == "image" {
		t = "image_generation_call"
	}
	out := jsonx.NewObject(jsonx.M("type", t), jsonx.M("id", u.id))
	item := w.c.Value(u.path).(*jsonx.Object)
	switch u.kind {
	case "message":
		content := jsonx.NewArray()
		if !opening {
			for _, p := range u.parts {
				part, err := p.contentPart(w)
				if err != nil {
					return nil, err
				}
				content.Append(part)
			}
		}
		out.Set("role", "assistant")
		out.Set("status", status)
		out.Set("content", content)
	case "image":
		out.Set("status", status)
		out.Set("result", nil)
		if !opening {
			image, _ := item.Object("image")
			out.Set("result", image.Field("data"))
			media, _ := image.String("media_type")
			if media == "__proto__" {
				out.Set("output_format", jsonx.NewObject())
			} else if format, ok := imageOutputFormats[media]; ok {
				out.Set("output_format", format)
			}
		}
	case "reasoning":
		out.Set("status", status)
		for _, field := range []string{"summary", "content"} {
			parts, ok := item.Array(field)
			if field == "content" && !ok {
				continue
			}
			if opening {
				parts = nil
			}
			partType := "summary_text"
			if field == "content" {
				partType = "reasoning_text"
			}
			out.Set(field, reasoningParts(parts, partType))
		}
	default:
		out.Set("call_id", u.callID)
		out.Set("name", item.Field("name"))
		if ns := item.Field("namespace"); present(ns) {
			out.Set("namespace", ns)
		}
		field := callField(u.kind)
		if opening {
			out.Set(field, "")
		} else {
			out.Set(field, item.Field(field))
		}
		out.Set("status", status)
	}
	return out, nil
}
