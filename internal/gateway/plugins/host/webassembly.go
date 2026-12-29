package host

import (
	"context"
	"math"
	"runtime"
	"slices"
	"strconv"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// A separate runtime per instance lets two instances bind different JS
// callbacks to the same imported module name.
func compileWasm(ctx context.Context, source []byte) (wazero.Runtime, wazero.CompiledModule, error) {
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter().WithCustomSections(true).WithCloseOnContextDone(true))
	mod, err := rt.CompileModule(ctx, source)
	if err != nil {
		rt.Close(ctx)
		return nil, nil, err
	}
	return rt, mod, nil
}

func describeWasm(ctx context.Context, args []any) (any, error) {
	rt, mod, err := compileWasm(ctx, args[0].([]byte))
	if err != nil {
		return nil, err
	}
	defer rt.Close(ctx)
	imports, exports, sections := jsonx.NewArray(), jsonx.NewArray(), jsonx.NewArray()
	for _, def := range mod.ImportedFunctions() {
		ns, name, _ := def.Import()
		imports.Append(object("module", ns, "name", name, "kind", "function"))
	}
	for _, def := range mod.ImportedMemories() {
		ns, name, _ := def.Import()
		imports.Append(object("module", ns, "name", name, "kind", "memory"))
	}
	for _, name := range wasmFunctionNames(mod) {
		exports.Append(object("name", name, "kind", "function"))
	}
	for name := range mod.ExportedMemories() {
		exports.Append(object("name", name, "kind", "memory"))
	}
	for _, s := range mod.CustomSections() {
		sections.Append(object("name", s.Name(), "data", s.Data()))
	}
	return object("imports", imports, "exports", exports, "sections", sections), nil
}

func wasmFunctionNames(mod wazero.CompiledModule) []string {
	funcs := mod.ExportedFunctions()
	names := make([]string, 0, len(funcs))
	for name := range funcs {
		names = append(names, name)
	}
	slices.Sort(names)
	slices.SortStableFunc(names, func(a, b string) int { return int(funcs[a].Index()) - int(funcs[b].Index()) })
	return names
}

func wasmDecode(types []api.ValueType, data []uint64) []any {
	out := make([]any, len(types))
	for i, t := range types {
		switch t {
		case api.ValueTypeI32:
			out[i] = int(int32(data[i]))
		case api.ValueTypeI64:
			out[i] = strconv.FormatInt(int64(data[i]), 10)
		case api.ValueTypeF32:
			out[i] = float64(api.DecodeF32(data[i]))
		case api.ValueTypeF64:
			out[i] = api.DecodeF64(data[i])
		}
	}
	return out
}
func wasmEncode(types []api.ValueType, in []any, stack []uint64) {
	for i, t := range types {
		if t == api.ValueTypeI64 {
			n, err := strconv.ParseInt(str(in[i]), 10, 64)
			if err != nil {
				panic(err)
			}
			stack[i] = uint64(n)
			continue
		}
		n := in[i].(jsonx.Number).Float64()
		switch t {
		case api.ValueTypeI32:
			stack[i] = uint64(uint32(int32(n)))
		case api.ValueTypeF32:
			stack[i] = api.EncodeF32(float32(n))
		case api.ValueTypeF64:
			stack[i] = math.Float64bits(n)
		}
	}
}

func wasmSignature(def api.FunctionDefinition) *jsonx.Object {
	return object("params", []byte(def.ParamTypes()), "results", []byte(def.ResultTypes()), "index", int(def.Index()))
}
func instantiateWasm(ctx context.Context, args []any) (any, error) {
	rt, mod, err := compileWasm(ctx, args[0].([]byte))
	if err != nil {
		return nil, err
	}
	defer func() {
		if rt != nil {
			rt.Close(ctx)
		}
	}()
	builders := map[string]wazero.HostModuleBuilder{}
	for _, def := range mod.ImportedFunctions() {
		ns, name, _ := def.Import()
		if builders[ns] == nil {
			builders[ns] = rt.NewHostModuleBuilder(ns)
		}
		fn, err := CallSync(ctx, args[1], jsonx.Undefined, ns, name, wasmSignature(def))
		if err != nil {
			return nil, err
		}
		call := api.GoFunc(func(ctx context.Context, stack []uint64) {
			v, err := CallSync(ctx, fn, jsonx.Undefined, wasmDecode(def.ParamTypes(), stack))
			if err != nil {
				panic(err)
			}
			wasmEncode(def.ResultTypes(), asArray(v).Items(), stack)
		})
		builders[ns].NewFunctionBuilder().WithGoFunction(call, def.ParamTypes(), def.ResultTypes()).Export(name)
	}
	for _, b := range builders {
		if _, err := b.Instantiate(ctx); err != nil {
			return nil, err
		}
	}
	instance, err := rt.InstantiateModule(ctx, mod, wazero.NewModuleConfig().WithName("").WithStartFunctions())
	if err != nil {
		return nil, err
	}
	// The callbacks for functions and memory share the instance lifetime.
	owner := new([32]byte)
	runtime.AddCleanup(owner, func(r wazero.Runtime) { r.Close(context.Background()) }, rt)
	rt = nil
	out := jsonx.NewObject()
	for _, name := range wasmFunctionNames(mod) {
		fn := instance.ExportedFunction(name)
		def := fn.Definition()
		info := wasmSignature(def)
		info.Set("call", callback(func(ctx context.Context, args []any) (any, error) {
			defer runtime.KeepAlive(owner)
			stack := make([]uint64, len(def.ParamTypes()))
			wasmEncode(def.ParamTypes(), args, stack)
			v, err := fn.Call(ctx, stack...)
			if err != nil {
				return nil, err
			}
			return wasmDecode(def.ResultTypes(), v), nil
		}))
		out.Set(name, info)
	}
	for name := range mod.ExportedMemories() {
		mem := instance.ExportedMemory(name)
		out.Set(name, object("read", callback(func(context.Context, []any) (any, error) {
			defer runtime.KeepAlive(owner)
			b, _ := mem.Read(0, mem.Size())
			return b, nil
		}), "write", callback(func(_ context.Context, a []any) (any, error) {
			defer runtime.KeepAlive(owner)
			return mem.Write(0, a[0].([]byte)), nil
		}), "grow", callback(func(_ context.Context, a []any) (any, error) {
			defer runtime.KeepAlive(owner)
			prev, ok := mem.Grow(uint32(integer(a[0])))
			if !ok {
				return -1, nil
			}
			return int(prev), nil
		})))
	}
	return out, nil
}
