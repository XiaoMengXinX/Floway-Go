package openairesponses

import (
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

func readFrames(t *testing.T, events ...string) (*ir.Collector, []ir.Record, error) {
	t.Helper()
	turns := &turnLog{roundtrip.NewReferenceBuilder(), jsonx.NewArray()}
	frames := func(yield func(frame, error) bool) {
		for _, raw := range events {
			if !yield(common.EventFrame(parseObject(t, raw)), nil) {
				return
			}
		}
	}
	c, stream := ir.Consume(ReadEvents(frames, turns))
	var records []ir.Record
	for record, err := range stream {
		if err != nil {
			return c, records, err
		}
		records = append(records, record)
	}
	return c, records, nil
}

func TestTerminalPolicy(t *testing.T) {
	t.Parallel()
	for _, status := range []ir.Status{ir.Completed, ir.Incomplete} {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			c, records, err := readFrames(t, `{"type":"response.`+string(status)+`","response":{"id":"resp","model":"m","output":[],"error":{"code":"bio_policy","message":"foo"}}}`)
			if err != nil {
				t.Fatal(err)
			}
			if got := common.JSONText(c.Value(ir.Path{"choices", 0, "refusal_details"})); got != `{"category":"bio","explanation":"foo"}` {
				t.Fatal(got)
			}
			if len(records) < 2 || records[len(records)-2] != (ir.ChoiceEnd{FinishReason: ir.FinishContentFilter}) || records[len(records)-1] != (ir.Finish{Status: status}) {
				t.Fatalf("unexpected terminal records %v", records)
			}
		})
	}
}

