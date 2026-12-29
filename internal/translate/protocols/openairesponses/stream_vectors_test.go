package openairesponses

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	tt "github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func fixedOptions() WriteOptions {
	prefixes := map[wire.GeneratedItemType]string{wire.FunctionCallItem: "fc", wire.CustomToolCallItem: "ctc", wire.MessageItem: "msg", wire.ReasoningItem: "rs", wire.ImageGenerationCallItem: "ig"}
	count := 0
	return WriteOptions{
		Now:        func() time.Time { return time.UnixMilli(1700000000123) },
		ResponseID: func() string { return responseID([12]byte{}) },
		ItemID: func(t wire.GeneratedItemType) string {
			id := fmt.Sprintf("%s_%032x", prefixes[t], count)
			count++
			return id
		},
	}
}

type trace struct {
	pulled int
	at     []int
	result testvec.Stream
}

func (t *trace) frames(input *testvec.Stream) composition.Frames {
	return func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		for _, v := range input.Items {
			frame := v.(*jsonx.Object)
			event, _ := frame.Object("event")
			t.pulled++
			if !yield(common.ProtocolFrame[*jsonx.Object]{Event: event, Done: kind(frame) == "done"}, nil) {
				return
			}
		}
	}
}

func (t *trace) records(input *testvec.Stream) composition.Records {
	return func(yield func(ir.Record, error) bool) {
		for _, v := range input.Items {
			t.pulled++
			if !yield(tt.Record(v), nil) {
				return
			}
		}
	}
}

func (t *trace) add(v any) {
	t.at = append(t.at, t.pulled)
	t.result.Items = append(t.result.Items, v)
}

func (t *trace) collect(frames composition.Frames) {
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

func (t *trace) check(c *testvec.Case, scenario *jsonx.Object) {
	c.Diff("result", scenario.Field("result"), &t.result)
	c.Diff("pulled", scenario.Field("pulled"), t.pulled)
	c.Diff("pulledAt", scenario.Field("pulledAt"), t.at)
}

type turnLog struct {
	refs  *roundtrip.ReferenceBuilder
	calls *jsonx.Array
}

func (t *turnLog) Builder() *roundtrip.ReferenceBuilder { return t.refs }
func (t *turnLog) OnAssistantTurn(choice int, turn, state any) {
	t.calls.Append(jsonx.NewObject(jsonx.M("choice", num(choice)), jsonx.M("turn", jsonx.Clone(turn)), jsonx.M("fieldState", tt.StateValue(state))))
}
func (t *turnLog) EncodeSidecar(choice int, digest []byte, turn, state any, text roundtrip.TextPlacements) (string, error) {
	byID, err := roundtrip.EmittedFieldPlacements(turn, state, text)
	if err != nil {
		return "", err
	}
	placements, fragments := jsonx.NewArray(), jsonx.NewArray()
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		placements.Append(jsonx.NewArray(num(id), placement(byID[id])))
	}
	for id := range t.refs.Fragments() {
		if p, ok := t.refs.Placement(id); ok {
			fragments.Append(jsonx.NewArray(num(id), jsonx.NewObject(jsonx.M("emittedFieldId", num(p.FieldID)), jsonx.M("start", num(p.Start)), jsonx.M("endExclusive", num(p.EndExclusive)))))
		}
	}
	handle := fmt.Sprintf("sidecar-%d", t.calls.Len())
	t.calls.Append(jsonx.NewObject(jsonx.M("choice", num(choice)), jsonx.M("sourceTurnDigest", digest), jsonx.M("turn", jsonx.Clone(turn)), jsonx.M("contentState", tt.StateValue(state)), jsonx.M("placements", placements), jsonx.M("fragmentPlacements", fragments)))
	return handle, nil
}

func checkReader(c *testvec.Case) {
	var stream trace
	turns := &turnLog{roundtrip.NewReferenceBuilder(), jsonx.NewArray()}
	reader := NewEventReader(turns)
	frames := stream.frames(testvec.Arg[*testvec.Stream](c, 0))
	for record, err := range reader.Records(frames) {
		if err != nil {
			stream.result.Err = testvec.ErrorOf(err)
			break
		}
		stream.add(tt.RecordValue(record))
	}
	stream.check(c, c.Raw)
	c.Diff("assistantTurns", c.Raw.Field("assistantTurns"), turns.calls)
	c.Diff("fragments", c.Raw.Field("fragments"), reader.Fragments())
}

func checkWriter(c *testvec.Case) {
	var stream trace
	turns := &turnLog{roundtrip.NewReferenceBuilder(), jsonx.NewArray()}
	options := testvec.Arg[*jsonx.Object](c, 1)
	fragments, _ := options.Array("fragments")
	f := roundtrip.NewReadField(roundtrip.TextField)
	for _, v := range fragments.All() {
		if _, err := turns.refs.AppendRead(f, v.(string)); err != nil {
			c.Fatal(err)
		}
	}
	opts := fixedOptions()
	if id, ok := options.String("id"); ok {
		opts.ID = &id
	}
	if created, ok := jsonx.ReadSafeInteger(options.Field("created")); ok {
		opts.Created = &created
	}
	opts.EchoedTools, _ = options.Array("echoedTools")
	opts.EchoedToolChoice = options.Field("echoedToolChoice")
	records := stream.records(testvec.Arg[*testvec.Stream](c, 0))
	stream.collect(WriteEvents(records, turns, opts))
	stream.check(c, c.Raw)
	c.Diff("encodeSidecar", c.Raw.Field("encodeSidecar"), turns.calls)
}
