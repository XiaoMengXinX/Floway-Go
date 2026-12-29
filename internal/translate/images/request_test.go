package images_test

import (
	"errors"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/images"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

type object = jsonx.Object

func str(o *object, key string) string         { s, _ := o.String(key); return s }
func obj(o *object, key string) *object        { v, _ := o.Object(key); return v }
func array(o *object, key string) *jsonx.Array { v, _ := o.Array(key); return v }
func integer(o *object, key string) *int64 {
	if n, ok := jsonx.ReadSafeInteger(o.Field(key)); ok {
		return &n
	}
	return nil
}

func put(o *object, key, s string) {
	if s != "" {
		o.Set(key, s)
	}
}

func failure(e *shared.InputError) *object {
	return jsonx.NewObject(jsonx.M("type", "input-error"), jsonx.M("message", e.Message), jsonx.M("param", *e.Param))
}

func checkError(c *testvec.Case, err error) {
	var input *shared.InputError
	if errors.As(err, &input) {
		err = testvec.WithErrorFields(err, jsonx.M("failure", failure(input)))
	}
	c.Check(nil, err)
}

func dimensions(o *object) images.Dimensions {
	w, _ := o.Number("width")
	h, _ := o.Number("height")
	return images.Dimensions{Width: w.Float64(), Height: h.Float64()}
}

func request(o *object) images.Request {
	r := images.Request{
		Operation: str(o, "operation"), N: *integer(o, "n"),
		HasMask:        o.Field("hasMask") == true,
		Background:     str(o, "background"),
		OutputFormat:   str(o, "outputFormat"),
		ResponseFormat: str(o, "responseFormat"),
	}
	if n, ok := jsonx.ReadFinite(o.Field("outputCompression")); ok {
		r.OutputCompression = &n
	}
	if size := obj(o, "size"); size != nil {
		r.Size = &images.Size{Raw: str(size, "raw"), Dimensions: dimensions(size)}
	} else if o.Field("size") == "auto" {
		r.Size = &images.Size{Raw: "auto"}
	}
	if ratio := obj(o, "aspectRatio"); ratio != nil {
		r.AspectRatio = &images.AspectRatio{Label: str(ratio, "label"), Dimensions: dimensions(ratio)}
	}
	return r
}

func echo(o *object) images.Echo {
	e := images.Echo{Background: str(o, "background"), OutputFormat: str(o, "outputFormat"), Size: str(o, "size")}
	if q, ok := o.String("quality"); ok {
		e.Quality = &q
	}
	return e
}

func parsed(o *object) *images.ParsedOpenAIRequest {
	return &images.ParsedOpenAIRequest{Request: request(obj(o, "request")), Prompt: str(o, "prompt"), Stream: o.Field("stream") == true, Echo: echo(obj(o, "echo"))}
}

func options(c *testvec.Case, i int) images.RouteOptions {
	var o *object
	if len(c.Args()) > i {
		o = testvec.Arg[*object](c, i)
	}
	return images.RouteOptions{Created: integer(o, "created"), Now: func() time.Time { return time.UnixMilli(1700000000999) }}
}

func inlineImages(a *jsonx.Array) []images.InlineImage {
	var result []images.InlineImage
	for _, v := range a.All() {
		x := v.(*object)
		result = append(result, images.InlineImage{MIMEType: str(x, "mimeType"), Data: x.Field("data")})
	}
	return result
}

func uploads(a *jsonx.Array) []*common.UploadedFile {
	var result []*common.UploadedFile
	for _, v := range a.All() {
		x := v.(*object)
		result = append(result, &common.UploadedFile{Name: str(x, "name"), MediaType: str(x, "mediaType"), Bytes: x.Field("bytes").([]byte)})
	}
	return result
}

func source(o *object) openaiimages.EditsSource {
	s := openaiimages.EditsSource{Kind: openaiimages.EditsSourceKind(str(o, "type")), Reference: obj(o, "reference")}
	if f := obj(o, "file"); f != nil {
		s.File = uploads(jsonx.NewArray(f))[0]
	}
	return s
}

func edits(o *object) *openaiimages.EditsRequest {
	e := &openaiimages.EditsRequest{Parameters: obj(o, "parameters")}
	for _, v := range array(o, "images").All() {
		e.Images = append(e.Images, source(v.(*object)))
	}
	if m := obj(o, "mask"); m != nil {
		s := source(m)
		e.Mask = &s
	}
	return e
}

func editsValue(e *openaiimages.EditsRequest) *object {
	list := jsonx.NewArray()
	for _, s := range e.Images {
		f := s.File
		file := jsonx.NewObject(jsonx.M("name", f.Name), jsonx.M("mediaType", f.MediaType), jsonx.M("bytes", f.Bytes))
		list.Append(jsonx.NewObject(jsonx.M("type", string(s.Kind)), jsonx.M("file", file)))
	}
	return jsonx.NewObject(jsonx.M("images", list), jsonx.M("parameters", e.Parameters))
}

func dimensionsValue(d images.Dimensions, ok bool) any {
	if !ok {
		return nil
	}
	return jsonx.NewObject(jsonx.M("width", jsonx.Float(d.Width)), jsonx.M("height", jsonx.Float(d.Height)))
}

func requestValue(r images.Request) *object {
	o := jsonx.NewObject(jsonx.M("operation", r.Operation))
	if r.HasMask {
		o.Set("hasMask", true)
	}
	o.Set("n", jsonx.Int(r.N))
	if s := r.Size; s != nil {
		if s.Raw == "auto" {
			o.Set("size", "auto")
		} else {
			o.Set("size", jsonx.NewObject(jsonx.M("raw", s.Raw), jsonx.M("width", jsonx.Float(s.Width)), jsonx.M("height", jsonx.Float(s.Height))))
		}
	}
	if a := r.AspectRatio; a != nil {
		o.Set("aspectRatio", jsonx.NewObject(jsonx.M("label", a.Label), jsonx.M("width", jsonx.Float(a.Width)), jsonx.M("height", jsonx.Float(a.Height))))
	}
	put(o, "background", r.Background)
	put(o, "outputFormat", r.OutputFormat)
	if r.OutputCompression != nil {
		o.Set("outputCompression", jsonx.Float(*r.OutputCompression))
	}
	put(o, "responseFormat", r.ResponseFormat)
	return o
}

func openAIValue(p *images.ParsedOpenAIRequest) *object {
	e := jsonx.NewObject()
	put(e, "background", p.Echo.Background)
	put(e, "outputFormat", p.Echo.OutputFormat)
	put(e, "size", p.Echo.Size)
	if p.Echo.Quality != nil {
		e.Set("quality", *p.Echo.Quality)
	}
	return jsonx.NewObject(jsonx.M("request", requestValue(p.Request)), jsonx.M("prompt", p.Prompt), jsonx.M("stream", p.Stream), jsonx.M("echo", e))
}

func geminiValue(p *images.ParsedGeminiRequest) *object {
	list := jsonx.NewArray()
	for _, img := range p.InputImages {
		list.Append(jsonx.NewObject(jsonx.M("mimeType", img.MIMEType), jsonx.M("data", img.Data)))
	}
	return jsonx.NewObject(jsonx.M("request", requestValue(p.Request)), jsonx.M("promptSegments", jsonx.NewArray(p.PromptSegments...)), jsonx.M("inputImages", list))
}