func TestReasoningContentSnapshot(t *testing.T) {
	t.Parallel()
	c, _, err := readFrames(t, `{"type":"response.completed","response":{"id":"resp","model":"m","output":[{"id":"r","type":"reasoning","summary":[],"content":[{"type":"foo","text":"hi"}]}]}}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Value(ir.Path{"choices", 0, "items", 0, "content", 0}); got != "hi" {
		t.Fatalf("reasoning content %v", got)
	}
}

func TestEventErrors(t *testing.T) {
	t.Parallel()
	const created = `{"type":"response.created","response":{"id":"resp","model":"m"}}`
	const message = `{"type":"response.output_item.added","output_index":0,"item":{"id":"msg","type":"message","content":[]}}`
	const delta = `{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"abc"}`
	for _, tc := range []struct {
		name           string
		events         []string
		class, message string
	}{
		{"reasoning content", []string{`{"type":"response.completed","response":{"id":"resp","model":"m","output":[{"type":"reasoning","id":"r","summary":[],"content":{}}]}}`}, "TypeError", "item.content?.forEach is not a function"},
		{"primitive output", []string{`{"type":"response.completed","response":{"id":"resp","model":"m","output":[2]}}`}, "TypeError", "Cannot use 'in' operator to search for 'id' in 2"},
		{"opening order", []string{created,
			`{"type":"response.output_item.added","output_index":3,"item":{"id":"3","type":"message","content":[]}}`,
			`{"type":"response.output_item.added","output_index":2,"item":{"id":"2","type":"message","content":[]}}`,
			`{"type":"response.completed","response":{"id":"resp","model":"m","output":[{"id":"0","type":"message","content":[]}]}}`}, "Error", "Responses terminal envelope omitted output indexes: 3, 2"},
		{"snapshot coordinates", []string{created, message, delta,
			`{"type":"response.completed","response":{"id":"resp","model":"m","output":[{"id":"msg","type":"message","content":[{"type":"output_text","text":"","annotations":[{"type":"url_citation","url":"u","title":"t","start_index":0,"end_index":2}]}]}]}}`}, "RangeError", "Code-point range exceeds text"},
		{"missing annotation", []string{created, message, delta,
			`{"type":"response.output_text.annotation.added","output_index":0,"content_index":0,"annotation_index":0}`}, "TypeError", "Cannot read properties of undefined (reading 'type')"},
		{"citation before ordinal", []string{created, message, delta,
			`{"type":"response.output_text.annotation.added","output_index":0,"content_index":0,"annotation_index":2,"annotation":{"type":"url_citation","url":"u","title":"t","end_index":2}}`}, "RangeError", "Responses start_index must be a non-negative safe integer: undefined"},
		{"noniterable logprobs", []string{created, message,
			`{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"x","logprobs":{}}`}, "TypeError", "tokens is not iterable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, err := readFrames(t, tc.events...)
			requireError(t, err, tc.class, tc.message)
		})
	}
}

func writeChoiceEvents(t *testing.T, tail ...ir.Record) ([]string, error) {
	t.Helper()
	turns := &turnLog{roundtrip.NewReferenceBuilder(), jsonx.NewArray()}
	records := []ir.Record{
		ir.Write{Kind: ir.Assign, Path: ir.Path{"model"}, Value: "m"},
		ir.Start{},
		ir.Write{Kind: ir.Initialize, Path: ir.ChoicePath(0), Value: parseObject(t, `{"items":[],"logprobs":[]}`)},
	}
	records = append(records, tail...)
	stream := func(yield func(ir.Record, error) bool) {
		for _, r := range records {
			if !yield(r, nil) {
				return
			}
		}
	}
	var events []string
	for f, err := range WriteEvents(stream, turns, fixedOptions()) {
		if err != nil {
			return events, err
		}
		events = append(events, kind(f.Event))
	}
	return events, nil
}

func writeTextEvents(t *testing.T, tail ...ir.Record) ([]string, error) {
	t.Helper()
	records := []ir.Record{
		ir.Write{Kind: ir.Initialize, Path: ir.ItemPath(0, 0), Value: parseObject(t, `{"type":"message","content":[]}`)},
		ir.Write{Kind: ir.Initialize, Path: ir.PartPath(0, 0, 0), Value: parseObject(t, `{"type":"text","text":""}`)},
	}
	return writeChoiceEvents(t, append(records, tail...)...)
}

func TestSplitTextInitialization(t *testing.T) {
	for _, tc := range []struct{ kind, field string }{
		{"text", "text"},
		{"refusal", "refusal"},
		{"function_call", "arguments"},
		{"custom_tool_call", "input"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			path := ir.ItemPath(0, 0)
			seed := jsonx.NewObject(jsonx.M("type", tc.kind))
			var records []ir.Record
			if tc.kind == "text" || tc.kind == "refusal" {
				records = append(records, ir.Write{Kind: ir.Initialize, Path: path, Value: parseObject(t, `{"type":"message","content":[]}`)})
				path = ir.PartPath(0, 0, 0)
			} else {
				seed.Set("call_id", "c")
				seed.Set("name", "f")
			}
			records = append(records,
				ir.Write{Kind: ir.Initialize, Path: path, Value: seed},
				ir.Write{Kind: ir.Initialize, Path: path.Join(tc.field), Value: ""},
			)
			events, err := writeChoiceEvents(t, records...)
			requireError(t, err, "TypeError", "Cannot read properties of undefined (reading 'length')")
			if !slices.Equal(events, []string{"response.created", "response.in_progress"}) {
				t.Fatalf("events before failure: %v", events)
			}
		})
	}
}

func TestLogprobOwnerLifecycle(t *testing.T) {
	t.Parallel()
	const valid = `{"token":"a","logprob":-1}`
	for _, tc := range []struct {
		name, token string
		closed      []ir.Record
		message     string
	}{
		{"token type", `{"token":1,"logprob":"a"}`, nil, "Responses logprob token requires a token"},
		{"logprob type", `{"token":"a","logprob":"a"}`, nil, "Responses logprob token requires a token"},
		{"part ended", valid, []ir.Record{ir.PartEnd{}}, `Unknown open output IR unit: ["choices",0,"items",0,"content",0]`},
		{"item ended", valid, []ir.Record{ir.PartEnd{}, ir.ItemEnd{}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := ir.Path{"choices", 0, "logprobs", 0}
			tail := []ir.Record{ir.Write{Kind: ir.Initialize, Path: path, Value: parseObject(t, `{"scope":"text_part","item_index":0,"content_index":0,"tokens":[]}`)}}
			tail = append(tail, tc.closed...)
			tail = append(tail, ir.Write{Kind: ir.Assign, Path: path.Join("tokens", 0), Value: parseObject(t, tc.token)})
			if tc.message == "" {
				tail = append(tail, ir.ChoiceEnd{FinishReason: ir.FinishStop}, ir.Finish{Status: ir.Completed})
			}
			events, err := writeTextEvents(t, tail...)
			if tc.message != "" {
				requireError(t, err, "TypeError", tc.message)
			} else if err != nil || !slices.Contains(events, "response.completed") {
				t.Fatalf("events %v, error %v", events, err)
			}
			if slices.Contains(events, "response.output_text.delta") {
				t.Fatalf("unexpected logprob delta in %v", events)
			}
		})
	}
}

func TestAnnotationBatchError(t *testing.T) {
	t.Parallel()
	path := ir.PartPath(0, 0, 0)
	citations := jsonx.NewArray(
		parseObject(t, `{"type":"source_citation","source_kind":"url","source":"u","output_text_range":{"start":0,"end_exclusive":1}}`),
		parseObject(t, `{"type":"source_citation","source_kind":"url","source":"v","output_text_range":{"start":0,"end_exclusive":2}}`),
	)
	events, err := writeTextEvents(t,
		ir.Write{Kind: ir.Append, Path: path.Join("text"), Value: "a"},
		ir.Write{Kind: ir.Assign, Path: path.Join("annotations"), Value: citations},
	)
	requireError(t, err, "RangeError", "output IR range is outside text or splits a surrogate pair")
	if slices.Contains(events, "response.output_text.annotation.added") {
		t.Fatalf("partial batch in %v", events)
	}
}

func TestOutputTextWireValues(t *testing.T) {
	t.Parallel()
	const created = `{"type":"response.created","response":{"id":"r","model":"m","output":[]}}`
	const message = `{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"m","content":[]}}`
	const delta = `{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"x"}`
	const citation = `{"type":"url_citation","start_index":0,"end_index":1,"title":"x","url":"y"}`
	c, records, err := readFrames(t, created, message, `{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"x","logprobs":"ab"}`)
	requireError(t, err, "Error", "Responses stream ended without a terminal response")
	if got := common.JSONText(c.Value(ir.Path{"choices", 0, "logprobs", 0, "tokens"})); got != `["a","b"]` || len(records) != 10 {
		t.Fatalf("tokens %s, %d records", got, len(records))
	}
	_, records, err = readFrames(t, created, message, `{"type":"response.output_text.done","output_index":0,"content_index":0,"text":"x","logprobs":{}}`)
	requireError(t, err, "TypeError", "tokens.forEach is not a function")
	if len(records) != 4 {
		t.Fatalf("got %d records", len(records))
	}
	_, _, err = readFrames(t, created, message, `{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":{"toString":"a"}}`)
	requireError(t, err, "TypeError", "Cannot convert object to primitive value")
	_, _, err = readFrames(t, created, message, delta,
		`{"type":"response.output_text.annotation.added","output_index":0,"content_index":0,"annotation_index":0,"annotation":`+citation+`}`,
		`{"type":"response.completed","response":{"id":"r","model":"m","output":[{"type":"message","id":"m","content":[{"type":"output_text","text":"","annotations":[`+citation+`]}]}]}}`)
	requireError(t, err, "TypeError", "Text coordinate index covers 1 UTF-16 units, not 0")
}

func TestPendingBatchFailure(t *testing.T) {
	events, err := writeTextEvents(t, ir.PartEnd{}, ir.ItemEnd{},
		ir.Write{Kind: ir.Initialize, Path: ir.ItemPath(0, 1), Value: parseObject(t, `{"type":"function_call","name":"a","arguments":""}`)},
		ir.Write{Kind: ir.Initialize, Path: ir.ItemPath(0, 2), Value: parseObject(t, `{"type":"function_call","name":"","arguments":""}`)},
		ir.Write{Kind: ir.Assign, Path: ir.ItemPath(0, 1).Join("call_id"), Value: "x"})
	requireError(t, err, "TypeError", "Completed tool calls require a name")
	count := 0
	for _, event := range events {
		if event == "response.output_item.added" {
			count++
		}
	}
	if count != 1 {
		t.Fatal(events)
	}
}

func TestPolicyFailureStopsSource(t *testing.T) {
	_, records, err := readFrames(t, `{"type":"response.completed","response":{"id":"resp","model":"m","output":[],"error":{"code":"bio_policy","message":"foo"}}}`)
	if err != nil {
		t.Fatal(err)
	}
	source := func(yield func(ir.Record, error) bool) {
		for _, record := range records {
			if !yield(record, nil) {
				return
			}
		}
		t.Fatal("read past policy finish")
	}
	var got []string
	for f, err := range WriteEvents(source, &turnLog{roundtrip.NewReferenceBuilder(), jsonx.NewArray()}, fixedOptions()) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, kind(f.Event))
	}
	if !slices.Equal(got, []string{"response.created", "response.in_progress", "response.failed"}) {
		t.Fatal(got)
	}
}

