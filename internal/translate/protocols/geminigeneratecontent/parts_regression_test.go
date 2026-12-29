package geminigeneratecontent

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

func TestPartErrors(t *testing.T) {
	parse := func(text string) any {
		v, err := jsonx.Parse(text)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	check := func(err error, want string) {
		t.Helper()
		if err == nil || err.Error() != want {
			t.Errorf("got %v, want %s", err, want)
		}
	}
	_, err := new(writeChoice).grounding(parse(`{"items":[{"type":"message","content":[{"type":"text","text":"","annotations":[null]}]}]}`).(*jsonx.Object), jsonx.NewArray())
	check(err, "Cannot read properties of null (reading 'output_text_range')")
	_, err = restoredCalls(&ir.Restored{Turn: parse(`[{"role":"model","parts":[null]}]`)})
	check(err, "Cannot read properties of null (reading 'functionCall')")
	_, err = logprobsResult(parse(`[{"scope":"choice","tokens":[{"top_logprobs":{}},null]}]`).(*jsonx.Array))
	check(err, "Cannot read properties of null (reading 'token')")
	_, err = userParts(parse(`{"role":"user","parts":{"length":-1}}`).(*jsonx.Object))
	check(err, "(content.parts ?? []).forEach is not a function")
	event := parse(`{"modelVersion":"m","candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"audio/wav","data":"YQ=="},"audioTranscription":{"text":5}}]},"finishReason":"STOP"}]}`).(*jsonx.Object)
	frames := func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		yield(common.EventFrame(event), nil)
	}
	probe := &streamProbe{refs: roundtrip.NewReferenceBuilder(), turns: jsonx.NewArray()}
	for record, err := range (ReadContext{}).ReadEvents(frames, probe) {
		if record != nil {
			t.Fatal(record)
		}
		check(err, "output IR append requires a string value")
		return
	}
	t.Fatal("expected transcript error")
}

func TestArrayPropertyOrderingAndNullStop(t *testing.T) {
	schema, err := SchemaToJSONSchema(jsonx.NewObject(jsonx.M("properties", jsonx.NewArray()), jsonx.M("propertyOrdering", jsonx.NewArray("length"))))
	if err != nil || common.JSONText(schema) != `{"properties":{"length":{}}}` {
		t.Fatal(schema, err)
	}
	_, err = generationConfig(jsonx.NewObject(jsonx.M("stop", nil)))
	if err == nil || err.Error() != "settings.stop is not iterable" {
		t.Fatal(err)
	}
}
