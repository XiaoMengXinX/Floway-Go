package geminigeneratecontent

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/openairesponses"
	tt "github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

const lookupCall = `{"role":"model","parts":[{"functionCall":{"name":"f","args":{}}}]},`

func TestMissingFunctionResponse(t *testing.T) {
	const result = `{"role":"user","parts":[{"functionResponse":{"name":"f"}}]}`
	const some = "Cannot read properties of undefined (reading 'some')"
	for _, tc := range []struct {
		target       composition.TargetProtocol
		prefix, want string
	}{
		{openaichatcompletions.Target, lookupCall, some},
		{openaichatcompletions.Target, "", some},
		{openairesponses.Target, lookupCall, "output is not iterable"},
		{anthropicmessages.Target, lookupCall, "output is not iterable"},
	} {
		name := string(tc.target.Name())
		if tc.prefix == "" {
			name += "/unmatched"
		}
		t.Run(name, func(t *testing.T) {
			payload := parseObject(t, `{"contents":[`+tc.prefix+result+`]}`)
			_, err := composition.Compose(Source, tc.target)(t.Context(), payload, composition.Options{SidecarCodec: &tt.HandleCodec{}})
			if err == nil || testvec.ErrorName(err) != "TypeError" || err.Error() != tc.want {
				t.Fatalf("got %v, want TypeError %s", err, tc.want)
			}
		})
	}
}

func TestFunctionResponseOutput(t *testing.T) {
	for _, tc := range []struct {
		fields, chat string
		responses    jsonx.Value
	}{
		{`"response":null`, "null", "null"},
		{`"response":{}`, "{}", "{}"},
		{`"parts":[]`, "", jsonx.NewArray(parseObject(t, `{"type":"input_text"}`))},
	} {
		payload := parseObject(t, `{"contents":[`+lookupCall+`{"role":"user","parts":[{"functionResponse":{"name":"f",`+tc.fields+`}}]}]}`)
		for _, dst := range []struct {
			target composition.TargetProtocol
			path   ir.Path
			want   jsonx.Value
		}{
			{openaichatcompletions.Target, ir.Path{"messages", 1, "content"}, tc.chat},
			{openairesponses.Target, ir.Path{"input", 1, "output"}, tc.responses},
		} {
			trip, err := composition.Compose(Source, dst.target)(t.Context(), payload, composition.Options{SidecarCodec: &tt.HandleCodec{}})
			if err != nil {
				t.Fatal(dst.target.Name(), tc.fields, err)
			}
			if diff := testvec.Diff(dst.want, ir.ValueAt(trip.Target, dst.path)); diff != "" {
				t.Errorf("%s %s: %s", dst.target.Name(), tc.fields, diff)
			}
		}
	}
}
