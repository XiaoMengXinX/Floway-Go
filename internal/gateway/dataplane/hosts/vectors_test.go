package hosts

import (
	"net/http"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestVectors(t *testing.T) {
	testvec.RunWith(t, testvec.Options{Parallel: true}, testvec.Handlers{"http": httpVector, "multipart": multipartVector})
}

func vectorParts(parts []protocol.HTTPMultipartPart) *jsonx.Array {
	out := jsonx.NewArray()
	for _, part := range parts {
		p := jsonx.NewObject(jsonx.M("name", part.Name))
		if part.ContentType != nil {
			p.Set("contentType", *part.ContentType)
		}
		if f := part.File; f != nil {
			p.Set("value", jsonx.NewObject(jsonx.M("name", f.Name), jsonx.M("mediaType", f.MediaType), jsonx.M("bytes", f.Bytes)))
		} else {
			p.Set("value", part.Value)
		}
		out.Append(p)
	}
	return out
}

func multipartVector(c *testvec.Case) {
	result := ParseMultipartZeroCopy(c.Arg(0).([]byte), c.Arg(1).(string))
	out := jsonx.NewObject(jsonx.M("kind", result.Kind))
	if result.Kind == "ok" {
		out.Set("parts", vectorParts(result.Parts))
	}
	c.Check(out, nil)
}

func vectorJSON(v jsonx.Value) jsonx.Value {
	switch x := v.(type) {
	case jsonx.Number:
		if x.IsRaw() {
			return jsonx.NewObject(jsonx.M("rawJSON", x.String()))
		}
	case *jsonx.Object:
		out := jsonx.NewObject()
		for k, v := range x.All() {
			out.Set(k, vectorJSON(v))
		}
		return out
	case *jsonx.Array:
		out := jsonx.NewArray()
		for _, v := range x.All() {
			out.Append(vectorJSON(v))
		}
		return out
	}
	return v
}

func vectorPairs(h http.Header) *jsonx.Array {
	out := jsonx.NewArray()
	for _, p := range WebHeaderPairs(h) {
		out.Append(jsonx.NewArray(p.Name, p.Value))
	}
	return out
}

func httpVector(c *testvec.Case) {
	switch c.Raw.Field("symbol") {
	case "parseHttpRequestBody":
		data, _ := c.Arg(0).([]byte)
		contentType, _ := c.Arg(1).(string)
		body := ParseHTTPRequestBody(data, contentType)
		out := jsonx.NewObject(jsonx.M("kind", string(body.Kind)))
		switch body.Kind {
		case protocol.BodyText:
			out.Set("text", body.Text)
		case protocol.BodyJSON:
			out.Set("value", vectorJSON(body.Value))
		case protocol.BodyMultipart:
			out.Set("parts", vectorParts(body.Parts))
		}
		c.Check(out, nil)
	case "stripFlowayAuthHeaders":
		var h pipeline.Headers
		for _, v := range c.Arg(0).(*jsonx.Array).All() {
			p := v.(*jsonx.Array)
			h = append(h, pipeline.Plain(p.At(0).(string), p.At(1).(string)))
		}
		c.Check(StripFlowayAuthHeaders(h).PlainEntries())
	case "webHeaderPairs":
		c.Check(vectorPairs(http.Header{"B": {"2"}, "A": {"1"}}), nil)
	case "renderBufferedInboundHttpResponse":
		renderVector(c)
	default:
		c.Fatal("unexpected HTTP symbol")
	}
}

func renderVector(c *testvec.Case) {
	var v common.HTTPResponseValue
	switch c.Raw.Field("name") {
	case "json 200", "json 204 no body allowed":
		v.Head.Status = 204
		if c.Raw.Field("name") == "json 200" {
			v.Head.Status = 200
			v.Head.Headers = pipeline.Headers{pipeline.Plain("Content-Type", "application/json")}
		}
		v.Body = protocol.BufferedHTTPBody{Kind: protocol.BodyJSON, Value: jsonx.NewObject(jsonx.M("a", jsonx.Int(1)))}
	case "text 101":
		v.Head.Status = 101
		v.Body = protocol.BufferedHTTPBody{Kind: protocol.BodyText, Text: "x"}
	case "none 304":
		v.Head.Status = 304
		v.Body.Kind = protocol.BodyNone
	case "bytes 400":
		v.Head = core.ResponseHead{Status: 400, Headers: pipeline.Headers{pipeline.Plain("X-A", "b")}}
		v.Body = protocol.BufferedHTTPBody{Kind: protocol.BodyBytes, Bytes: []byte{1, 2}}
	case "sse throws":
		v.Head.Status = 200
		v.Stream = new(pipeline.Stream[protocol.SSEFrame])
	default:
		c.Fatal("unexpected renderer fixture")
	}
	res, err := RenderBufferedInboundHTTPResponse(pipeline.NewRecord(common.InboundHTTPResponseKey.Of(v)))
	if err != nil {
		name := "Error"
		if named, ok := err.(interface{ ErrorName() string }); ok {
			name = named.ErrorName()
		}
		c.Check(jsonx.NewObject(jsonx.M("error", jsonx.NewObject(jsonx.M("name", name), jsonx.M("message", err.Error())))), nil)
		return
	}
	c.Check(jsonx.NewObject(jsonx.M("status", jsonx.Int(int64(res.Status))), jsonx.M("headers", vectorPairs(res.Header)), jsonx.M("body", string(res.Body))), nil)
}
