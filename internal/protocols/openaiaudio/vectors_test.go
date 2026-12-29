package openaiaudio_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaitest"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/protocoltest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	t.Parallel()
	testvec.RunWith(t, testvec.Options{Markers: protocoltest.Markers, Parallel: true}, testvec.Handlers{
		"isOpenAIAudioTranscriptionDoneEvent": func(c *testvec.Case) {
			c.Check(openaiaudio.IsDoneEvent(c.Arg(0)), nil)
		},
		"decodeOpenAIAudioTranscriptionsStream": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			frames, pulled := openaitest.Counted(protocoltest.ResultSource(s, 0, protocoltest.Frame))
			items := openaiaudio.DecodeStream(s.Context, frames)
			c.Check(protocoltest.CollectResults(s, items, openaitest.Item, protocoltest.StreamErrorValue), nil)
			openaitest.CheckPulled(s, pulled)
		},
		"serializeModelFieldOpenAIAudioTranscriptionRequest": func(c *testvec.Case) {
			c.Check(openaitest.Body(request(c).ModelFieldBody(testvec.Arg[string](c, 1))), nil)
		},
		"serializeModelPathOpenAIAudioTranscriptionRequest": func(c *testvec.Case) {
			c.Check(openaitest.Body(request(c).ModelPathBody()), nil)
		},
	})
}

func request(c *testvec.Case) *openaiaudio.TranscriptionRequest {
	request := &openaiaudio.TranscriptionRequest{}
	entries, _ := openaitest.Object(c.Arg(0)).Array("entries")
	for _, entry := range entries.All() {
		raw := entry.(*jsonx.Object)
		var part common.HTTPMultipartPart
		part.Name, _ = raw.String("name")
		if text, ok := raw.String("value"); ok {
			part.Value = text
		} else {
			part.File = openaitest.File(raw.Field("value"))
		}
		if contentType, ok := raw.String("contentType"); ok {
			part.ContentType = &contentType
		}
		request.Entries = append(request.Entries, part)
	}
	return request
}
