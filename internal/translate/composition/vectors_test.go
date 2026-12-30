package composition_test

import (
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func object(c *testvec.Case, i int) *jsonx.Object {
	object, _ := c.Arg(i).(*jsonx.Object)
	return object
}

func setValue(set map[string]bool) any {
	array := jsonx.NewArray()
	for name := range set {
		array.Append(name)
	}
	return array
}

func nameSetValue(set composition.NameSet) any {
	array := jsonx.NewArray()
	for name := range set {
		array.Append(name)
	}
	return array
}

// expectedObject returns the members of a result that is written as $json, to
// be compared one by one.
func expectedObject(c *testvec.Case) *jsonx.Object {
	result, _ := c.Raw.Object("result")
	text, _ := result.String("$json")
	value, err := jsonx.Parse(text)
	if err != nil {
		c.Fatal(err)
	}
	return value.(*jsonx.Object)
}

func diffNames(c *testvec.Case, label string, want any, got map[string]bool) {
	names := translatetest.StringSet(c.Decode(want))
	if len(names) != len(got) {
		c.Errorf("%s: got %v, want %v", label, setValue(got), names)
	}
	for name := range names {
		if !got[name] {
			c.Errorf("%s: missing %q", label, name)
		}
	}
}

func diffNameSet(c *testvec.Case, label string, want any, got composition.NameSet) {
	names := translatetest.StringSet(c.Decode(want))
	if len(names) != len(got) {
		c.Errorf("%s: got %v, want %v", label, nameSetValue(got), names)
	}
	for name := range names {
		if !got.Has(name) {
			c.Errorf("%s: missing %q", label, name)
		}
	}
}

func TestVectors(t *testing.T) {
	t.Parallel()
	testvec.RunWith(t, testvec.Options{Markers: translatetest.Markers(nil), Parallel: true}, testvec.Handlers{
		"resolveReading": testResolveReading,
		"segmentTurns": func(c *testvec.Case) {
			segments := jsonx.NewArray()
			for _, segment := range composition.SegmentTurns(translatetest.Turns(c.Arg(0))) {
				if segment.Restored != nil {
					turns := []ir.Turn{{Kind: ir.RestoredTurn, Restored: segment.Restored}}
					segments.Append(translatetest.TurnsValue(turns).(*jsonx.Array).At(0))
					continue
				}
				segments.Append(jsonx.NewObject(
					jsonx.M("kind", "ir"), jsonx.M("turns", translatetest.TurnsValue(segment.Turns)), jsonx.M("leading", segment.Leading),
				))
			}
			c.Check(segments, nil)
		},
		"assignCallIds":     testAssignCallIDs,
		"allocateToolNames": testAllocateToolNames,
		"unspillIRLazyTurns": func(c *testvec.Case) {
			var options composition.UnspillOptions
			options.NonCanonicalDataURLs, _ = object(c, 1).String("nonCanonicalDataUrls")
			options.ToolResultText, _ = object(c, 1).Bool("toolResultText")
			turns, err := composition.UnspillTurns(t.Context(), translatetest.Turns(c.Arg(0)), translatetest.NewStore(c), options)
			c.Check(translatetest.TurnsValue(turns), err)
		},

		"hasRootToolSchemaCombinator": func(c *testvec.Case) { c.Check(composition.HasRootCombinator(object(c, 0)), nil) },
		"envelopeRootToolSchema":      func(c *testvec.Case) { c.Check(composition.EnvelopeSchema(object(c, 0))) },
		"envelopeRootToolSchemas": func(c *testvec.Case) {
			request, turns, names, err := composition.EnvelopeRootToolSchemas(translatetest.Header(c.Arg(0)), translatetest.Turns(c.Arg(1)))
			if err != nil {
				c.Fatal(err)
			}
			want := expectedObject(c)
			c.Diff("request", want.Field("request"), translatetest.HeaderValue(request))
			c.Diff("turns", want.Field("turns"), translatetest.TurnsValue(turns))
			diffNameSet(c, "names", want.Field("names"), names)
		},
		"unwrapToolArguments": func(c *testvec.Case) {
			arguments, isObject := composition.UnwrapToolArguments(testvec.Arg[string](c, 0))
			c.Check(jsonx.NewObject(jsonx.M("json", arguments), jsonx.M("objectArgument", isObject)), nil)
		},
	})
}

func testResolveReading(c *testvec.Case) {
	calls := jsonx.NewArray()
	record := func(name string, i int) { calls.Append(jsonx.NewArray(name, jsonx.Int(int64(i)))) }
	var turns []composition.SourceTurn
	for i, slot := range translatetest.Objects(c.Arg(0)) {
		turn := composition.SourceTurn{ToIR: func() ([]ir.Turn, error) {
			record("toIRInputTurns", i)
			return translatetest.Turns(slot.Field("turns")), nil
		}}
		if kind, _ := slot.String("kind"); kind == "assistant" {
			turn.Assistant = &composition.SourceAssistantTurn{Turn: jsonx.Int(int64(i)), CallIDs: func() ([]jsonx.Value, error) {
				record("callIds", i)
				ids, _ := slot.Array("callIds")
				return ids.Items(), nil
			}}
		}
		turns = append(turns, turn)
	}
	resolved, err := composition.ResolveReading(turns, func(turn jsonx.Value) (jsonx.Value, bool, error) {
		i, _ := jsonx.ReadSafeInteger(turn)
		record("resolve", int(i))
		restored, ok := translatetest.Objects(c.Arg(0))[i].Get("restored")
		return restored, ok, nil
	})
	c.Check(translatetest.TurnsValue(resolved), err)
	c.Diff("calls", c.Raw.Field("calls"), calls)
}

func testAssignCallIDs(c *testvec.Case) {
	type match struct {
		result *jsonx.Object
		call   composition.MatchedCall[*jsonx.Object]
	}
	var matched []match
	var limit *int
	if n, ok := jsonx.ReadSafeInteger(object(c, 1).Field("maxGeneratedCallIdLength")); ok {
		limit = new(int(n))
	}
	turns, err := composition.AssignCallIDs(translatetest.Turns(c.Arg(0)), composition.CallIDOptions[*jsonx.Object]{
		RestoredCalls: func(turn *ir.Restored) ([]composition.RestoredCall[*jsonx.Object], error) {
			var calls []composition.RestoredCall[*jsonx.Object]
			for _, call := range translatetest.Objects(turn.Turn) {
				restored := composition.RestoredCall[*jsonx.Object]{Data: call}
				restored.Name, _ = call.String("name")
				if id, ok := call.String("callId"); ok {
					restored.CallID = &id
				}
				calls = append(calls, restored)
			}
			return calls, nil
		},
		MaxGeneratedLength: limit,
		OnMatch: func(result *jsonx.Object, call composition.MatchedCall[*jsonx.Object]) {
			matched = append(matched, match{result, call})
		},
	})
	c.Check(translatetest.TurnsValue(turns), err)
	if !c.Raw.Has("matches") {
		return
	}
	matches := jsonx.NewArray()
	for _, m := range matched {
		value := jsonx.NewObject()
		for i, turn := range turns {
			// The callback must receive the very item that is returned.
			if j := slices.Index(turn.Items, m.result); j >= 0 {
				value.Set("item", jsonx.NewArray(jsonx.Int(int64(i)), jsonx.Int(int64(j))))
			}
		}
		value.Set("order", jsonx.Int(int64(m.call.Order)))
		value.Set("name", m.call.Name)
		value.Set("callId", m.call.CallID)
		if m.call.Restored != nil {
			value.Set("restored", m.call.Restored.Data)
		}
		matches.Append(value)
	}
	c.Diff("matches", c.Raw.Field("matches"), matches)
}

func testAllocateToolNames(c *testvec.Case) {
	request, turns, names, err := composition.AllocateToolNames(translatetest.Header(c.Arg(0)), translatetest.Turns(c.Arg(1)))
	if err != nil || c.WantError() != nil {
		c.CheckError(err)
		return
	}
	want := expectedObject(c)
	c.Diff("request", want.Field("request"), translatetest.HeaderValue(request))
	c.Diff("turns", want.Field("turns"), translatetest.TurnsValue(turns))
	context, _ := want.Object("context")
	diffNames(c, "customToolNames", context.Field("customToolNames"), names.Custom)

	original := c.Decode(context.Field("originalToolNames")).(*testvec.Map)
	if len(original.Entries) != len(names.Original) {
		c.Errorf("originalToolNames: got %v", names.Original)
	}
	for _, entry := range original.Entries {
		wireName := entry[0].(string)
		identity := names.Original[wireName]
		value := jsonx.NewObject(jsonx.M("name", identity.Name))
		if identity.Namespace != nil {
			value.Set("namespace", identity.Namespace)
		}
		if diff := testvec.Diff(entry[1], value); diff != "" {
			c.Errorf("original name of %q: %s", wireName, diff)
		}
	}
}
