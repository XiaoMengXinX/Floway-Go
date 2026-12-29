package ir_test

import (
	"errors"
	"iter"
	"math"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/protocoltest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func unitValue(unit ir.Unit) any {
	return jsonx.NewObject(jsonx.M("kind", string(unit.Kind)), jsonx.M("path", translatetest.PathValue(unit.Path)))
}

func unitValues(units []ir.Unit) any {
	array := jsonx.NewArray()
	for _, unit := range units {
		array.Append(unitValue(unit))
	}
	return array
}

func units(value any) []ir.Unit {
	var units []ir.Unit
	for _, object := range translatetest.Objects(value) {
		kind, _ := object.String("kind")
		units = append(units, ir.Unit{Kind: ir.UnitKind(kind), Path: translatetest.Path(object.Field("path"))})
	}
	return units
}

func object(value any) *jsonx.Object { return value.(*jsonx.Object) }

func done(err error) (any, error) { return jsonx.Undefined, err }

func TestVectors(t *testing.T) {
	t.Parallel()
	path := translatetest.Path
	markers := translatetest.Markers(testvec.Markers{
		"$undefined": func(d *testvec.Decoder, _ *jsonx.Object) (any, error) {
			if d.Expected {
				return jsonx.Undefined, nil
			}
			return ir.Missing, nil
		},
		"$handle": func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
			d.Consume("path", "index")
			return marker, nil
		},
	})
	testvec.RunWith(t, testvec.Options{Markers: markers, Parallel: true}, testvec.Handlers{
		"requireStreaming": func(c *testvec.Case) {
			err := ir.RequireStreaming(object(c.Arg(0)))
			c.Check(err == nil, err)
		},
		"irPathKey": func(c *testvec.Case) { c.Check(path(c.Arg(0)).Key(), nil) },
		"valueAt":   func(c *testvec.Case) { c.Check(ir.ValueAt(c.Arg(0), path(c.Arg(1))), nil) },
		"irItemPath": func(c *testvec.Case) {
			c.Check(translatetest.PathValue(ir.ItemPath(testvec.IntArg(c, 0), testvec.IntArg(c, 1))), nil)
		},
		"irPartPath": func(c *testvec.Case) {
			c.Check(translatetest.PathValue(ir.PartPath(testvec.IntArg(c, 0), testvec.IntArg(c, 1), testvec.IntArg(c, 2))), nil)
		},
		"irUnitPath": func(c *testvec.Case) {
			var indexes []int
			for i := 1; i < len(c.Args()); i++ {
				indexes = append(indexes, testvec.IntArg(c, i))
			}
			got, err := ir.UnitPath(ir.UnitKind(testvec.Arg[string](c, 0)), indexes...)
			c.Check(translatetest.PathValue(got), err)
		},
		"isIRItemPath": func(c *testvec.Case) { c.Check(ir.IsItemPath(path(c.Arg(0)), object(c.Arg(1))), nil) },
		"isIRPartPath": func(c *testvec.Case) { c.Check(ir.IsPartPath(path(c.Arg(0)), object(c.Arg(1))), nil) },
		"irUnitChain": func(c *testvec.Case) {
			resolved, _ := ir.ResolvePath(path(c.Arg(0)), object(c.Arg(1)))
			c.Check(unitValues(resolved.Units), nil)
		},
		"resolveIRPath": func(c *testvec.Case) {
			resolved, ok := ir.ResolvePath(path(c.Arg(0)), object(c.Arg(1)))
			if !ok {
				c.Check(jsonx.Undefined, nil)
				return
			}
			c.Check(jsonx.NewObject(
				jsonx.M("kind", resolved.Kind), jsonx.M("append", resolved.Append), jsonx.M("absent", resolved.Absent),
				jsonx.M("units", unitValues(resolved.Units)),
			), nil)
		},
		"irEndedUnit": func(c *testvec.Case) {
			unit, ok := ir.EndedUnit(translatetest.Record(c.Arg(0)))
			if !ok {
				c.Check(jsonx.Undefined, nil)
				return
			}
			c.Check(unitValue(unit), nil)
		},
		"irRecordOwnerPaths": func(c *testvec.Case) {
			paths := jsonx.NewArray()
			for _, path := range ir.RecordOwnerPaths(translatetest.Record(c.Arg(0)), object(c.Arg(1))) {
				paths.Append(translatetest.PathValue(path))
			}
			c.Check(paths, nil)
		},

		"createLifecycle": func(c *testvec.Case) {
			lifecycle := ir.NewLifecycle()
			protocoltest.RunOps(c, func(method string, args []any) (any, error) {
				switch method {
				case "openUnit":
					lifecycle.OpenUnit(units(args[0]))
					return done(nil)
				case "closeUnit":
					return done(lifecycle.CloseUnit(units(args[0])))
				case "assertWritable":
					return done(lifecycle.RequireWritable(units(args[0]), path(args[1])))
				case "assertFinishable":
					return done(lifecycle.RequireFinishable())
				case "isOpen":
					return lifecycle.IsOpen(path(args[0])), nil
				case "isClosed":
					return lifecycle.IsClosed(path(args[0])), nil
				}
				return nil, errors.New("unknown method " + method)
			})
		},
		"createIRUnitQueue": func(c *testvec.Case) {
			var queue ir.UnitQueue[any]
			protocoltest.RunOps(c, func(method string, args []any) (any, error) {
				switch method {
				case "head":
					if head, ok := queue.Head(); ok {
						return head, nil
					}
				case "enqueue":
					queue.Enqueue(args[0])
				case "dropHead":
					queue.DropHead()
				}
				return done(nil)
			})
		},
		"createIRUnitIndexAllocator": func(c *testvec.Case) {
			var allocator ir.UnitIndexAllocator
			protocoltest.RunOps(c, func(method string, args []any) (any, error) {
				switch method {
				case "open":
					return allocator.Open(path(args[0]))
				case "get":
					return allocator.Get(path(args[0]))
				}
				return done(allocator.Close(path(args[0])))
			})
		},
		"createIRUnitRegistry": func(c *testvec.Case) {
			var registry ir.UnitRegistry[any]
			found := func(value any, ok bool) (any, error) {
				if !ok {
					return done(nil)
				}
				return value, nil
			}
			protocoltest.RunOps(c, func(method string, args []any) (any, error) {
				switch method {
				case "set":
					registry.Set(path(args[0]), args[1])
				case "get":
					return found(registry.Get(path(args[0])))
				case "has":
					_, ok := registry.Get(path(args[0]))
					return ok, nil
				case "delete":
					registry.Delete(path(args[0]))
				case "forRecord":
					return found(registry.ForRecord(translatetest.Record(args[0]), object(args[1])))
				}
				return done(nil)
			})
		},
		"createIRCollector": func(c *testvec.Case) {
			collector := ir.NewCollector()
			protocoltest.RunOps(c, func(method string, args []any) (any, error) {
				switch method {
				case "applyWrite":
					write := translatetest.Record(args[0])
					before := jsonx.Clone(args[0])
					changed, err := collector.Apply(write)
					if !jsonx.Equal(before, args[0]) {
						c.Error("a record was modified")
					}
					return changed, err
				case "applyEvent":
					_, err := collector.Apply(translatetest.Record(args[0]))
					return done(err)
				case "state":
					return collector.State(), nil
				case "value":
					return collector.Value(path(args[0])), nil
				case "valueOrAbsent":
					return collector.ValueOrAbsent(path(args[0])), nil
				case "isOpen":
					return collector.IsOpen(path(args[0])), nil
				}
				return nil, errors.New("unknown method " + method)
			})
		},
		"createIRBuilder": checkBuilder,
		"consumeIRRecords": func(c *testvec.Case) {
			stream := testvec.Arg[*testvec.Stream](c, 0)
			raw, _ := c.Raw.Object("result")
			want, _ := raw.Array("$stream")
			collector, records := ir.Consume(recordStream(stream.Items))
			count := 0
			for record, err := range records {
				if err != nil {
					c.Diff("error", jsonx.NewObject(jsonx.M("$error", raw.Field("$error"))), testvec.ErrorOf(err))
					break
				}
				if count == want.Len() {
					c.Fatalf("got more than %d records", count)
				}
				c.Diff("record", want.At(count), jsonx.NewObject(
					jsonx.M("record", translatetest.RecordValue(record)), jsonx.M("state", collector.State()),
				))
				count++
			}
			if count != want.Len() {
				c.Errorf("got %d records, want %d", count, want.Len())
			}
		},
	})
}

