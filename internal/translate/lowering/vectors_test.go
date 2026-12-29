package lowering_test

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/protocoltest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/lowering"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

var logger = slog.New(slog.DiscardHandler)

func object(c *testvec.Case, i int) *jsonx.Object {
	object, _ := c.Arg(i).(*jsonx.Object)
	return object
}

// checkLowered compares a LowerRequestResult. lowered is nil or the payload
// itself if there was nothing to do.
func checkLowered(c *testvec.Case, payload, lowered *jsonx.Object, err error) {
	var requestError *lowering.RequestError
	switch {
	case errors.As(err, &requestError):
		c.Check(jsonx.NewObject(
			jsonx.M("kind", "error"), jsonx.M("message", requestError.Message), jsonx.M("param", requestError.Param),
		), nil)
	case err != nil:
		c.Check(nil, err)
	case lowered == nil || lowered == payload:
		c.Check(jsonx.NewObject(jsonx.M("kind", "unchanged")), nil)
	default:
		c.Check(jsonx.NewObject(jsonx.M("kind", "rewritten"), jsonx.M("payload", lowered)), nil)
	}
}

func checkContent(c *testvec.Case, content *jsonx.Array, err error) {
	var requestError *lowering.RequestError
	if errors.As(err, &requestError) {
		c.Check(jsonx.NewObject(
			jsonx.M("ok", false), jsonx.M("message", requestError.Message), jsonx.M("param", requestError.Param),
		), nil)
		return
	}
	c.Check(jsonx.NewObject(jsonx.M("ok", true), jsonx.M("content", content)), err)
}

func runRestorer(c *testvec.Case, restorer lowering.StreamRestorer) {
	protocoltest.RunOps(c, func(method string, args []any) (any, error) {
		if method == "flush" {
			return translatetest.ObjectsValue(append([]*jsonx.Object{}, restorer.Flush()...)), nil
		}
		events, err := restorer.Push(args[0].(*jsonx.Object))
		return translatetest.ObjectsValue(append([]*jsonx.Object{}, events...)), err
	})
}

func TestVectors(t *testing.T) {
	t.Parallel()
	testvec.RunWith(t, testvec.Options{Markers: translatetest.Markers(nil), Parallel: true}, testvec.Handlers{
		"CustomToolLoweringError": func(c *testvec.Case) {
			err := &lowering.RequestError{Message: testvec.Arg[string](c, 0), Param: testvec.Arg[string](c, 1)}
			c.Check(jsonx.NewObject(
				jsonx.M("name", err.ErrorName()), jsonx.M("message", err.Error()), jsonx.M("param", err.Param),
			), nil)
		},
		"buildCustomToolInputSchema": func(c *testvec.Case) { c.Check(lowering.CustomToolInputSchema(object(c, 0)), nil) },
		"wrapCustomToolInput":        func(c *testvec.Case) { c.Check(lowering.WrapCustomToolInput(c.Arg(0)), nil) },
		"unwrapCustomToolInput": func(c *testvec.Case) {
			c.Check(lowering.UnwrapCustomToolInput(testvec.Arg[string](c, 0), logger), nil)
		},
		"allocateLoweredCustomToolName": func(c *testvec.Case) {
			name := testvec.Arg[string](c, 0)
			before, taken := translatetest.StringSet(c.Arg(2)), translatetest.StringSet(c.Arg(2))
			lowered := lowering.AllocateName(name, translatetest.StringSet(c.Arg(1)), taken)
			// The set grows at its end.
			names := jsonx.NewArray(c.Arg(2).(*testvec.Set).Items...)
			if !before[lowered] {
				names.Append(lowered)
			}
			if len(taken) != names.Len() || !taken[lowered] {
				c.Errorf("taken = %v after allocating %q", taken, lowered)
			}
			c.Check(jsonx.NewObject(jsonx.M("name", lowered), jsonx.M("taken", names)), nil)
		},

		"lowerOpenAIChatCompletionsCustomTools": func(c *testvec.Case) {
			tools, err := lowering.LowerChatCustomTools(object(c, 0))
			var payload *jsonx.Object
			if tools != nil {
				payload = tools.Payload
			}
			checkLowered(c, nil, payload, err)
		},
		"lowerOpenAIResponsesCustomTools": func(c *testvec.Case) {
			tools, err := lowering.LowerResponsesCustomTools(object(c, 0))
			var payload *jsonx.Object
			if tools != nil {
				payload = tools.Payload
			}
			checkLowered(c, nil, payload, err)
		},
		"createOpenAIChatCompletionsCustomToolStreamRestorer": func(c *testvec.Case) {
			tools, err := lowering.LowerChatCustomTools(object(c, 0))
			if err != nil {
				c.Fatal(err)
			}
			runRestorer(c, tools.NewStreamRestorer(logger))
		},
		"createOpenAIResponsesCustomToolStreamRestorer": func(c *testvec.Case) {
			tools, err := lowering.LowerResponsesCustomTools(object(c, 0))
			if err != nil {
				c.Fatal(err)
			}
			created := 0
			runRestorer(c, tools.NewStreamRestorer(func() string {
				created++
				return "ctc_" + strings.Repeat(fmt.Sprintf("%02x", (created-1)&255), 16)
			}, logger))
		},

		"lowerOpenAIResponsesAgentMessages": func(c *testvec.Case) {
			payload := object(c, 0)
			lowered, err := lowering.LowerResponsesAgentMessages(payload, openairesponses.IsCodexAudioReference)
			checkLowered(c, payload, lowered, err)
		},
		"lowerOpenAIResponsesAgentMessageContent": func(c *testvec.Case) {
			content, err := lowering.LowerResponsesAgentMessageContent(object(c, 0), openairesponses.IsCodexAudioReference)
			checkContent(c, content, err)
		},
		"lowerOpenAIResponsesStandaloneToolOutputs": func(c *testvec.Case) {
			payload := object(c, 0)
			lowered, err := lowering.LowerResponsesStandaloneToolOutputs(payload)
			checkLowered(c, payload, lowered, err)
		},
		"lowerOpenAIResponsesStandaloneToolOutputContent": func(c *testvec.Case) {
			content, err := lowering.LowerResponsesStandaloneToolOutputContent(object(c, 0), testvec.IntArg(c, 1))
			checkContent(c, content, err)
		},
	})
}

