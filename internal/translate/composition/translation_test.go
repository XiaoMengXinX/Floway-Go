package composition_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

// A small protocol on both sides. The client sends {"turns": [turn]}, where a
// turn is {"role", "text", "sidecar"?}, and receives {"text"} events followed by
// {"sidecar"}. The upstream takes {"messages": [message]} and answers with
// {"delta"} events, whose texts make up the message {"role", "content"}.

func parse(text string) *jsonx.Object {
	value, err := jsonx.Parse(text)
	if err != nil {
		panic(err)
	}
	return value.(*jsonx.Object)
}

func encode(value any) string {
	text, _ := jsonx.Encode(value)
	return string(text)
}

type source struct{}

func (source) Name() roundtrip.Protocol           { return roundtrip.GeminiGenerateContent }
func (source) Recognition() roundtrip.Recognition { return recognition{turnMaterial} }

var turnMaterial = roundtrip.MaterialFunc(func(turn jsonx.Value, _ int) (jsonx.Value, error) {
	return turn.(*jsonx.Object).Field("text"), nil
})

type recognition struct{ roundtrip.MaterialFunc }

func (recognition) Inspect(turn jsonx.Value) ([]roundtrip.Carrier, error) {
	data, ok := turn.(*jsonx.Object).String("sidecar")
	if !ok {
		return nil, nil
	}
	return []roundtrip.Carrier{{Data: data, WithoutSidecar: func() (jsonx.Value, error) {
		rest := turn.(*jsonx.Object).ShallowCopy()
		rest.Delete("sidecar")
		return rest, nil
	}}}, nil
}

func (recognition) CollectCandidates(turn jsonx.Value) ([]jsonx.Value, error) {
	return []jsonx.Value{turn.(*jsonx.Object).Field("text")}, nil
}

func (source) Read(payload *jsonx.Object) (*composition.SourceReading, error) {
	reading := &composition.SourceReading{Request: ir.Header{Settings: parse(`{"stream":true}`)}}
	for _, turn := range translatetest.Objects(payload.Field("turns")) {
		role, _ := turn.String("role")
		kind := ir.ClientTurn
		if role == "assistant" {
			kind = ir.AssistantTurn
		}
		step := composition.SourceTurn{ToIR: func() ([]ir.Turn, error) {
			text, ok := turn.Text("text")
			if !ok {
				return nil, shared.NewInputError("text is required")
			}
			part := jsonx.NewObject(jsonx.M("type", "text"), jsonx.M("text", text))
			item := jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("content", jsonx.NewArray(part)))
			return []ir.Turn{{Kind: kind, Items: []*jsonx.Object{item}}}, nil
		}}
		if kind == ir.AssistantTurn {
			step.Assistant = &composition.SourceAssistantTurn{Turn: turn, CallIDs: func() ([]jsonx.Value, error) { return nil, nil }}
		}
		reading.Turns = append(reading.Turns, step)
	}
	return reading, nil
}

func (source) WriteError(payload *jsonx.Object, status int) composition.SourceError {
	if status == 529 {
		status = 503
	} else {
		status = 0
	}
	return composition.SourceError{Body: jsonx.NewObject(jsonx.M("error", payload)), Status: status}
}

func (source) WriteEvents(_ *jsonx.Object, records composition.Records, turns roundtrip.TurnWriter, _ composition.Options) composition.Frames {
	return func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		emitted := turns.Builder().NewEmittedField(roundtrip.TextField)
		collector, records := ir.Consume(records)
		for record, err := range records {
			if err != nil {
				yield(common.ProtocolFrame[*jsonx.Object]{}, err)
				return
			}
			event := jsonx.NewObject()
			switch record := record.(type) {
			case ir.Write:
				if record.Kind != ir.Append {
					continue
				}
				err = turns.Builder().AppendEmitted(emitted, record.Value.(string), record.FragmentIDs)
				event.Set("text", record.Value)
			case ir.ChoiceEnd:
				turn := jsonx.NewObject(jsonx.M("text", collector.Value(append(ir.PartPath(0, 0, 0), "text"))))
				state := jsonx.NewObject(jsonx.M("text", emitted))
				var digest []byte
				var sidecar string
				if digest, err = turnMaterial.ComputeTurnDigest(turn); err == nil {
					sidecar, err = turns.EncodeSidecar(record.Choice, digest, turn, state, nil)
				}
				event.Set("sidecar", sidecar)
			default:
				continue
			}
			if !yield(common.EventFrame(event), err) || err != nil {
				return
			}
		}
	}
}

