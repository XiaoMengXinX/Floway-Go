package openaichatcompletions

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
)

func writeEntries(records ...ir.Record) (*jsonx.Array, error) {
	input := func(yield func(ir.Record, error) bool) {
		for _, record := range records {
			if !yield(record, nil) {
				return
			}
		}
	}
	entries := jsonx.NewArray()
	for frame, err := range WriteEvents(input, newTrace(), vectorOptions()) {
		if err != nil {
			return entries, err
		}
		if !frame.Done {
			choices, _ := frame.Event.Array("choices")
			entries.Append(choices.Items()...)
		}
	}
	return entries, nil
}

func modelRecord() ir.Write {
	return ir.Write{Kind: ir.Assign, Path: ir.Path{"model"}, Value: "m"}
}

func choiceRecord() ir.Write {
	return ir.Write{Kind: ir.Initialize, Path: ir.ChoicePath(0), Value: jsonx.NewObject(jsonx.M("items", jsonx.NewArray()))}
}

func TestItemBeforeStart(t *testing.T) {
	t.Parallel()
	path := ir.ItemPath(0, 0)
	entries, err := writeEntries(
		modelRecord(), choiceRecord(),
		ir.Write{Kind: ir.Initialize, Path: path, Value: parseValue(t, `{"type":"reasoning","summary":[""]}`)},
		ir.Write{Kind: ir.Append, Path: path.Join("summary", 0), Value: "early"},
		ir.Start{},
		ir.Write{Kind: ir.Append, Path: path.Join("summary", 0), Value: "hi"},
		ir.ItemEnd{Status: ir.Completed}, ir.ChoiceEnd{FinishReason: ir.FinishStop}, ir.Finish{Status: ir.Completed},
	)
	if err != nil {
		t.Fatal(err)
	}
	checkValue(t, ir.ValueAt(entries, ir.Path{1, "delta"}), `{"reasoning_text":"hi"}`)
	checkValue(t, ir.ValueAt(entries, ir.Path{2, "delta"}), `{"reasoning_details":[{"type":"reasoning.summary","summary":"hi","format":"unknown","index":0}]}`)

	_, err = writeEntries(
		modelRecord(), choiceRecord(),
		ir.Write{Kind: ir.Initialize, Path: path, Value: parseValue(t, `{"type":"function_call","name":"f","arguments":""}`)},
		ir.Start{},
		ir.Write{Kind: ir.Append, Path: path.Join("arguments"), Value: "hi"},
	)
	checkError(t, err, "TypeError", "ChatCompletions tool delta requires a tool item")
}

func TestCitationTextPrefix(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, first string
		outOfRange  bool
	}{
		{"past current part", "x", true},
		{"after astral character", "😀", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			first, second := ir.PartPath(0, 0, 0), ir.PartPath(0, 0, 1)
			entries, err := writeEntries(
				modelRecord(), choiceRecord(), ir.Start{},
				ir.Write{Kind: ir.Initialize, Path: ir.ItemPath(0, 0), Value: parseValue(t, `{"type":"message","content":[]}`)},
				ir.Write{Kind: ir.Initialize, Path: first, Value: typed("text", "")},
				ir.Write{Kind: ir.Append, Path: first.Join("text"), Value: tc.first},
				ir.Write{Kind: ir.Assign, Path: first.Join("annotations"), Value: parseValue(t, `[{"source_kind":"url","source":"a","output_text_range":{"start":0,"end_exclusive":2}}]`)},
				ir.PartEnd{},
				ir.Write{Kind: ir.Initialize, Path: second, Value: typed("text", "")},
				ir.Write{Kind: ir.Append, Path: second.Join("text"), Value: "y"},
				ir.Write{Kind: ir.Assign, Path: second.Join("annotations"), Value: parseValue(t, `[{"source_kind":"url","source":"b","output_text_range":{"start":0,"end_exclusive":1}}]`)},
				ir.PartEnd{Part: 1}, ir.ItemEnd{Status: ir.Completed},
				ir.ChoiceEnd{FinishReason: ir.FinishStop}, ir.Finish{Status: ir.Completed},
			)
			if tc.outOfRange {
				checkError(t, err, "RangeError", "output IR range is outside text or splits a surrogate pair")
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			checkValue(t, ir.ValueAt(entries, ir.Path{3, "delta", "annotations"}), `[
				{"type":"url_citation","url_citation":{"start_index":0,"end_index":1,"title":"a","url":"a"}},
				{"type":"url_citation","url_citation":{"start_index":1,"end_index":2,"title":"b","url":"b"}}
			]`)
		})
	}
}

