package host

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"weak"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// serializedRecord keeps the plugin's return value in its realm until the
// response encoder reaches it. Later hooks can still mutate shared objects.
type serializedRecord struct{ box *Reference }

// Plain hook results stay editable in Go. Only bridge calls need their
// original identity, so encoding them as JSON never enters the realm.
type storedData struct {
	ref      *Reference
	snapshot *jsonx.Array
}

func storedHook(f *Function, receiver any, args ...any) (jsonx.Value, error) {
	return f.realm.run(context.Background(), "storedHook", f, receiver, args)
}

func (r *realm) encodeStored(link storedData, value any) *jsonx.Array {
	out := jsonx.NewArray("stored", num(link.ref.id), r.encode(goHandle{value}))
	// Equal text can represent either a raw token or an ordinary number.
	if link.snapshot != nil && !reflect.DeepEqual(r.decode(link.snapshot), value) {
		out.Append(r.encodeData(value))
	}
	return out
}

func (r *realm) updateStored(pair *jsonx.Array) {
	target := r.decode(pair.At(0)).(goHandle).value
	data := asArray(pair.At(1))
	if data.At(0) == "liveArray" {
		array := target.(*jsonx.Array)
		ref := r.ref(integer(data.At(1)))
		items := make([]any, integer(data.At(2)))
		encode := r.decode(data.At(3))
		for i := range items {
			items[i] = object("toJSON", jsonx.ToJSONFunc(func(jsonx.Value, string) (jsonx.Value, error) {
				// The first call runs every toJSON. Sync mutations back for the
				// next traversal without resizing this traversal's snapshot.
				if i == 0 {
					return encodedText(CallSync(context.Background(), encode, array, i))
				}
				return encodedText(CallSync(context.Background(), encode, nil, i))
			}))
		}
		*array = *jsonx.NewArray(items...)
		retained.Store(weak.Make(array), storedData{ref: ref})
		return
	}
	next := r.decode(data)
	switch x := target.(type) {
	case *jsonx.Object:
		obj := next.(*jsonx.Object)
		*x = *obj
		retained.Store(weak.Make(x), retention(obj))
	case *jsonx.Array:
		array := next.(*jsonx.Array)
		*x = *array
		retained.Store(weak.Make(x), retention(array))
	}
}

type exportCall struct {
	reg    *Reference
	record *jsonx.Object
	manual []jsonx.Value
	err    error
}

// ExportBatch keeps eager serializers and the final JSON encoding in one VM
// turn. Crossing the Go bridge between kinds drains the entire job queue.
type ExportBatch struct {
	vm      *realm
	groups  []any
	indices []int
}

func (b *ExportBatch) AddKind(ctx context.Context, rows []jsonx.Value, indices []int) error {
	first, plugin := rows[indices[0]].(*exportCall)
	if !plugin {
		if b.vm != nil {
			b.groups = append(b.groups, nil)
		}
		return nil
	}
	if b.vm != nil && first.reg.realm != b.vm {
		if err := b.Flush(ctx, rows); err != nil {
			return err
		}
	}
	b.vm = first.reg.realm
	args := make([]any, len(indices))
	for i, index := range indices {
		call := rows[index].(*exportCall)
		if call.err != nil {
			return call.err
		}
		args[i] = []any{index, call.record, call.manual}
	}
	b.groups = append(b.groups, []any{first.reg, args})
	b.indices = append(b.indices, indices...)
	return nil
}

// Flush executes pending hooks before a lease ends. Preserve live JS objects
// for toJSON until every kind has succeeded.
func (b *ExportBatch) Flush(ctx context.Context, rows []jsonx.Value) error {
	if b.vm == nil {
		return nil
	}
	defer func() { *b = ExportBatch{} }()
	refs, err := b.vm.run(ctx, "serializeExports", b.groups, nil)
	if err != nil {
		return err
	}
	for i, ref := range refs.(*jsonx.Array).All() {
		rows[b.indices[i]] = &serializedRecord{ref.(*Reference)}
	}
	return nil
}

func (b *ExportBatch) Encode(ctx context.Context, rows []jsonx.Value) error {
	if b.vm == nil {
		return EncodeRecordRows(ctx, rows)
	}
	prior := make([]any, 0)
	var indices []int
	for i, row := range rows {
		switch v := row.(type) {
		case *serializedRecord:
			if v.box.realm != b.vm {
				if err := b.Flush(ctx, rows); err != nil {
					return err
				}
				return EncodeRecordRows(ctx, rows)
			}
			prior = append(prior, []any{i, v.box})
		case *exportCall:
		default:
			continue
		}
		indices = append(indices, i)
	}
	defer func() { *b = ExportBatch{} }()
	result, err := b.vm.run(ctx, "serializeExports", b.groups, prior)
	if err != nil {
		return err
	}
	for i, text := range result.(*jsonx.Array).All() {
		converted, err := rewriteSerializedUpstreamOptions(text.(string))
		if err != nil {
			return err
		}
		rows[indices[i]] = json.RawMessage(converted)
	}
	return nil
}

type recordBatch struct {
	vm      *realm
	indices []int
	inputs  []any
}

type recordError struct{ message, cause string }

func (e *recordError) Error() string { return e.message }
func (e *recordError) CauseValue() jsonx.Value {
	if e.cause == "" {
		return jsonx.Undefined
	}
	return json.RawMessage(e.cause)
}

