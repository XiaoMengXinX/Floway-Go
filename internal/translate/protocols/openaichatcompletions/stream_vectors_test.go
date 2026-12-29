package openaichatcompletions

import (
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	tt "github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func vectorOptions() WriteOptions {
	return WriteOptions{RandomUUID: func() string { return "00000000-0000-4000-8000-000000000000" }, Now: func() time.Time { return time.UnixMilli(1700000000123) }}
}

type streamTrace struct {
	pulled int
	at     []int
	result testvec.Stream
}

func (t *streamTrace) frames(input *testvec.Stream) composition.Frames {
	return func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		for _, v := range input.Items {
			t.pulled++
			frame := object(v)
			if !yield(common.ProtocolFrame[*jsonx.Object]{Event: object(frame.Field("event")), Done: frame.Field("type") == "done"}, nil) {
				return
			}
		}
	}
}

func (t *streamTrace) records(input *testvec.Stream) composition.Records {
	return func(yield func(ir.Record, error) bool) {
		for _, v := range input.Items {
			t.pulled++
			if !yield(tt.Record(v), nil) {
				return
			}
		}
	}
}

func (t *streamTrace) add(v any) {
	t.at = append(t.at, t.pulled)
	t.result.Items = append(t.result.Items, v)
}

func (t *streamTrace) consume(frames composition.Frames) {
	for frame, err := range frames {
		if err != nil {
			t.result.Err = testvec.ErrorOf(err)
			return
		}
		if frame.Done {
			t.add(jsonx.NewObject(jsonx.M("type", "done")))
		} else {
			t.add(jsonx.NewObject(jsonx.M("type", "event"), jsonx.M("event", frame.Event)))
		}
	}
}

func (t *streamTrace) check(c *testvec.Case, scenario *jsonx.Object) {
	c.Diff("result", scenario.Field("result"), &t.result)
	c.Diff("pulledAt", scenario.Field("pulledAt"), t.at)
	c.Diff("pulled", scenario.Field("pulled"), t.pulled)
}

type turnTrace struct {
	builder *roundtrip.ReferenceBuilder
	calls   *jsonx.Array
}

func newTrace() *turnTrace                                { return &turnTrace{roundtrip.NewReferenceBuilder(), jsonx.NewArray()} }
func (t *turnTrace) Builder() *roundtrip.ReferenceBuilder { return t.builder }
func (t *turnTrace) OnAssistantTurn(choice int, turn, state any) {
	converted := object(tt.StateValue(state))
	// Compressed tool state contains explicit undefined entries, not holes.
	for i, v := range array(converted.Field("tool_calls")).All() {
		if _, ok := v.(tt.Hole); ok {
			array(converted.Field("tool_calls")).Set(i, jsonx.Undefined)
		}
	}
	t.calls.Append(jsonx.NewObject(jsonx.M("choice", choice), jsonx.M("turn", jsonx.Clone(turn)), jsonx.M("fieldState", converted)))
}

func (t *turnTrace) EncodeSidecar(choice int, digest []byte, turn, state any, text roundtrip.TextPlacements) (string, error) {
	placements, err := roundtrip.EmittedFieldPlacements(turn, state, text)
	if err != nil {
		return "", err
	}
	fields, fragments := jsonx.NewArray(), jsonx.NewArray()
	for _, id := range slices.Sorted(maps.Keys(placements)) {
		fields.Append(jsonx.NewArray(id, placementValue(placements[id])))
	}
	for i := range t.builder.Fragments() {
		if p, ok := t.builder.Placement(i); ok {
			fragments.Append(jsonx.NewArray(i, jsonx.NewObject(
				jsonx.M("emittedFieldId", p.FieldID),
				jsonx.M("start", p.Start),
				jsonx.M("endExclusive", p.EndExclusive),
			)))
		}
	}
	handle := fmt.Sprintf("sidecar-%d", t.calls.Len())
	t.calls.Append(jsonx.NewObject(
		jsonx.M("choice", choice),
		jsonx.M("sourceTurnDigest", digest),
		jsonx.M("turn", jsonx.Clone(turn)),
		jsonx.M("contentState", tt.StateValue(state)),
		jsonx.M("placements", fields),
		jsonx.M("fragmentPlacements", fragments),
	))
	return handle, nil
}

func readVector(c *testvec.Case) {
	var trace streamTrace
	turns := newTrace()
	raw := object(c.Arg(1))
	enveloped := composition.NameSet{}
	for name := range tt.StringSet(raw.Field("envelopedFunctionToolNames")) {
		enveloped.Add(name)
	}
	opts := ReadOptions{Logger: slog.New(slog.DiscardHandler), OriginalToolNames: map[string]composition.ToolIdentity{}, EnvelopedFunctionToolNames: enveloped}
	if names, ok := raw.Field("originalToolNames").(*testvec.Map); ok {
		for _, entry := range names.Entries {
			value := object(entry[1])
			id := composition.ToolIdentity{}
			id.Name, _ = value.String("name")
			id.Namespace, _ = value.Get("namespace")
			opts.OriginalToolNames[entry[0].(string)] = id
		}
	}
	for record, err := range ReadEvents(trace.frames(testvec.Arg[*testvec.Stream](c, 0)), turns, opts) {
		if err != nil {
			trace.result.Err = testvec.ErrorOf(err)
			break
		}
		trace.add(tt.RecordValue(record))
	}
	trace.check(c, c.Raw)
	c.Diff("assistantTurns", c.Raw.Field("assistantTurns"), turns.calls)
	c.Diff("fragments", c.Raw.Field("fragments"), turns.builder.Fragments())
}

func writeVector(c *testvec.Case) {
	var trace streamTrace
	turns := newTrace()
	raw := object(c.Arg(1))
	opts := vectorOptions()
	if id, ok := raw.String("id"); ok {
		opts.ID = &id
	}
	if created, ok := jsonx.ReadSafeInteger(raw.Field("created")); ok {
		opts.Created = &created
	}
	opts.ContinuousUsageStats = raw.Field("continuousUsageStats") == true
	if audio, ok := raw.Object("audioMetadata"); ok {
		opts.AudioMetadata = func(choice int) *jsonx.Object {
			meta := audio.ShallowCopy()
			id, _ := meta.String("id")
			meta.Set("id", strings.ReplaceAll(id, "<choice>", strconv.Itoa(choice)))
			return meta
		}
	}
	for _, fragment := range array(raw.Field("fragments")).All() {
		if _, err := turns.builder.AppendRead(roundtrip.NewReadField(roundtrip.TextField), fragment.(string)); err != nil {
			c.Fatal(err)
		}
	}
	trace.consume(WriteEvents(trace.records(testvec.Arg[*testvec.Stream](c, 0)), turns, opts))
	trace.check(c, c.Raw)
	c.Diff("encodeSidecar", c.Raw.Field("encodeSidecar"), turns.calls)
}