type target struct{}

func (target) Name() roundtrip.Protocol            { return roundtrip.OpenAIChatCompletions }
func (target) Unspill() composition.UnspillOptions { return composition.UnspillOptions{} }

func (target) ReadError(body jsonx.Value) (*jsonx.Object, bool) {
	object, ok := body.(*jsonx.Object)
	if !ok {
		return nil, false
	}
	return shared.ExtractStandardError(shared.UnwrapErrorEnvelope(object), true)
}

func (target) Write(_ ir.Header, turns []ir.Turn, _ composition.Options) (composition.TargetRequest, error) {
	messages := jsonx.NewArray()
	for _, turn := range turns {
		if turn.Kind == ir.RestoredTurn {
			messages.Append(turn.Restored.Turn)
			continue
		}
		for _, item := range turn.Items {
			messages.Append(jsonx.NewObject(jsonx.M("kind", string(turn.Kind)), jsonx.M("content", item.Field("content"))))
		}
	}
	return composition.TargetRequest{Payload: jsonx.NewObject(jsonx.M("messages", messages)), ReadEvents: readEvents}, nil
}

func readEvents(frames composition.Frames, turns roundtrip.TurnReader) composition.Records {
	return func(yield func(ir.Record, error) bool) {
		builder := ir.NewBuilder()
		field := roundtrip.NewReadField(roundtrip.TextField)
		send := func(err error) bool {
			for _, record := range builder.Drain() {
				if !yield(record, nil) {
					return false
				}
			}
			if err != nil {
				yield(nil, err)
			}
			return err == nil
		}
		choice, err := builder.Choice(0)
		if err != nil || builder.Event(ir.Start{}) != nil {
			return
		}
		item, _ := builder.Item(0, parse(`{"type":"message","content":[]}`))
		part, err := item.Part(parse(`{"type":"text","text":""}`))
		if !send(err) {
			return
		}
		for frame, err := range frames {
			if err == nil {
				text, _ := frame.Event.String("delta")
				var id int
				if id, err = turns.Builder().AppendRead(field, text); err == nil {
					err = part.Append(ir.Path{"text"}, text, []int{id})
				}
			}
			if !send(err) {
				return
			}
		}
		turns.OnAssistantTurn(0,
			jsonx.NewObject(jsonx.M("role", "assistant"), jsonx.M("content", field.Text()), jsonx.M("signature", "opaque")),
			jsonx.NewObject(jsonx.M("content", field)))
		send(errors.Join(item.End(""), choice.End(ir.FinishStop), builder.Event(ir.Finish{Status: ir.Completed})))
	}
}

func newOptions() (composition.Options, *translatetest.HandleCodec) {
	codec := &translatetest.HandleCodec{Handle: func(n int) string { return fmt.Sprintf("sidecar-%d", n) }}
	return composition.Options{SidecarCodec: codec}, codec
}

func upstream(texts ...string) composition.Frames {
	return func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		for _, text := range texts {
			if !yield(common.EventFrame(jsonx.NewObject(jsonx.M("delta", text))), nil) {
				return
			}
		}
	}
}

func collect(t *testing.T, frames composition.Frames) []string {
	t.Helper()
	var events []string
	for frame, err := range frames {
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, encode(frame.Event))
	}
	return events
}

var translate = composition.Compose(source{}, target{})