func TestImageFormatPrototype(t *testing.T) {
	source := func(yield func(ir.Record, error) bool) {
		for _, record := range []ir.Record{
			ir.Write{Kind: ir.Assign, Path: ir.Path{"model"}, Value: "m"}, ir.Start{},
			ir.Write{Kind: ir.Initialize, Path: ir.ChoicePath(0), Value: parseObject(t, `{"items":[]}`)},
			ir.Write{Kind: ir.Initialize, Path: ir.ItemPath(0, 0), Value: parseObject(t, `{"type":"message","content":[]}`)},
			ir.Write{Kind: ir.Initialize, Path: ir.PartPath(0, 0, 0), Value: parseObject(t, `{"type":"image","image":{"data":"YQ==","media_type":"__proto__"}}`)}, ir.PartEnd{}} {
			if !yield(record, nil) {
				return
			}
		}
	}
	for f, err := range WriteEvents(source, &turnLog{roundtrip.NewReferenceBuilder(), jsonx.NewArray()}, fixedOptions()) {
		if err != nil {
			t.Fatal(err)
		}
		if kind(f.Event) == "response.output_item.done" {
			item, _ := f.Event.Object("item")
			if common.JSONText(item.Field("output_format")) != "{}" {
				t.Fatal(common.JSONText(item))
			}
			return
		}
	}
	t.Fatal("missing image completion")
}
