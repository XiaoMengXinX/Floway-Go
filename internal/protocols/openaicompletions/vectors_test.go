package openaicompletions_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaitest"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/protocoltest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	t.Parallel()
	testvec.RunWith(t, testvec.Options{Markers: protocoltest.Markers, Parallel: true}, testvec.Handlers{
		"openaiCompletionsErrorPayloadMessage": openaitest.ErrorPayloadMessage,
		"isOpenAICompletionsErrorEvent": func(c *testvec.Case) {
			c.Check(openaicompletions.IsErrorEvent(c.Arg(0)), nil)
		},
		"decodeOpenAICompletionsStream": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			frames, pulled := openaitest.Counted(protocoltest.ResultSource(s, 0, protocoltest.Frame))
			events := openaicompletions.DecodeStream(s.Context, frames)
			c.Check(protocoltest.CollectResults(s, events, protocoltest.Value, protocoltest.StreamErrorValue), nil)
			openaitest.CheckPulled(s, pulled)
		},
		"reassembleOpenAICompletionsEvents": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			chunks, pulled := openaitest.Counted(protocoltest.Source(s, 0, protocoltest.Event))
			result, err := openaicompletions.Reassemble(chunks)
			c.Check(result, protocoltest.Describe(err))
			openaitest.CheckPulled(s, pulled)
		},
		"openaiCompletionsProtocolFrameToSSEFrame": func(c *testvec.Case) {
			openaitest.CheckFrame(c, openaicompletions.FrameToSSE(protocoltest.ProtocolFrame(c.Arg(0))), true)
		},
	})
}
