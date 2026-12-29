package openairesponses

import (
	"math"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

type readItem struct {
	reader           *EventReader
	index            int
	kind             string
	original, closed *jsonx.Object
	handle           *ir.ItemHandle
	fields           *jsonx.Object
	tool             *textTarget
	image            *ir.PartHandle
	parts            []*readPart
	reasoning        map[string][]*textTarget
}

type textTarget struct {
	r           *EventReader
	path        ir.Path
	field       *roundtrip.ReadField
	coordinates *shared.TextCoordinateIndex
}

func deepEqual(a, b any) bool {
	switch x := a.(type) {
	case jsonx.Number:
		y, ok := b.(jsonx.Number)
		if !ok {
			return false
		}
		if x.IsRaw() || y.IsRaw() {
			return x.IsRaw() && y.IsRaw() && x.String() == y.String()
		}
		f, g := x.Float64(), y.Float64()
		return math.Float64bits(f) == math.Float64bits(g) || math.IsNaN(f) && math.IsNaN(g)
	case *jsonx.Array:
		y, ok := b.(*jsonx.Array)
		if !ok || x.Len() != y.Len() {
			return false
		}
		for i, v := range x.All() {
			if !deepEqual(v, y.At(i)) {
				return false
			}
		}
		return true
	case *jsonx.Object:
		y, ok := b.(*jsonx.Object)
		if !ok || x.Len() != y.Len() {
			return false
		}
		for k, v := range x.All() {
			if !deepEqual(v, y.Field(k)) {
				return false
			}
		}
		return true
	}
	return jsonx.Equal(a, b)
}

func closedSnapshotEqual(a, b *jsonx.Object) bool {
	if kind(a) == "reasoning" && kind(b) == "reasoning" {
		a, b = a.ShallowCopy(), b.ShallowCopy()
		a.Delete("encrypted_content")
		b.Delete("encrypted_content")
	}
	return deepEqual(a, b)
}

func itemID(v any) (string, error) {
	switch v.(type) {
	case *jsonx.Object, *jsonx.Array:
	default:
		return "", jsonx.TypeErrorf("Cannot use 'in' operator to search for 'id' in %s", common.StringOf(v))
	}
	item, _ := v.(*jsonx.Object)
	id, ok := item.String("id")
	if !ok {
		return "", jsonx.TypeErrorf("Responses output items require an id")
	}
	return id, nil
}

func itemSeed(item *jsonx.Object) *jsonx.Object {
	switch k := kind(item); k {
	case "message", "image_generation_call":
		return messageSeed()
	case "function_call", "custom_tool_call":
		seed := pick(item, "type", "call_id")
		seed.Set("name", ir.Require(item, "name"))
		seed.Set("namespace", item.Field("namespace"))
		seed.Set(callField(k), "")
		return seed
	}
	return nil
}

func (r *EventReader) open(index int, v any) (*readItem, error) {
	if _, err := itemID(v); err != nil {
		return nil, err
	}
	item := v.(*jsonx.Object)
	s := &readItem{reader: r, index: index, kind: kind(item), original: item}
	if seed := itemSeed(item); seed != nil {
		h, err := r.b.Item(0, seed)
		if err != nil {
			return nil, err
		}
		s.handle = h
	}
	switch s.kind {
	case "message":
		s.fields = jsonx.NewObject(jsonx.M("content", jsonx.NewArray()))
	case "reasoning":
		s.fields = jsonx.NewObject(jsonx.M("summary", jsonx.NewArray()))
		s.reasoning = map[string][]*textTarget{}
	case "function_call", "custom_tool_call":
		r.hasTools = true
		s.fields = jsonx.NewObject()
		s.tool = s.target(s.fields, callField(s.kind), s.handle.AbsolutePath(callField(s.kind)))
	}
	r.items[index] = s
	r.opened = append(r.opened, index)
	return s, nil
}

func (s *readItem) target(owner *jsonx.Object, key string, path ir.Path) *textTarget {
	f := roundtrip.NewReadField(roundtrip.TextField)
	owner.Set(key, f)
	return &textTarget{r: s.reader, path: path, field: f}
}

func (s *readItem) partTarget(field string, index int, key string, path ir.Path) *textTarget {
	parts, ok := s.fields.Array(field)
	if !ok {
		parts = jsonx.NewArray()
		s.fields.Set(field, parts)
	}
	state := jsonx.NewObject()
	roundtrip.SetElement(parts, index, state)
	return s.target(state, key, path)
}

func (s *readItem) validate(item *jsonx.Object) error {
	for _, k := range []string{"type", "id", "namespace"} {
		if k == "namespace" && !isCall(s.kind) {
			continue
		}
		before, after := s.original.Field(k), item.Field(k)
		if !deepEqual(before, after) {
			old, err := common.ToString(before)
			if err != nil {
				return err
			}
			next, err := common.ToString(after)
			if err != nil {
				return err
			}
			return jsonx.TypeErrorf("Responses output item %s changed from %s to %s", k, old, next)
		}
	}
	return nil
}

func (s *readItem) complete(v any) error {
	item, err := common.ReadableObject(v, "type")
	if err != nil {
		return err
	}
	if err := s.validate(item); err != nil {
		return err
	}
	if s.closed != nil {
		if !closedSnapshotEqual(s.closed, item) {
			return jsonx.TypeErrorf("Responses terminal snapshot conflicts with closed output item %d", s.index)
		}
		return nil
	}
	if err := s.reconcile(item); err != nil {
		return err
	}
	if s.handle != nil {
		var status ir.Status
		if item.Field("status") == "incomplete" {
			status = ir.Incomplete
		}
		if err := s.handle.End(status); err != nil {
			return err
		}
	}
	for _, key := range []string{"summary", "content"} {
		states, ok := s.fields.Array(key)
		if !ok {
			continue
		}
		if !item.Has(key) {
			s.fields.Delete(key)
			continue
		}
		if item.Field(key) == nil {
			return jsonx.TypeErrorf("Cannot read properties of null (reading 'length')")
		}
		parts, _ := item.Array(key)
		if states.Len() > parts.Len() {
			s.fields.Set(key, jsonx.NewArray(states.Items()[:parts.Len()]...))
		}
	}
	s.closed = item
	return nil
}

func (s *readItem) reconcile(item *jsonx.Object) error {
	switch s.kind {
	case "reasoning":
		summary, ok := item.Array("summary")
		if !ok {
			return jsonx.TypeErrorf("Responses reasoning snapshot requires summary")
		}
		for i, v := range summary.All() {
			if err := s.reasoningSnapshot("summary", i, v); err != nil {
				return err
			}
		}
		parts, ok := item.Array("content")
		if !ok && present(item.Field("content")) {
			return jsonx.TypeErrorf("item.content?.forEach is not a function")
		}
		for i, v := range parts.All() {
			if err := s.reasoningSnapshot("content", i, v); err != nil {
				return err
			}
		}
	case "message":
		parts, ok := item.Array("content")
		if !ok {
			return jsonx.TypeErrorf("Responses message snapshot requires content")
		}
		for i, v := range parts.All() {
			if err := s.reconcilePart(i, v); err != nil {
				return err
			}
		}
	case "function_call", "custom_tool_call":
		for _, k := range []string{"call_id", "name"} {
			if err := s.reader.assign(s.handle.AbsolutePath(k), item.Field(k)); err != nil {
				return err
			}
		}
		return s.tool.snapshot(item.Field(callField(s.kind)))
	case "image_generation_call":
		data := item.Field("result")
		if !present(data) {
			return nil
		}
		mediaType := jsonx.Undefined
		if v := item.Field("output_format"); present(v) {
			format, err := common.ToString(v)
			if err != nil {
				return err
			}
			mediaType = "image/" + format
		}
		if s.image == nil {
			image := jsonx.NewObject(jsonx.M("data", data), jsonx.M("media_type", mediaType))
			p, err := s.handle.Part(jsonx.NewObject(jsonx.M("type", "image"), jsonx.M("image", image)))
			s.image = p
			return err
		}
		if err := s.reader.assign(s.image.AbsolutePath("image", "data"), data); err != nil {
			return err
		}
		return s.reader.assign(s.image.AbsolutePath("image", "media_type"), mediaType)
	}
	return nil
}

func (r *EventReader) assign(path ir.Path, value any) error {
	if value == jsonx.Undefined {
		return nil
	}
	old := r.b.Collector().Value(path)
	if old == jsonx.Undefined {
		return r.b.Assign(path, value)
	}
	if !deepEqual(old, value) {
		return jsonx.TypeErrorf("Responses snapshot conflicts with streamed value at %s", path.Key())
	}
	return nil
}

func (t *textTarget) append(value any) error {
	if value == "" {
		return nil
	}
	var ids []int
	if t.field != nil {
		id, err := t.r.turns.Builder().AppendRead(t.field, value)
		if err != nil {
			return err
		}
		ids = []int{id}
	}
	if err := t.r.b.Append(t.path, value, ids); err != nil {
		return err
	}
	if t.coordinates != nil {
		t.coordinates.Append(value.(string))
	}
	return nil
}

func (t *textTarget) snapshot(value any) error {
	text, ok := value.(string)
	if !ok {
		return jsonx.TypeErrorf("Responses text snapshot must be a string at %s", t.path.Key())
	}
	current, _ := t.r.b.Collector().Value(t.path).(string)
	if text == "" || text == current {
		return nil
	}
	if current == "" {
		return t.append(text)
	}
	var suffix string
	if strings.HasPrefix(text, current) {
		suffix = text[len(current):]
	} else {
		// A surrogate at the end of the prefix can become half of a pair.
		n := jsonx.UTF16Len(current)
		if jsonx.Slice(text, 0, n) != current {
			return jsonx.TypeErrorf("Responses snapshot cannot replace streamed text at %s", t.path.Key())
		}
		suffix = jsonx.Slice(text, n, jsonx.UTF16Len(text))
	}
	if t.field != nil {
		t.field.Invalidate()
		t.field = nil
	}
	return t.append(suffix)
}

func (s *readItem) reasoningTarget(field string, index int) (*textTarget, error) {
	if s.kind != "reasoning" {
		return nil, jsonx.TypeErrorf("Responses reasoning text requires a reasoning item")
	}
	if s.handle == nil {
		h, err := s.reader.b.Item(0, jsonx.NewObject(jsonx.M("type", "reasoning")))
		if err != nil {
			return nil, err
		}
		s.handle = h
	}
	targets := s.reasoning[field]
	if index < len(targets) {
		return targets[index], nil
	}
	if err := s.handle.Ensure(ir.Path{field}, jsonx.NewArray()); err != nil {
		return nil, err
	}
	if index > len(targets) {
		return nil, jsonx.TypeErrorf("Responses %s index is not contiguous", field)
	}
	if err := s.handle.Initialize(ir.Path{field, index}, ""); err != nil {
		return nil, err
	}
	target := s.partTarget(field, index, "text", s.handle.AbsolutePath(field, index))
	s.reasoning[field] = append(targets, target)
	return target, nil
}

func (s *readItem) reasoningSnapshot(field string, index int, v any) error {
	target, err := s.reasoningTarget(field, index)
	if err != nil {
		return err
	}
	part, err := common.ReadableObject(v, "text")
	if err != nil {
		return err
	}
	return target.snapshot(part.Field("text"))
}