func TestAgentMessagePartTypeWithoutText(t *testing.T) {
	t.Parallel()
	payload, err := jsonx.Parse(`{"input":[{"type":"agent_message","author":"a","recipient":"b","content":[{"type":1.0}]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = lowering.LowerResponsesAgentMessages(payload.(*jsonx.Object), openairesponses.IsCodexAudioReference)
	if err == nil || testvec.ErrorName(err) != "TypeError" || err.Error() != "Cannot convert object to primitive value" {
		t.Errorf("got %s: %v", testvec.ErrorName(err), err)
	}
}

func parseJSON(t *testing.T, text string) *jsonx.Object {
	t.Helper()
	value, err := jsonx.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return value.(*jsonx.Object)
}

func requireLoweringError(t *testing.T, err error, class, message string) {
	t.Helper()
	if err == nil || testvec.ErrorName(err) != class || err.Error() != message {
		t.Fatalf("got %s %v, want %s %q", testvec.ErrorName(err), err, class, message)
	}
}

func TestResponsesCustomToolRestorerNilLogger(t *testing.T) {
	t.Parallel()
	tools, err := lowering.LowerResponsesCustomTools(parseJSON(t, `{"tools":[{"type":"custom","name":"foo"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	restorer := tools.NewStreamRestorer(func() string { return "ctc_test" }, nil)
	events, err := restorer.Push(parseJSON(t, `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_abc","call_id":"c1","name":"foo","arguments":"{}"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d events", len(events))
	}
	item, _ := events[0].Object("item")
	if item.Field("type") != "custom_tool_call" || item.Field("input") != "{}" {
		t.Fatalf("got %s", common.JSONText(item))
	}
}

func TestResponsesCustomToolExplicitNullNamespace(t *testing.T) {
	t.Parallel()
	lowered, err := lowering.LowerResponsesCustomTools(parseJSON(t, `{"tools":[{"type":"function","name":"bar","parameters":{}}],"input":[{"type":"custom_tool_call","name":"bar","namespace":null,"call_id":"c","input":"x"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	input, _ := lowered.Payload.Array("input")
	call, _ := input.At(0).(*jsonx.Object)
	if call.Field("type") != "function_call" || call.Field("name") != "bar" {
		t.Fatalf("got %s", common.JSONText(call))
	}

	tools, err := lowering.LowerResponsesCustomTools(parseJSON(t, `{"input":[{"type":"custom_tool_call","name":"foo","namespace":null,"call_id":"c1","input":"x"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	restorer := tools.NewStreamRestorer(func() string { return "ctc_generated" }, logger)
	events, err := restorer.Push(parseJSON(t, `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_abc","call_id":"c1","name":"foo","arguments":"{\"input\":\"y\"}"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d events", len(events))
	}
	item, _ := events[0].Object("item")
	if item.Field("type") != "custom_tool_call" || !item.Has("namespace") || item.Field("namespace") != nil || item.Field("input") != "y" {
		t.Fatalf("got %s", common.JSONText(item))
	}
}

func TestResponsesCustomToolOutputIndexValidation(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"response.output_item.added", "response.output_item.done"} {
		tools, err := lowering.LowerResponsesCustomTools(parseJSON(t, `{"tools":[{"type":"custom","name":"foo"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		restorer := tools.NewStreamRestorer(func() string { return "ctc_generated" }, logger)
		_, err = restorer.Push(parseJSON(t, `{"type":"`+kind+`","output_index":-1,"item":{"type":"message","content":[]}}`))
		requireLoweringError(t, err, "RangeError", "OpenAI Responses output_index must be a non-negative safe integer: -1")
	}
}

func TestResponsesCustomToolRestoreResponseShape(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ event, message string }{
		{`{"type":"response.created","response":{"output":{}}}`, "response.output.map is not a function"},
		{`{"type":"response.created","response":{"output":"x"}}`, "response.output.map is not a function"},
		{`{"type":"response.created","response":5}`, "Cannot read properties of undefined (reading 'map')"},
		{`{"type":"response.created","response":[]}`, "Cannot read properties of undefined (reading 'map')"},
	} {
		tools, err := lowering.LowerResponsesCustomTools(parseJSON(t, `{"tools":[{"type":"custom","name":"foo"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		restorer := tools.NewStreamRestorer(func() string { return "ctc_generated" }, logger)
		_, err = restorer.Push(parseJSON(t, tc.event))
		requireLoweringError(t, err, "TypeError", tc.message)
	}
}

func TestResponsesCustomToolArgumentsAndDeltaTypes(t *testing.T) {
	t.Parallel()
	toolsPayload := `{"tools":[{"type":"custom","name":"foo"}]}`

	t.Run("done missing arguments", func(t *testing.T) {
		t.Parallel()
		tools, err := lowering.LowerResponsesCustomTools(parseJSON(t, toolsPayload))
		if err != nil {
			t.Fatal(err)
		}
		restorer := tools.NewStreamRestorer(func() string { return "ctc_generated" }, logger)
		_, err = restorer.Push(parseJSON(t, `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_abc","call_id":"c1","name":"foo"}}`))
		requireLoweringError(t, err, "TypeError", "Cannot read properties of undefined (reading 'length')")
	})

	t.Run("done null arguments", func(t *testing.T) {
		t.Parallel()
		tools, err := lowering.LowerResponsesCustomTools(parseJSON(t, toolsPayload))
		if err != nil {
			t.Fatal(err)
		}
		restorer := tools.NewStreamRestorer(func() string { return "ctc_generated" }, logger)
		_, err = restorer.Push(parseJSON(t, `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_abc","call_id":"c1","name":"foo","arguments":null}}`))
		requireLoweringError(t, err, "TypeError", "Cannot read properties of null (reading 'length')")
	})

	t.Run("number arguments and delta", func(t *testing.T) {
		t.Parallel()
		tools, err := lowering.LowerResponsesCustomTools(parseJSON(t, toolsPayload))
		if err != nil {
			t.Fatal(err)
		}
		restorer := tools.NewStreamRestorer(func() string { return "ctc_generated" }, logger)
		if _, err := restorer.Push(parseJSON(t, `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_abc","call_id":"c1","name":"foo","arguments":5}}`)); err != nil {
			t.Fatal(err)
		}
		if events, err := restorer.Push(parseJSON(t, `{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_abc","delta":"z"}`)); err != nil || len(events) != 0 {
			t.Fatalf("delta events %v, %v", events, err)
		}
		events, err := restorer.Push(parseJSON(t, `{"type":"response.function_call_arguments.done","output_index":0,"item_id":"fc_abc","arguments":""}`))
		if err != nil || len(events) != 2 || events[0].Field("delta") != "5z" || events[1].Field("input") != "5z" {
			t.Fatalf("done events %v, %v", events, err)
		}
	})

	t.Run("missing delta", func(t *testing.T) {
		t.Parallel()
		tools, err := lowering.LowerResponsesCustomTools(parseJSON(t, toolsPayload))
		if err != nil {
			t.Fatal(err)
		}
		restorer := tools.NewStreamRestorer(func() string { return "ctc_generated" }, logger)
		if _, err := restorer.Push(parseJSON(t, `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_abc","call_id":"c1","name":"foo","arguments":"{\"input\":\"x\"}"}}`)); err != nil {
			t.Fatal(err)
		}
		if events, err := restorer.Push(parseJSON(t, `{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_abc"}`)); err != nil || len(events) != 0 {
			t.Fatalf("delta events %v, %v", events, err)
		}
		events, err := restorer.Push(parseJSON(t, `{"type":"response.function_call_arguments.done","output_index":0,"item_id":"fc_abc","arguments":""}`))
		want := `{"input":"x"}undefined`
		if err != nil || len(events) != 2 || events[0].Field("delta") != want || events[1].Field("input") != want {
			t.Fatalf("done events %v, %v", events, err)
		}
	})

	t.Run("done missing arguments after buffer", func(t *testing.T) {
		t.Parallel()
		tools, err := lowering.LowerResponsesCustomTools(parseJSON(t, toolsPayload))
		if err != nil {
			t.Fatal(err)
		}
		restorer := tools.NewStreamRestorer(func() string { return "ctc_generated" }, logger)
		if _, err := restorer.Push(parseJSON(t, `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_abc","call_id":"c1","name":"foo","arguments":"{\"input\":\"x\"}"}}`)); err != nil {
			t.Fatal(err)
		}
		_, err = restorer.Push(parseJSON(t, `{"type":"response.function_call_arguments.done","output_index":0,"item_id":"fc_abc"}`))
		requireLoweringError(t, err, "TypeError", "Cannot read properties of undefined (reading 'length')")
	})
}

func TestResponsesCustomToolExplicitEmptyItemID(t *testing.T) {
	t.Parallel()
	tools, err := lowering.LowerResponsesCustomTools(parseJSON(t, `{"tools":[{"type":"custom","name":"foo"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	restorer := tools.NewStreamRestorer(func() string { return "ctc_generated" }, logger)
	if _, err := restorer.Push(parseJSON(t, `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"","call_id":"c1","name":"foo","arguments":"{}"}}`)); err != nil {
		t.Fatal(err)
	}
	events, err := restorer.Push(parseJSON(t, `{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_other","delta":"z"}`))
	if err != nil || len(events) != 1 || events[0].Field("type") != "response.function_call_arguments.delta" || events[0].Field("delta") != "z" {
		t.Fatalf("got %v, %v", events, err)
	}
}

func TestResponsesLoweringNullInput(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		run  func(*jsonx.Object) error
	}{
		{"agent messages", func(p *jsonx.Object) error {
			_, err := lowering.LowerResponsesAgentMessages(p, openairesponses.IsCodexAudioReference)
			return err
		}},
		{"standalone tool outputs", func(p *jsonx.Object) error {
			_, err := lowering.LowerResponsesStandaloneToolOutputs(p)
			return err
		}},
		{"custom tools", func(p *jsonx.Object) error {
			_, err := lowering.LowerResponsesCustomTools(p)
			return err
		}},
	} {
		for _, payload := range []string{`{"input":[null]}`, `{"tools":[{"type":"custom","name":"x"}],"input":[null]}`} {
			err := tc.run(parseJSON(t, payload))
			requireLoweringError(t, err, "TypeError", "Cannot read properties of null (reading 'type')")
		}
	}
}

func TestChatCustomToolRestorerPreservesNegativeZeroChoice(t *testing.T) {
	t.Parallel()
	tools, err := lowering.LowerChatCustomTools(parseJSON(t, `{"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"custom","custom":{"name":"patch"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	restorer := tools.NewStreamRestorer(logger)
	if _, err := restorer.Push(parseJSON(t, `{"id":"x","choices":[{"index":-0,"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"patch","arguments":"{\"input\":\"x\"}"}}]},"finish_reason":null}]}`)); err != nil {
		t.Fatal(err)
	}
	events, err := restorer.Push(parseJSON(t, `{"id":"x","choices":[{"index":-0,"delta":{},"finish_reason":"tool_calls"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("got %d events", len(events))
	}
	for _, event := range events {
		choices, _ := event.Array("choices")
		choice, _ := choices.At(0).(*jsonx.Object)
		if got := choice.Field("index"); got.(jsonx.Number).String() != "-0" {
			t.Fatalf("index %v in %s", got, common.JSONText(event))
		}
	}
}