func TestTranslationRestoresNativeTurn(t *testing.T) {
	t.Parallel()
	const first, second = "This is a long answer that is worth", " being replaced by a reference to its hash."
	options, codec := newOptions()
	trip, err := translate(t.Context(), parse(`{"turns":[{"role":"user","text":"hi"}]}`), options)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := encode(trip.Target), `{"messages":[{"kind":"client","content":[{"type":"text","text":"hi"}]}]}`; got != want {
		t.Errorf("target = %s, want %s", got, want)
	}
	events := collect(t, trip.Events(upstream(first, second)))
	if want := []string{`{"text":"` + first + `"}`, `{"text":"` + second + `"}`, `{"sidecar":"sidecar-0"}`}; !slices.Equal(events, want) {
		t.Fatalf("events = %q, want %q", events, want)
	}
	payload := codec.Payloads["sidecar-0"].(*jsonx.Object)
	if want := []string{"v", "source", "target", "targetTurn", "referencedContentHashes", "sourceTurnDigest"}; !slices.Equal(payload.Keys(), want) {
		t.Errorf("sidecar has %v, want %v", payload.Keys(), want)
	}

	replay := func(text string) string {
		assistant := jsonx.NewObject(jsonx.M("role", "assistant"), jsonx.M("text", text), jsonx.M("sidecar", "sidecar-0"))
		trip, err := translate(t.Context(), jsonx.NewObject(jsonx.M("turns", jsonx.NewArray(assistant))), options)
		if err != nil {
			t.Fatal(err)
		}
		return encode(trip.Target)
	}
	// An edited turn is translated by way of the IR. This comes first because
	// restoring a turn uses up the payload of the codec.
	if got, want := replay("edited"), `{"messages":[{"kind":"assistant","content":[{"type":"text","text":"edited"}]}]}`; got != want {
		t.Errorf("edited turn: %s, want %s", got, want)
	}
	if got, want := replay(first+second), `{"messages":[{"role":"assistant","content":"`+first+second+`","signature":"opaque"}]}`; got != want {
		t.Errorf("replayed turn: %s, want %s", got, want)
	}
}

func TestTripStreamsAreLazyAndIndependent(t *testing.T) {
	t.Parallel()
	options, _ := newOptions()
	trip, err := translate(t.Context(), parse(`{"turns":[]}`), options)
	if err != nil {
		t.Fatal(err)
	}
	pulled, closed := 0, false
	frames := trip.Events(func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		defer func() { closed = true }()
		for {
			pulled++
			if !yield(common.EventFrame(parse(`{"delta":"x"}`)), nil) {
				return
			}
		}
	})
	if pulled != 0 {
		t.Fatal("the upstream was read before the client asked for events")
	}
	for range frames {
		break
	}
	if pulled != 1 || !closed {
		t.Errorf("pulled %d frames, closed = %v; want 1, true", pulled, closed)
	}
	// A second stream starts over with its own fragments and turns.
	if events := collect(t, trip.Events(upstream("y"))); len(events) != 2 || events[0] != `{"text":"y"}` {
		t.Errorf("events = %q", events)
	}
}

func TestTranslationErrors(t *testing.T) {
	t.Parallel()
	options, _ := newOptions()
	_, err := translate(t.Context(), parse(`{"turns":[{"role":"user"}]}`), options)
	var inputError *shared.InputError
	if !errors.As(err, &inputError) || inputError.Message != "text is required" {
		t.Errorf("got error %v", err)
	}

	trip, err := translate(t.Context(), parse(`{"turns":[]}`), options)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		status, wantStatus int
	}{{400, 400}, {529, 503}} {
		response, ok := trip.Error(test.status, parse(`{"error":{"message":"m"}}`))
		if !ok || response.Status != test.wantStatus || encode(response.Body) != `{"error":{"message":"m"}}` {
			t.Errorf("status %d: got %d %s", test.status, response.Status, encode(response.Body))
		}
	}
	if _, ok := trip.Error(400, "not JSON"); ok {
		t.Error("a foreign error body was translated")
	}

	failure := errors.New("connection lost")
	var got error
	for _, err := range trip.Events(func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		yield(common.ProtocolFrame[*jsonx.Object]{}, failure)
	}) {
		got = err
	}
	if got != failure {
		t.Errorf("got stream error %v", got)
	}
}