func recordStream(items []any) iter.Seq2[ir.Record, error] {
	return func(yield func(ir.Record, error) bool) {
		for _, item := range items {
			if !yield(translatetest.Record(item), nil) {
				return
			}
		}
	}
}

// handle is what choice, item and part handles have in common.
type handle interface {
	Path() ir.Path
	Index() int
	IsOpen() bool
	AbsolutePath(path ...any) ir.Path
	Current(path ...any) jsonx.Value
	Initialize(path ir.Path, value jsonx.Value) error
	Assign(path ir.Path, value jsonx.Value) error
	Append(path ir.Path, value jsonx.Value, fragmentIDs []int) error
	Ensure(path ir.Path, initial jsonx.Value) error
}

func checkBuilder(c *testvec.Case) {
	builder := ir.NewBuilder()
	var handles []handle
	register := func(h handle, err error) (any, error) {
		if err != nil {
			return nil, err
		}
		at := len(handles)
		for i, known := range handles {
			if known == h {
				at = i
			}
		}
		if at == len(handles) {
			handles = append(handles, h)
		}
		return handleValue{at, h}, nil
	}
	relative := func(value any) ir.Path {
		if text, ok := value.(string); ok {
			return ir.Path{text}
		}
		return translatetest.Path(value)
	}
	argument := func(args []any, i int) any {
		if i < len(args) {
			return args[i]
		}
		return jsonx.Undefined
	}
	apply := func(method string, args []any) (any, error) {
		switch method {
		case "choice":
			index := args[0].(jsonx.Number)
			if f := index.Float64(); f != math.Trunc(f) {
				// Indexes are ints in Go, so this call cannot be written.
				return nil, jsonx.RangeErrorf("output IR choice index is out of sequence: %s", index)
			}
			return register(builder.Choice(int(index.Float64())))
		case "item":
			return register(builder.Item(int(args[0].(jsonx.Number).Float64()), object(args[1])))
		case "initialize":
			return done(builder.Initialize(relative(args[0]), args[1]))
		case "assign":
			return done(builder.Assign(relative(args[0]), args[1]))
		case "append":
			return done(builder.Append(relative(args[0]), args[1], translatetest.FragmentIDs(argument(args, 2))))
		case "event":
			return done(builder.Event(translatetest.Record(args[0])))
		case "usage":
			return done(builder.Usage(object(args[0])))
		case "drain":
			return translatetest.RecordsValue(builder.Drain()), nil
		case "state":
			return builder.State(), nil
		case "h":
		default:
			return nil, errors.New("unknown method " + method)
		}
		h, method, args := handles[int(args[0].(jsonx.Number).Float64())], args[1].(string), args[2:]
		switch method {
		case "ensure":
			return done(h.Ensure(relative(args[0]), args[1]))
		case "initialize":
			return done(h.Initialize(relative(args[0]), args[1]))
		case "assign":
			return done(h.Assign(relative(args[0]), args[1]))
		case "append":
			return done(h.Append(relative(args[0]), args[1], translatetest.FragmentIDs(argument(args, 2))))
		case "current":
			return h.Current(relative(args[0])...), nil
		case "absolutePath":
			return translatetest.PathValue(h.AbsolutePath(relative(args[0])...)), nil
		case "isOpen":
			return h.IsOpen(), nil
		case "part":
			return register(h.(*ir.ItemHandle).Part(object(args[0])))
		case "end":
			reason, _ := argument(args, 0).(string)
			switch h := h.(type) {
			case *ir.ChoiceHandle:
				return done(h.End(ir.FinishReason(reason)))
			case *ir.ItemHandle:
				return done(h.End(ir.Status(reason)))
			case *ir.PartHandle:
				return done(h.End())
			}
		}
		return nil, errors.New("unknown handle method " + method)
	}
	protocoltest.RunOps(c, func(method string, args []any) (any, error) {
		return apply(method, args)
	})
}

type handleValue struct {
	number int
	handle handle
}

func (v handleValue) VectorValue() any {
	return jsonx.NewObject(
		jsonx.M("$handle", jsonx.Int(int64(v.number))),
		jsonx.M("path", translatetest.PathValue(v.handle.Path())),
		jsonx.M("index", jsonx.Int(int64(v.handle.Index()))),
	)
}
