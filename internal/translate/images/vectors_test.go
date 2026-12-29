package images_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/images"
)

func checkResult[T any](c *testvec.Case, r images.Result[T], err error, encode func(T) *object) {
	c.Helper()
	if err != nil {
		c.Check(nil, err)
		return
	}
	if r.Failure != nil {
		c.Check(failure(r.Failure), nil)
		return
	}
	c.Check(jsonx.NewObject(jsonx.M("type", "ok"), jsonx.M("value", encode(r.Value))), nil)
}

func checkRoute(c *testvec.Case, r images.Result[*images.Trip[*object]], err error) {
	c.Helper()
	if err != nil {
		c.Check(nil, err)
		return
	}
	if r.Failure != nil {
		c.Check(failure(r.Failure), nil)
		return
	}
	checkTrip(c, r.Value, r.Value.Target)
}

func TestVectors(t *testing.T) {
	t.Parallel()
	testvec.RunWith(t, testvec.Options{Parallel: true}, testvec.Handlers{
		"outputFormatToMime": func(c *testvec.Case) {
			s, _ := c.Arg(0).(string)
			c.Check(images.OutputFormatToMIME(s), nil)
		},
		"mimeToOutputFormat": func(c *testvec.Case) {
			s, _ := c.Arg(0).(string)
			result := images.MIMEToOutputFormat(s)
			if result == "" {
				c.Check(jsonx.Undefined, nil)
			} else {
				c.Check(result, nil)
			}
		},
		"parsePixelDimensions": func(c *testvec.Case) {
			c.Check(dimensionsValue(images.ParsePixelDimensions(testvec.Arg[string](c, 0))), nil)
		},
		"parseAspectRatio": func(c *testvec.Case) {
			c.Check(dimensionsValue(images.ParseAspectRatio(testvec.Arg[string](c, 0))), nil)
		},
		"parseGeminiGenerateContentImageRequest": func(c *testvec.Case) {
			r, err := images.ParseGeminiRequest(c.Arg(0))
			checkResult(c, r, err, geminiValue)
		},
		"parseOpenAIImagesEditsForGeminiGenerateContent": func(c *testvec.Case) {
			r, err := images.ParseOpenAIEditsForGemini(edits(testvec.Arg[*object](c, 0)))
			checkResult(c, r, err, openAIValue)
		},
		"readOpenAIImagesGenerationsRequest": func(c *testvec.Case) {
			r, err := images.ReadOpenAIGenerationsRequest(testvec.Arg[*object](c, 0))
			if err != nil {
				checkError(c, err)
				return
			}
			c.Check(openAIValue(r), nil)
		},
		"writeGeminiGenerateContentImagePayload": func(c *testvec.Case) {
			result, err := images.WriteGeminiPayload(request(testvec.Arg[*object](c, 0)), testvec.Arg[string](c, 1), inlineImages(testvec.Arg[*jsonx.Array](c, 2)))
			if err != nil {
				checkError(c, err)
				return
			}
			c.Check(result, nil)
		},
		"openAIImagesResultToProtocolFrames": func(c *testvec.Case) {
			frames, err := images.OpenAIImagesResultToProtocolFrames(testvec.Arg[*object](c, 0), testvec.Arg[string](c, 1))
			if err != nil || frames == nil {
				c.Check(nil, err)
				return
			}
			result := jsonx.NewArray()
			for _, f := range frames {
				result.Append(frameValue(f))
			}
			// The scalar response vectors represent the JSON wire form.
			c.Check(jsonx.Parse(common.JSONText(result)))
		},
		"readOpenAIImagesEvents":               func(c *testvec.Case) { readEvents(c, images.ReadOpenAIEvents) },
		"readGeminiGenerateContentImageEvents": func(c *testvec.Case) { readEvents(c, images.ReadGeminiEvents) },
		"writeOpenAIImagesEvents": func(c *testvec.Case) {
			o := testvec.Arg[*object](c, 1)
			opts := images.OpenAIEventOptions{RouteOptions: options(c, 1), Operation: str(o, "operation"), Echo: echo(obj(o, "echo"))}
			writeEvents(c, func(records images.Records) images.Frames { return images.WriteOpenAIEvents(records, opts) })
		},
		"writeGeminiGenerateContentImageEvents": func(c *testvec.Case) {
			model := str(testvec.Arg[*object](c, 1), "modelVersion")
			writeEvents(c, func(records images.Records) images.Frames { return images.WriteGeminiEvents(records, model) })
		},
		"routeOpenAIImagesGenerationsViaGeminiGenerateContent": func(c *testvec.Case) {
			r, err := images.RouteOpenAIGenerationsViaGemini(testvec.Arg[*object](c, 0), options(c, 1))
			checkRoute(c, r, err)
		},
		"routeOpenAIImagesEditsViaGeminiGenerateContent": func(c *testvec.Case) {
			r, err := images.RouteOpenAIEditsViaGemini(parsed(testvec.Arg[*object](c, 0)), inlineImages(testvec.Arg[*jsonx.Array](c, 1)), options(c, 2))
			checkRoute(c, r, err)
		},
		"routeCanonicalImageViaOpenAIImagesGenerations": func(c *testvec.Case) {
			trip := images.RouteViaOpenAIGenerations(request(testvec.Arg[*object](c, 0)), testvec.Arg[string](c, 1), str(testvec.Arg[*object](c, 2), "modelVersion"))
			checkTrip(c, trip, trip.Target)
		},
		"routeCanonicalImageViaOpenAIImagesEdits": func(c *testvec.Case) {
			trip := images.RouteViaOpenAIEdits(request(testvec.Arg[*object](c, 0)), testvec.Arg[string](c, 1), uploads(testvec.Arg[*jsonx.Array](c, 2)), str(testvec.Arg[*object](c, 3), "modelVersion"))
			checkTrip(c, trip, editsValue(trip.Target))
		},
	})
}
