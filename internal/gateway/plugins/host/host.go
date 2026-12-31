// Package host runs server plugin modules in a shared QuickJS realm.
package host

import (
	"context"
	"fmt"
	"sync"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Modules owns the shallow copies exposed by a host import.
type Modules struct{ namespaces map[string]*Namespace }
type Namespace struct {
	name    string
	exports *jsonx.Object
}

func FreezeHostModules(modules *jsonx.Object) *Modules {
	out := &Modules{make(map[string]*Namespace, modules.Len())}
	for spec, v := range modules.All() {
		out.namespaces[spec] = &Namespace{exports: v.(*jsonx.Object).ShallowCopy()}
	}
	return out
}

type disallowedImport string

func (name disallowedImport) Error() string {
	return "Disallowed host module import: \"" + string(name) + "\""
}

func CreateHostImport(modules *Modules) plugins.HostImport {
	return func(spec string) (any, error) {
		ns, ok := modules.namespaces[spec]
		if !ok {
			return nil, disallowedImport(spec)
		}
		return ns, nil
	}
}

var processRealm = sync.OnceValues(newRealm)

// LoadServerModule takes the materialized URL and its audited source. QuickJS
// keeps the module record even if the file is evicted from the loader cache.
func LoadServerModule(ctx context.Context, fileURL string, opts plugins.LoadOptions) (plugins.PluginModule, error) {
	r, err := processRealm()
	if err != nil {
		return nil, err
	}
	return r.load(ctx, fileURL, opts)
}
func (r *realm) load(ctx context.Context, fileURL string, opts plugins.LoadOptions) (*Module, error) {
	r.mu.Lock()
	if _, ok := r.sources[fileURL]; !ok {
		r.sources[fileURL] = opts.Source
	}
	r.mu.Unlock()
	mod, err := r.run(ctx, "import", fileURL)
	if err != nil {
		return nil, err
	}
	return InstantiatePluginFactory(ctx, "server", opts.PluginID, mod, opts.HostImport)
}

// InstantiatePluginFactory validates the result synchronously, even when the
// factory happens to return a promise.
func InstantiatePluginFactory(ctx context.Context, side, id string, mod any, hostImport plugins.HostImport) (*Module, error) {
	entry, ok := mod.(*Reference)
	if !ok {
		return nil, fmt.Errorf("Plugin \"%s\" %s entry must default-export a factory function", id, side)
	}
	v, err := entry.realm.run(ctx, "instantiate", side, id, entry, hostImport)
	if err != nil {
		return nil, err
	}
	return &Module{v.(*Reference)}, nil
}

type Module struct{ *Reference }

func (m *Module) Setup(ctx context.Context, setup *jsonx.Object) error {
	_, err := m.realm.run(ctx, "setup", m.Reference, setup)
	return err
}

func (m *Module) Keys(ctx context.Context) ([]string, error) {
	v, err := m.realm.run(ctx, "keys", m.Reference)
	if err != nil {
		return nil, err
	}
	return stringsOf(v.(*jsonx.Array)), nil
}

func stringsOf(a *jsonx.Array) []string {
	s := make([]string, a.Len())
	for i, v := range a.All() {
		s[i], _ = v.(string)
	}
	return s
}

// Function and Reference retain JS identity across calls into Go.
type Function struct{ *Reference }
type Reference struct {
	realm *realm
	id    int
}

func Call(ctx context.Context, fn, receiver any, args ...any) (any, error) {
	f, ok := fn.(*Function)
	if !ok {
		return nil, jsonx.TypeErrorf("%s is not a function", fn)
	}
	return f.realm.run(ctx, "call", f, receiver, args)
}

type Exception struct {
	Name, Message, Stack string
	Cause                error
	streams              []any
	transport            bool
}

func (e *Exception) TransportFailure() bool { return e.transport }
func (e *Exception) Error() string          { return e.Message }
func (e *Exception) ErrorName() string      { return e.Name }
func (e *Exception) Unwrap() error          { return e.Cause }

// Value reads the current value, including properties inherited from a prototype.
func (v *Reference) Value(ctx context.Context, key string) (any, error) {
	return v.realm.run(ctx, "get", v, key)
}

func (m *Module) Value(ctx context.Context, key string) (any, error) {
	return m.Reference.Value(ctx, key)
}

// RegistrationCallback receives a JS registration value without reading its
// properties, so getters run when the value is staged.
type RegistrationCallback func(any)

// SnapshotRegistration materializes a registration value read at setup time.
func SnapshotRegistration(ctx context.Context, value any) (*jsonx.Object, error) {
	switch v := value.(type) {
	case *jsonx.Object:
		return RefreshRegistration(ctx, v)
	case *Reference:
		snapshot, err := v.realm.run(ctx, "snapshot", v)
		return asObject(snapshot), err
	default:
		return nil, nil
	}
}

// RefreshRegistration reads the retained object again at each staging boundary.
func RefreshRegistration(ctx context.Context, raw *jsonx.Object) (*jsonx.Object, error) {
	ref := retainedRef(raw)
	if ref == nil {
		return raw, nil
	}
	snapshot, err := ref.realm.run(ctx, "snapshot", ref)
	return asObject(snapshot), err
}

// ValidateBlueprint calls serializeBlueprint synchronously and checks the kind
// of its result, including array results that carry a kind property.
func ValidateBlueprint(ctx context.Context, fn, receiver, base any, kind string) error {
	f, ok := fn.(*Function)
	if !ok {
		return jsonx.TypeErrorf("%s is not a function", fn)
	}
	_, err := f.realm.run(ctx, "blueprint", f, receiver, base, kind)
	return err
}

// CallSync returns a promise object as-is, without awaiting its settlement.
func CallSync(ctx context.Context, fn, receiver any, args ...any) (any, error) {
	f, ok := fn.(*Function)
	if !ok {
		return nil, jsonx.TypeErrorf("%s is not a function", fn)
	}
	if active, ok := ctx.(*callbackContext); ok && active.realm == f.realm {
		return f.realm.direct(f, receiver, args)
	}
	return f.realm.run(ctx, "sync", f, receiver, args)
}

type SetupCallback func(args []any)
