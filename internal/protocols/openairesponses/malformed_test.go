package openairesponses_test

import (
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

// checkTypeError checks for an error whose text comes from the JavaScript engine.
func checkTypeError(t *testing.T, err error, want string) {
	t.Helper()
	var typeError *jsonx.TypeError
	if !errors.As(err, &typeError) || err.Error() != want {
		t.Errorf("got error %v, want %s", err, want)
	}
}

func TestExpandingMalformedItems(t *testing.T) {
	t.Parallel()
	for item, want := range map[string]string{
		`{"type":"message","id":"i"}`:                        "Cannot read properties of undefined (reading 'map')",
		`{"type":"message","id":"i","content":null}`:         "Cannot read properties of null (reading 'map')",
		`{"type":"reasoning","id":"i"}`:                      "Cannot read properties of undefined (reading 'forEach')",
		`{"type":"reasoning","id":"i","summary":null}`:       "Cannot read properties of null (reading 'forEach')",
		`{"type":"reasoning","id":"i","summary":[{}]}`:       "Cannot read properties of undefined (reading 'length')",
		`{"type":"function_call","id":"i"}`:                  "Cannot read properties of undefined (reading 'length')",
		`{"type":"function_call","id":"i","arguments":null}`: "Cannot read properties of null (reading 'length')",
		`{"type":"custom_tool_call","id":"i"}`:               "Cannot read properties of undefined (reading 'length')",
	} {
		t.Run(item, func(t *testing.T) {
			t.Parallel()
			response := parse(t, `{"id":"r","status":"completed","output":[`+item+`]}`)
			_, err := openairesponses.ResultToEvents(response, openairesponses.ExpandOptions{})
			checkTypeError(t, err, want)
		})
	}
}

func TestItemsWithoutTools(t *testing.T) {
	t.Parallel()
	calls := map[string]func(*jsonx.Object) error{
		"MapTools": func(payload *jsonx.Object) error {
			_, err := openairesponses.MapTools(payload, func(tool jsonx.Value, _ int, _ *jsonx.Array) (jsonx.Value, error) { return tool, nil })
			return err
		},
		"CollectTools": func(payload *jsonx.Object) error {
			_, err := openairesponses.CollectTools(payload)
			return err
		},
		"CollectToolEntries": func(payload *jsonx.Object) error {
			_, err := openairesponses.CollectToolEntries(payload)
			return err
		},
	}
	for _, kind := range []string{"additional_tools", "tool_search_output"} {
		for name, call := range calls {
			t.Run(kind+" "+name, func(t *testing.T) {
				t.Parallel()
				err := call(parse(t, `{"input":[{"type":"`+kind+`"}]}`))
				checkTypeError(t, err, "Cannot read properties of undefined (reading 'map')")
				err = call(parse(t, `{"input":[{"type":"`+kind+`","tools":null}]}`))
				checkTypeError(t, err, "Cannot read properties of null (reading 'map')")
			})
		}
	}
}

func TestReplayingMalformedItems(t *testing.T) {
	t.Parallel()
	for item, want := range map[string]string{
		`{"type":"message"}`:                           "Cannot read properties of undefined (reading 'map')",
		`{"type":"message","content":null}`:            "Cannot read properties of null (reading 'map')",
		`{"type":"shell_call_output"}`:                 "Cannot read properties of undefined (reading 'map')",
		`{"type":"shell_call_output","output":null}`:   "Cannot read properties of null (reading 'map')",
		`{"type":"shell_call_output","output":[null]}`: "Cannot destructure property 'created_by' of 'object null' as it is null.",
	} {
		t.Run(item, func(t *testing.T) {
			t.Parallel()
			_, err := openairesponses.ToInputItem(parse(t, item))
			checkTypeError(t, err, want)
		})
	}
	for _, text := range []string{`{"type":"function_call_output"}`, `{"type":"reasoning"}`} {
		item := parse(t, text)
		if got, err := openairesponses.ToInputItem(item); err != nil || got != item {
			t.Errorf("%s: got %v, %v", text, got, err)
		}
	}
}

func TestOutcomeAfterErrorEvent(t *testing.T) {
	t.Parallel()
	const undefined, null = "Cannot read properties of undefined (reading 'status')", "Cannot read properties of null (reading 'status')"
	for _, test := range []struct {
		kind, response string // JSON of the response, or empty
		wantTypeError  string
		wantFailure    bool
	}{
		{"response.completed", "", undefined, false},
		{"response.completed", "null", null, false},
		{"response.completed", "5", "", false},
		{"response.incomplete", "", undefined, false},
		{"response.incomplete", "null", null, false},
		{"response.incomplete", "5", "", false},
		{"response.failed", "", "", true},
		{"response.failed", "null", "", true},
		{"response.failed", "5", "", true},
	} {
		t.Run(test.kind+" "+test.response, func(t *testing.T) {
			t.Parallel()
			failureEvent, terminalEvent := parse(t, `{"type":"error","message":"boom"}`), parse(t, `{"type":"`+test.kind+`"}`)
			if test.response != "" {
				terminalEvent = parse(t, `{"type":"`+test.kind+`","response":`+test.response+`}`)
			}
			accumulator := openairesponses.NewEventAccumulator()
			for _, event := range []*jsonx.Object{failureEvent, terminalEvent} {
				if err := accumulator.Accept(event); err != nil {
					t.Fatal(err)
				}
			}
			terminal, failure, outcomeErr := accumulator.Outcome()
			result, resultErr := openairesponses.CollectResult(func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
				_ = yield(common.EventFrame(failureEvent), nil) && yield(common.EventFrame(terminalEvent), nil)
			})
			if test.wantTypeError != "" {
				checkTypeError(t, outcomeErr, test.wantTypeError)
				checkTypeError(t, resultErr, test.wantTypeError)
				return
			}
			if outcomeErr != nil {
				t.Fatal(outcomeErr)
			}
			if test.wantFailure {
				var eventError *common.EventError
				if terminal != nil || failure != failureEvent {
					t.Errorf("got outcome %v, %v", terminal, failure)
				}
				if !errors.As(resultErr, &eventError) || resultErr.Error() != "boom" {
					t.Errorf("got result error %v", resultErr)
				}
				return
			}
			if terminal != terminalEvent || failure != nil || resultErr != nil || !jsonx.Equal(result, jsonx.Int(5)) {
				t.Errorf("got outcome %v, %v and result %v, %v", terminal, failure, result, resultErr)
			}
		})
	}
}

