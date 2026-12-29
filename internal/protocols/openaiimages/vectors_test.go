package openaiimages_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaitest"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/protocoltest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	t.Parallel()
	predicate := func(holds func(jsonx.Value) bool) func(*testvec.Case) {
		return func(c *testvec.Case) { c.Check(holds(c.Arg(0)), nil) }
	}
	testvec.RunWith(t, testvec.Options{Markers: protocoltest.Markers, Parallel: true}, testvec.Handlers{
		"isOpenAIImagesPartialImageEvent": predicate(openaiimages.IsPartialImageEvent),
		"isOpenAIImagesCompletedEvent":    predicate(openaiimages.IsCompletedEvent),
		"isOpenAIImagesErrorEvent":        predicate(openaiimages.IsErrorEvent),
		"decodeOpenAIImagesStream": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			frames, pulled := openaitest.Counted(protocoltest.ResultSource(s, 0, protocoltest.Frame))
			items := openaiimages.DecodeStream(s.Context, frames)
			c.Check(protocoltest.CollectResults(s, items, openaitest.Item, protocoltest.StreamErrorValue), nil)
			openaitest.CheckPulled(s, pulled)
		},
		"createOpenAIImagesEventAccumulator": func(c *testvec.Case) {
			accumulator := openaiimages.NewEventAccumulator()
			for _, event := range testvec.Arg[*jsonx.Array](c, 0).All() {
				accumulator.Accept(openaitest.Object(event))
			}
			c.Check(accumulator.Result(), nil)
		},
		"collectOpenAIImagesProtocolEventsToResult": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			frames, pulled := openaitest.Counted(protocoltest.Source(s, 0, protocoltest.ProtocolFrame))
			result, err := openaiimages.CollectResult(frames)
			c.Check(result, protocoltest.Describe(err))
			openaitest.CheckPulled(s, pulled)
		},
		"openaiImagesProtocolFrameToSSEFrame": func(c *testvec.Case) {
			frame, ok := openaiimages.FrameToSSE(protocoltest.ProtocolFrame(c.Arg(0)))
			openaitest.CheckFrame(c, frame, ok)
		},
		"serializeOpenAIImagesEditsJsonPayload": func(c *testvec.Case) {
			request, before := editsRequest(c)
			c.Check(openaiimages.EditsJSON(request, testvec.Arg[string](c, 1)), nil)
			checkUnchanged(c, request, before)
		},
		"serializeOpenAIImagesEditsRequest": func(c *testvec.Case) {
			request, before := editsRequest(c)
			body := openaiimages.EditsBody(request, testvec.Arg[string](c, 1))
			checkUnchanged(c, request, before)
			if name, _ := c.Raw.String("name"); name == "undefined parameter forces JSON" {
				// A jsonx.Object cannot have such a member, so the form suffices.
				if body.Kind != common.BodyMultipart || request.Parameters.Len() != 0 {
					c.Errorf("got %v for %d parameters", body.Kind, request.Parameters.Len())
				}
				return
			}
			c.Check(openaitest.Body(body), nil)
		},
	})
}

func editsRequest(c *testvec.Case) (request *openaiimages.EditsRequest, parameters string) {
	raw := openaitest.Object(c.Arg(0))
	request = &openaiimages.EditsRequest{Parameters: openaitest.Object(raw.Field("parameters"))}
	images, _ := raw.Array("images")
	for _, image := range images.All() {
		request.Images = append(request.Images, editsSource(image))
	}
	if mask, ok := raw.Get("mask"); ok {
		source := editsSource(mask)
		request.Mask = &source
	}
	return request, common.JSONText(request.Parameters)
}

func checkUnchanged(c *testvec.Case, request *openaiimages.EditsRequest, parameters string) {
	c.Helper()
	if common.JSONText(request.Parameters) != parameters {
		c.Error("the parameters were modified")
	}
}

func editsSource(value any) openaiimages.EditsSource {
	raw := openaitest.Object(value)
	kind, _ := raw.String("type")
	source := openaiimages.EditsSource{
		Kind: openaiimages.EditsSourceKind(kind), Reference: openaitest.Object(raw.Field("reference")),
	}
	if file, ok := raw.Get("file"); ok {
		source.File = openaitest.File(file)
	}
	return source
}

func TestMixedEditsSkipInlineDecode(t *testing.T) {
	inline := openaiimages.EditsSource{Kind: openaiimages.EditsInline, Reference: jsonx.NewObject(jsonx.M("image_url", "data:image/png;base64,YQ=="))}
	ref := openaiimages.EditsSource{Kind: openaiimages.EditsReference, Reference: jsonx.NewObject(jsonx.M("file_id", "f"))}
	allocations := func(images ...openaiimages.EditsSource) float64 {
		req := &openaiimages.EditsRequest{Images: images}
		return testing.AllocsPerRun(10, func() {
			if openaiimages.EditsBody(req, "m").Kind != common.BodyJSON {
				t.Fatal("expected JSON")
			}
		})
	}
	if first, last := allocations(ref, inline), allocations(inline, ref); last > first {
		t.Fatalf("reference first: %v allocations, last: %v", first, last)
	}
}
