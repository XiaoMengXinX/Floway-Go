package openairesponses

import (
	"fmt"
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func encryptedUpstreamError(name string) error {
	return j.TypeErrorf("Plaintext collaboration upstream returned encrypted arguments for '%s'", name)
}
func (r identityRewrite) clientItem(item any) (any, error) {
	typ, err := jsProperty(item, "type")
	if err != nil {
		return nil, err
	}
	if typ != "additional_tools" && typ != "tool_search_output" && typ != "function_call" && typ != "custom_tool_call" {
		return item, nil
	}
	object := item.(*j.Object)
	if typ == "additional_tools" || typ == "tool_search_output" {
		tools, err := rewriteToolsValue(object.Field("tools"), r.from, r.to)
		if err != nil {
			return nil, err
		}
		return with(object, "tools", tools), nil
	}
	out := r.rewriteIdentity(object)
	if out == object || out.Field("type") == "custom_tool_call" {
		return out, nil
	}
	name := str(out, "name")
	if messageActions[name] {
		if encryptedArgs(out) {
			return nil, encryptedUpstreamError(name)
		}
		out.Set("encrypted_function_args", j.NewArray())
	}
	return out, nil
}

type binding struct {
	identity  *j.Object
	encrypted bool
	keys      map[string]bool
}
type clientRestorer struct {
	identityRewrite
	bindings map[string]*binding
}

func newClientRestorer(target string, names []string) *clientRestorer {
	if target == clientNamespace {
		names = nil
	}
	return &clientRestorer{identityRewrite{target, clientNamespace, setOf(names), nil}, map[string]*binding{}}
}
func (r *clientRestorer) normalize(o *j.Object) *j.Object {
	name, ok := o.String("name")
	if r.from == clientNamespace || !ok || !nullish(o.Field("namespace")) {
		return o
	}
	for _, sep := range []string{"__", "."} {
		if i := strings.LastIndex(name, sep); i > 0 {
			return j.NewObject(j.M("namespace", name[:i]), j.M("name", name[i+len(sep):]))
		}
	}
	return o
}
func (r *clientRestorer) bind(value *j.Object, index any) (*j.Object, error) {
	same := r.identityRewrite
	same.to = r.from
	o := same.rewriteIdentity(value)
	b := &binding{identity: j.NewObject(), encrypted: encryptedArgs(o), keys: map[string]bool{}}
	merge := func(part *j.Object) error {
		part = r.normalize(part)
		for _, k := range []string{"namespace", "name"} {
			v := part.Field(k)
			if v == j.Undefined {
				continue
			}
			if _, ok := v.(string); !ok || b.identity.Has(k) && b.identity.Field(k) != v {
				return j.TypeErrorf("Conflicting collaboration stream call identity")
			}
			b.identity.Set(k, v)
		}
		return nil
	}
	var keys []string
	for _, k := range []string{"id", "item_id", "call_id"} {
		if id, ok := o.String(k); ok {
			prefix := "id:"
			if k == "call_id" {
				prefix = "call:"
			}
			keys = append(keys, prefix+id)
		}
	}
	if n, ok := j.ReadSafeInteger(index); ok {
		keys = append(keys, fmt.Sprintf("index:%d", n))
	}
	for _, k := range keys {
		if b.keys[k] {
			continue
		}
		b.keys[k] = true
		if old := r.bindings[k]; old != nil {
			if err := merge(old.identity); err != nil {
				return nil, err
			}
			b.encrypted = b.encrypted || old.encrypted
			for key := range old.keys {
				b.keys[key] = true
			}
		}
	}
	if o.Field("type") == "function_call" || o.Field("type") == "response.function_call_arguments.done" {
		if err := merge(o); err != nil {
			return nil, err
		}
	}
	for k := range b.keys {
		r.bindings[k] = b
	}
	if b.identity.Field("namespace") != r.from {
		return o, nil
	}
	name := str(b.identity, "name")
	if messageActions[name] && b.encrypted {
		return nil, encryptedUpstreamError(name)
	}
	if o.Field("type") == "function_call" {
		o = with(o, "namespace", r.from)
		if b.identity.Has("name") {
			o.Set("name", name)
		}
	} else if o.Has("namespace") {
		o = with(o, "namespace", r.from)
	}
	return o, nil
}
func (r *clientRestorer) bindItem(item any, index any) (any, error) {
	typ, err := jsProperty(item, "type")
	if err != nil {
		return nil, err
	}
	if typ == "function_call" {
		item, err = r.bind(item.(*j.Object), index)
		if err != nil {
			return nil, err
		}
	}
	return item, nil
}
func (r *clientRestorer) restoreItem(item any, index any) (any, error) {
	bound, err := r.bindItem(item, index)
	if err != nil {
		return nil, err
	}
	return r.clientItem(bound)
}
func (r *clientRestorer) clientResponse(response *j.Object, original *j.Array) (*j.Object, error) {
	output := j.NewArray()
	for i, v := range original.All() {
		item, err := r.bindItem(v, j.Int(int64(i)))
		if err != nil {
			return nil, err
		}
		output.Append(item)
	}
	for i, v := range output.All() {
		item, err := r.clientItem(v)
		if err != nil {
			return nil, err
		}
		output.Set(i, item)
	}
	out, err := r.rewriteSelections(response)
	if err != nil {
		return nil, err
	}
	out.Set("output", output)
	return out, nil
}
func (r *clientRestorer) restore(e *j.Object) (*j.Object, error) {
	typ := str(e, "type")
	index := e.Field("output_index")
	switch typ {
	case "response.output_item.added", "response.output_item.done":
		item, err := r.restoreItem(e.Field("item"), index)
		if err != nil {
			return nil, err
		}
		return with(e, "item", item), nil
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		out, err := r.bind(e, index)
		if err != nil {
			return nil, err
		}
		var b *binding
		if id, ok := e.String("item_id"); ok {
			b = r.bindings["id:"+id]
		}
		if n, ok := j.ReadSafeInteger(index); ok && b == nil {
			b = r.bindings[fmt.Sprintf("index:%d", n)]
		}
		if b == nil || b.identity.Field("namespace") != r.from {
			return e, nil
		}
		out = out.ShallowCopy()
		if out.Has("namespace") {
			out = with(out, "namespace", clientNamespace)
		}
		if typ == "response.function_call_arguments.done" && messageActions[str(b.identity, "name")] {
			out = with(out, "encrypted_function_args", j.NewArray())
		}
		return out, nil
	}
	if lifecycle(typ) {
		response, err := protocol.ReadableObject(e.Field("response"), "output")
		if err != nil {
			return nil, err
		}
		rawOutput := any(j.Undefined)
		if response != nil {
			rawOutput = response.Field("output")
		}
		output, ok := rawOutput.(*j.Array)
		switch {
		case ok:
		case nullish(rawOutput):
			_, err := protocol.ReadableObject(rawOutput, "map")
			return nil, err
		default:
			return nil, j.TypeErrorf("event.response.output.map is not a function")
		}
		response, err = r.clientResponse(response, output)
		if err != nil {
			return nil, err
		}
		return with(e, "response", response), nil
	}
	return e, nil
}