func TestReplayingMalformedArrays(t *testing.T) {
	t.Parallel()
	for item, want := range map[string]string{
		`{"type":"message","content":5}`:             "historyItem.content.map is not a function",
		`{"type":"message","content":{}}`:            "historyItem.content.map is not a function",
		`{"type":"message","content":"ab"}`:          "historyItem.content.map is not a function",
		`{"type":"message","content":true}`:          "historyItem.content.map is not a function",
		`{"type":"shell_call_output","output":5}`:    "historyItem.output.map is not a function",
		`{"type":"shell_call_output","output":{}}`:   "historyItem.output.map is not a function",
		`{"type":"shell_call_output","output":"ab"}`: "historyItem.output.map is not a function",
		`{"type":"shell_call_output","output":true}`: "historyItem.output.map is not a function",
	} {
		t.Run(item, func(t *testing.T) {
			t.Parallel()
			_, err := openairesponses.ToInputItem(parse(t, item))
			checkTypeError(t, err, want)
		})
	}
	// A missing element can only be built as a Go value.
	item := jsonx.NewObject(jsonx.M("type", "shell_call_output"), jsonx.M("output", jsonx.NewArray(jsonx.Undefined)))
	_, err := openairesponses.ToInputItem(item)
	checkTypeError(t, err, "Cannot destructure property 'created_by' of 'undefined' as it is undefined.")
}

