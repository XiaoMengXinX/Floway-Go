package jsvalue_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

// All protocols that name their frames do it in the same way.
func TestFrameNames(t *testing.T) {
	t.Parallel()
	encoders := map[string]func(common.ProtocolFrame[*jsonx.Object]) (common.SSEFrame, bool){
		"anthropic": anthropicmessages.FrameToSSE,
		"images":    openaiimages.FrameToSSE,
		"responses": func(frame common.ProtocolFrame[*jsonx.Object]) (common.SSEFrame, bool) {
			return openairesponses.FrameToSSE(frame), true
		},
	}
	for _, test := range []struct {
		event string
		name  string // as JSON; empty if missing
		line  string
	}{
		{`{"type":"x"}`, `"x"`, "event: x\n"},
		{`{"type":5}`, `5`, "event: 5\n"},
		{`{"type":0}`, `0`, ""},
		{`{"type":true}`, `true`, "event: true\n"},
		{`{"type":false}`, `false`, ""},
		{`{"type":{"a":1}}`, `{"a":1}`, "event: [object Object]\n"},
		{`{"type":[]}`, `[]`, "event: \n"},
		{`{"type":[1,2]}`, `[1,2]`, "event: 1,2\n"},
		{`{"type":""}`, `""`, ""},
		{`{"type":null}`, `null`, ""},
		{`{"a":1}`, "", ""},
	} {
		event, err := jsonx.Parse(test.event)
		if err != nil {
			t.Fatal(err)
		}
		for protocol, encode := range encoders {
			frame, ok := encode(common.EventFrame(event.(*jsonx.Object)))
			if !ok {
				t.Fatalf("%s: no frame for %s", protocol, test.event)
			}
			name := ""
			if frame.Event != jsonx.Undefined {
				name = common.JSONText(frame.Event)
			}
			if name != test.name {
				t.Errorf("%s: got name %s for %s", protocol, name, test.event)
			}
			text, err := frame.Serialize()
			if want := test.line + "data: " + test.event + "\n\n"; err != nil || text != want {
				t.Errorf("%s: got %q, %v, want %q", protocol, text, err, want)
			}
		}
	}
}