var dashboardBox jsonx.Symbol

// EncodeRecordRows keeps an array's toJSON calls in the same JS turn. A
// promise queued by one row must not run before the next row is encoded.
func EncodeRecordRows(ctx context.Context, rows []jsonx.Value) error {
	var batches []*recordBatch
	byRealm := make(map[*realm]*recordBatch)
	for i, row := range rows {
		var box *Reference
		var fields *jsonx.Object
		switch v := row.(type) {
		case *serializedRecord:
			box = v.box
		case *jsonx.Object:
			if ref, ok := v.Symbol(&dashboardBox); ok {
				box = ref.(*Reference)
				fields = v.ShallowCopyWithout("toJSON")
			}
		}
		if box == nil {
			continue
		}
		b := byRealm[box.realm]
		if b == nil {
			b = &recordBatch{vm: box.realm}
			byRealm[box.realm] = b
			batches = append(batches, b)
		}
		b.indices = append(b.indices, i)
		b.inputs = append(b.inputs, []any{box, strconv.Itoa(i), fields})
	}

	first := len(rows)
	var failure error
	for _, b := range batches {
		var v any
		var err error
		_, export := rows[b.indices[0]].(*serializedRecord)
		if len(batches) > 1 && export {
			// Isolated realms each need one turn. Compare failures by array index.
			n, _ := slices.BinarySearch(b.indices, first)
			if n == 0 {
				break
			}
			failed := -1
			v, err = b.vm.run(ctx, "encodeExports", b.inputs[:n], func(i any) { failed = integer(i) })
			if failed >= 0 && err != nil {
				first, failure = b.indices[failed], err
				continue
			}
		} else {
			v, err = b.vm.run(ctx, "encodeRecords", b.inputs)
		}
		if err != nil {
			return err
		}
		for i, text := range v.(*jsonx.Array).All() {
			converted, err := rewriteSerializedUpstreamOptions(text.(string))
			if err != nil {
				return err
			}
			rows[b.indices[i]] = json.RawMessage(converted)
		}
	}
	return failure
}

func recordSerializer(raw *jsonx.Object, name string) cp.RecordSerializer {
	return func(base *jsonx.Object, u *shared.UpstreamRecord, manual []jsonx.Value) (jsonx.Value, error) {
		f, ok := raw.Field(name).(*Function)
		if !ok {
			return nil, jsonx.TypeErrorf("%s is not a function", name)
		}
		projected, err := legacyBase(base)
		if err != nil {
			return nil, err
		}
		input, err := legacyRecord(u)
		if err != nil {
			return nil, err
		}
		legacyManual, err := legacyManualValues(manual)
		if err != nil {
			return nil, err
		}
		v, err := f.realm.run(context.Background(), "serializeRecord", f, raw, []any{projected, input, legacyManual})
		if err != nil {
			return nil, err
		}
		return &serializedRecord{v.(*Reference)}, nil
	}
}

func (r *serializedRecord) ToJSON(key string) (jsonx.Value, error) {
	return encodeRecord(r.box, key, nil)
}

func encodeRecord(box *Reference, key string, fields *jsonx.Object) (jsonx.Value, error) {
	value, err := box.realm.run(context.Background(), "encodeRecord", box, key, fields)
	if err != nil {
		return nil, err
	}
	text, err := rewriteSerializedUpstreamOptions(value.(string))
	if err != nil {
		return nil, err
	}
	return json.RawMessage(text), nil
}

func encodedText(text any, err error) (jsonx.Value, error) {
	if err != nil {
		return nil, err
	}
	return json.RawMessage(text.(string)), nil
}

// Keep projection, filtering and cache hooks in one realm so that no
// intermediate getter, shared object or exception crosses the bridge.
func dashboardSerializer(reg *Reference) cp.DashboardSerializer {
	return func(ctx context.Context, inputs []cp.DashboardInput, known map[string]bool) ([]*jsonx.Object, error) {
		ids := make([]string, 0, len(known)+len(shared.DirectFallbackIDs))
		ids = append(ids, shared.DirectFallbackIDs...)
		for id, ok := range known {
			if ok {
				ids = append(ids, id)
			}
		}
		rows := jsonx.NewArray()
		for _, in := range inputs {
			var count any
			if in.Count != nil {
				count = *in.Count
			}
			input, err := legacyRecord(&in.Record.UpstreamRecord)
			if err != nil {
				return nil, err
			}
			input.Assign(StoredFields(in.Record))
			manual, err := legacyManualValue(in.Manual)
			if err != nil {
				return nil, err
			}
			rows.Append(object("u", input, "includeQuota", in.IncludeQuota, "full", in.Full, "manual", manual, "modelCount", count))
		}
		result, err := reg.realm.run(ctx, "dashboard", reg, rows, ids)
		if err != nil {
			return nil, err
		}
		out := make([]*jsonx.Object, len(inputs))
		for i, item := range result.(*jsonx.Array).All() {
			box := item.(*Reference)
			out[i] = object("toJSON", jsonx.ToJSONFunc(func(receiver jsonx.Value, key string) (jsonx.Value, error) {
				return encodeRecord(box, key, receiver.(*jsonx.Object).ShallowCopyWithout("toJSON"))
			}))
			out[i].SetSymbol(&dashboardBox, box)
		}
		return out, nil
	}
}