func TestReplayingShellOutputValues(t *testing.T) {
	t.Parallel()
	for input, want := range map[string]string{
		`{"type":"shell_call_output","output":[1.0]}`:                              `{"type":"shell_call_output","output":[{"rawJSON":"1.0"}]}`,
		`{"type":"shell_call_output","output":["ab"]}`:                             `{"type":"shell_call_output","output":[{"0":"a","1":"b"}]}`,
		`{"type":"shell_call_output","output":[[1,2]]}`:                            `{"type":"shell_call_output","output":[{"0":1,"1":2}]}`,
		`{"type":"shell_call_output","output":[true]}`:                             `{"type":"shell_call_output","output":[{}]}`,
		`{"type":"shell_call_output","output":[1]}`:                                `{"type":"shell_call_output","output":[{}]}`,
		`{"type":"shell_call_output","output":[{"created_by":"x","stdout":"ok"}]}`: `{"type":"shell_call_output","output":[{"stdout":"ok"}]}`,
	} {
		t.Run(input, func(t *testing.T) {
			t.Parallel()
			source := parse(t, input)
			before := common.JSONText(source)
			got, err := openairesponses.ToInputItem(source)
			if err != nil {
				t.Fatal(err)
			}
			if common.JSONText(got) != want {
				t.Errorf("got %s, want %s", common.JSONText(got), want)
			}
			if common.JSONText(source) != before {
				t.Error("the input was modified")
			}
		})
	}
}

func TestOutcomeWithoutResponseAndNoErrorEvent(t *testing.T) {
	t.Parallel()
	const undefined, null = "Cannot read properties of undefined (reading 'status')", "Cannot read properties of null (reading 'status')"
	for _, test := range []struct {
		event, wantTypeError string
		wantResult           string
	}{
		{`{"type":"response.completed"}`, undefined, ""},
		{`{"type":"response.completed","response":null}`, null, ""},
		{`{"type":"response.incomplete"}`, undefined, ""},
		{`{"type":"response.incomplete","response":null}`, null, ""},
		{`{"type":"response.completed","response":5}`, "", "5"},
		{`{"type":"response.failed"}`, "", "$undefined"},
	} {
		t.Run(test.event, func(t *testing.T) {
			t.Parallel()
			accumulator := openairesponses.NewEventAccumulator()
			if err := accumulator.Accept(parse(t, test.event)); err != nil {
				t.Fatal(err)
			}
			_, _, outcomeErr := accumulator.Outcome()
			result, resultErr := accumulator.Result()
			if test.wantTypeError != "" {
				checkTypeError(t, outcomeErr, test.wantTypeError)
				checkTypeError(t, resultErr, test.wantTypeError)
				return
			}
			if outcomeErr != nil || resultErr != nil {
				t.Fatalf("got outcome %v and result %v", outcomeErr, resultErr)
			}
			if test.wantResult == "$undefined" {
				if result != jsonx.Undefined {
					t.Errorf("got result %v, want undefined", result)
				}
			} else if common.JSONText(result) != test.wantResult {
				t.Errorf("got result %s, want %s", common.JSONText(result), test.wantResult)
			}
		})
	}
}

func TestCollectToolsMalformedArrays(t *testing.T) {
	t.Parallel()
	const toolsError, inputError = "(payload.tools ?? []).map is not a function or its return value is not iterable", "(payload.input ?? []).flatMap is not a function or its return value is not iterable"
	for payload, want := range map[string]string{
		`{"tools":5}`:                 toolsError,
		`{"tools":"ab"}`:              toolsError,
		`{"tools":{}}`:                toolsError,
		`{"tools":true}`:              toolsError,
		`{"input":5}`:                 inputError,
		`{"input":"ab"}`:              inputError,
		`{"input":{}}`:                inputError,
		`{"input":true}`:              inputError,
		`{"tools":5,"input":5}`:       toolsError,
		`{"tools":[],"input":5}`:      inputError,
		`{"tools":null,"input":null}`: "",
		`{}`:                          "",
		`{"tools":[],"input":[]}`:     "",
	} {
		t.Run(payload, func(t *testing.T) {
			t.Parallel()
			object := parse(t, payload)
			entries, entriesErr := openairesponses.CollectToolEntries(object)
			tools, toolsErr := openairesponses.CollectTools(object)
			if want == "" {
				if entriesErr != nil || toolsErr != nil || len(entries) != 0 || len(tools) != 0 {
					t.Fatalf("got %v, %v and %v, %v", entries, entriesErr, tools, toolsErr)
				}
				return
			}
			checkTypeError(t, entriesErr, want)
			checkTypeError(t, toolsErr, want)
		})
	}
}