func TestLogprobFields(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, input, want, message string }{
		{"null top", `{"token":"a","logprob":0,"top_logprobs":null}`, "", "Cannot read properties of null (reading 'map')"},
		{"number bytes", `{"token":"a","logprob":0,"bytes":3}`, "", "record.value.bytes is not iterable"},
		{"object top", `{"token":"x","logprob":-1,"top_logprobs":{}}`, "", "record.value.top_logprobs.map is not a function"},
		{"string bytes and alternatives", `{"token":"a","logprob":0,"bytes":"12","top_logprobs":[{},{"bytes":"😀a"}]}`,
			`{"token":"a","logprob":0,"bytes":["1","2"],"top_logprobs":[{},{"bytes":["😀","a"]}]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			group := ir.Path{"choices", 0, "logprobs", 0}
			entries, err := writeEntries(
				modelRecord(), choiceRecord(), ir.Start{},
				ir.Write{Kind: ir.Initialize, Path: group[:3], Value: jsonx.NewArray()},
				ir.Write{Kind: ir.Initialize, Path: group, Value: parseValue(t, `{"scope":"choice","tokens":[]}`)},
				ir.Write{Kind: ir.Assign, Path: group.Join("tokens", 0), Value: parseValue(t, tc.input)},
				ir.ChoiceEnd{FinishReason: ir.FinishStop}, ir.Finish{Status: ir.Completed},
			)
			if tc.message != "" {
				checkError(t, err, "TypeError", tc.message)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			checkValue(t, ir.ValueAt(entries, ir.Path{1, "logprobs", "content", 0}), tc.want)
		})
	}
}

func TestAudioMetadataPerDataDelta(t *testing.T) {
	calls := 0
	options := vectorOptions()
	options.AudioMetadata = func(int) *jsonx.Object {
		calls++
		return jsonx.NewObject(jsonx.M("id", "audio"), jsonx.M("expires_at", jsonx.Int(1)))
	}
	path := ir.PartPath(0, 0, 0)
	records := []ir.Record{modelRecord(), choiceRecord(), ir.Start{}, ir.Write{Kind: ir.Initialize, Path: ir.ItemPath(0, 0), Value: parseValue(t, `{"type":"message","content":[]}`)}, ir.Write{Kind: ir.Initialize, Path: path, Value: parseValue(t, `{"type":"audio","audio":{"data":"","transcript":""}}`)}}
	for _, v := range []string{"YWJj", "ZA=="} {
		records = append(records, ir.Write{Kind: ir.Append, Path: path.Join("audio", "data"), Value: v})
	}
	input := func(yield func(ir.Record, error) bool) {
		for _, r := range records {
			if !yield(r, nil) {
				return
			}
		}
	}
	var deltas int
	for frame, err := range WriteEvents(input, newTrace(), options) {
		if err != nil {
			t.Fatal(err)
		}
		if audio, ok := ir.ValueAt(frame.Event, ir.Path{"choices", 0, "delta", "audio"}).(*jsonx.Object); ok {
			if audio.Has("id") != (deltas == 0) {
				t.Fatal(audio)
			}
			deltas++
			if deltas == 2 {
				break
			}
		}
	}
	if calls != 2 || deltas != 2 {
		t.Fatal(calls, deltas)
	}
}

func TestInvalidSettingsAndLogprobOwner(t *testing.T) {
	_, err := SettingsFromIR(object(parseValue(t, `{"stop":null,"parallel_tool_calls":null}`)))
	checkError(t, err, "TypeError", "settings.stop is not iterable")
	_, err = SettingsFromIR(object(parseValue(t, `{"output_format":null,"verbosity":"high"}`)))
	checkError(t, err, "TypeError", "Cannot read properties of null (reading 'type')")
	choice := choiceRecord()
	choice.Value.(*jsonx.Object).Set("logprobs", jsonx.NewArray())
	_, err = writeEntries(modelRecord(), ir.Start{}, choice, ir.Write{Kind: ir.Initialize, Path: ir.ChoicePath(0).Join("logprobs", 0), Value: parseValue(t, `{"scope":"text_part","item_index":0.5,"content_index":0,"tokens":[]}`)})
	checkError(t, err, "TypeError", "Text-part logprobs require a text or refusal owner")
}
