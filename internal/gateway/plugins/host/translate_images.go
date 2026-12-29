package host

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/images"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func put(o *jsonx.Object, key, s string) {
	if s != "" {
		o.Set(key, s)
	}
}

func imageRequestValue(r images.Request) *jsonx.Object {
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

func geminiValue(p *images.ParsedGeminiRequest) *jsonx.Object {
	list := jsonx.NewArray()
	for _, img := range p.InputImages {
		list.Append(jsonx.NewObject(jsonx.M("mimeType", img.MIMEType), jsonx.M("data", img.Data)))
	}
	return jsonx.NewObject(jsonx.M("request", imageRequestValue(p.Request)), jsonx.M("promptSegments", jsonx.NewArray(p.PromptSegments...)), jsonx.M("inputImages", list))
}

func dimensions(o *jsonx.Object) images.Dimensions {
	w, _ := o.Number("width")
	h, _ := o.Number("height")
	return images.Dimensions{Width: w.Float64(), Height: h.Float64()}
}

func imageRequest(o *jsonx.Object) images.Request {
	r := images.Request{
		Operation: textField(o, "operation"), N: int64(integer(o.Field("n"))),
		HasMask:        o.Field("hasMask") == true,
		Background:     textField(o, "background"),
		OutputFormat:   textField(o, "outputFormat"),
		ResponseFormat: textField(o, "responseFormat"),
	}
	if n, ok := jsonx.ReadFinite(o.Field("outputCompression")); ok {
		r.OutputCompression = &n
	}
	if size := obj(o, "size"); size != nil {
		r.Size = &images.Size{Raw: textField(size, "raw"), Dimensions: dimensions(size)}
	} else if o.Field("size") == "auto" {
		r.Size = &images.Size{Raw: "auto"}
	}
	if ratio := obj(o, "aspectRatio"); ratio != nil {
		r.AspectRatio = &images.AspectRatio{Label: textField(ratio, "label"), Dimensions: dimensions(ratio)}
	}
	return r
}

func echo(o *jsonx.Object) images.Echo {
	e := images.Echo{Background: textField(o, "background"), OutputFormat: textField(o, "outputFormat"), Size: textField(o, "size")}
	if q, ok := o.String("quality"); ok {
		e.Quality = &q
	}
	return e
}

func parsed(o *jsonx.Object) *images.ParsedOpenAIRequest {
	return &images.ParsedOpenAIRequest{Request: imageRequest(obj(o, "request")), Prompt: textField(o, "prompt"), Stream: o.Field("stream") == true, Echo: echo(obj(o, "echo"))}
}

func inlineImages(a *jsonx.Array) []images.InlineImage {
	var result []images.InlineImage
	for _, v := range a.All() {
		x := v.(*jsonx.Object)
		result = append(result, images.InlineImage{MIMEType: textField(x, "mimeType"), Data: x.Field("data")})
	}
	return result
}

func source(o *jsonx.Object) openaiimages.EditsSource {
	s := openaiimages.EditsSource{Kind: openaiimages.EditsSourceKind(textField(o, "type")), Reference: obj(o, "reference")}
	if f := obj(o, "file"); f != nil {
		s.File = uploadedFile(f)
	}
	return s
}

func edits(o *jsonx.Object) *openaiimages.EditsRequest {
	e := &openaiimages.EditsRequest{Parameters: obj(o, "parameters")}
	for _, v := range array(o, "images").All() {
		e.Images = append(e.Images, source(v.(*jsonx.Object)))
	}
	if m := obj(o, "mask"); m != nil {
		s := source(m)
		e.Mask = &s
	}
	return e
}

func openAIValue(p *images.ParsedOpenAIRequest) *jsonx.Object {
	e := jsonx.NewObject()
	put(e, "background", p.Echo.Background)
	put(e, "outputFormat", p.Echo.OutputFormat)
	put(e, "size", p.Echo.Size)
	if p.Echo.Quality != nil {
		e.Set("quality", *p.Echo.Quality)
	}
	return jsonx.NewObject(jsonx.M("request", imageRequestValue(p.Request)), jsonx.M("prompt", p.Prompt), jsonx.M("stream", p.Stream), jsonx.M("echo", e))
}

func uploadedFile(o *jsonx.Object) *common.UploadedFile {
	f := &common.UploadedFile{Name: textField(o, "name"), MediaType: textField(o, "mediaType")}
	if text, ok := o.Field("lazyBase64").(jsonx.LazyText); ok {
		f.Lazy = &common.LazyFileContent{Base64: text, ByteLength: int64(integer(o.Field("byteLength")))}
	} else {
		f.Bytes, _ = o.Field("bytes").([]byte)
	}
	return f
}
func fileValue(f *common.UploadedFile) *jsonx.Object {
	o := object("name", f.Name, "mediaType", f.MediaType)
	if f.Lazy != nil {
		o.Set("lazyBase64", f.Lazy.Base64)
		o.Set("byteLength", jsonx.Int(f.Lazy.ByteLength))
	} else {
		o.Set("bytes", f.Bytes)
	}
	return o
}
func serializeEdits(_ context.Context, a []any) (any, error) {
	body := openaiimages.EditsBody(edits(asObject(a[0])), str(a[1]))
	if body.Kind == common.BodyJSON {
		return object("kind", "json", "value", body.Value), nil
	}
	parts := jsonx.NewArray()
	for _, part := range body.Parts {
		var value any = part.Value
		if part.File != nil {
			value = fileValue(part.File)
		}
		parts.Append(object("name", part.Name, "value", value))
	}
	return object("kind", "multipart", "parts", parts), nil
}
func inputError(e *shared.InputError) *jsonx.Object {
	o := object("type", "input-error", "message", e.Message)
	set(o, "param", e.Param)
	set(o, "code", e.Code)
	return o
}
func imageResult[T any](r images.Result[T], err error, encode func(T) any) (any, error) {
	if err != nil {
		return nil, err
	}
	if r.Failure != nil {
		return inputError(r.Failure), nil
	}
	return encode(r.Value), nil
}
func imageTrip(t *images.Trip[*jsonx.Object]) any { return tripValue(t.Target, t.Error, t.Events) }
func imageBindings() *jsonx.Object {
	return object(
		"openAIImagesResultToProtocolFrames", callback(func(_ context.Context, a []any) (any, error) {
			frames, err := images.OpenAIImagesResultToProtocolFrames(asObject(a[0]), str(a[1]))
			if frames == nil || err != nil {
				return nil, err
			}
			out := jsonx.NewArray()
			for _, f := range frames {
				out.Append(frameValue(f))
			}
			return out, nil
		}),
		"parseGeminiGenerateContentImageRequest", callback(func(_ context.Context, a []any) (any, error) {
			r, err := images.ParseGeminiRequest(a[0])
			return imageResult(r, err, func(p *images.ParsedGeminiRequest) any { return object("type", "ok", "value", geminiValue(p)) })
		}),
		"parseOpenAIImagesEditsForGeminiGenerateContent", callback(func(_ context.Context, a []any) (any, error) {
			r, err := images.ParseOpenAIEditsForGemini(edits(asObject(a[0])))
			return imageResult(r, err, func(p *images.ParsedOpenAIRequest) any { return object("type", "ok", "value", openAIValue(p)) })
		}),
		"routeOpenAIImagesGenerationsViaGeminiGenerateContent", callback(func(_ context.Context, a []any) (any, error) {
			var options images.RouteOptions
			if len(a) > 1 {
				options.Created = intField(asObject(a[1]), "created")
			}
			r, err := images.RouteOpenAIGenerationsViaGemini(asObject(a[0]), options)
			return imageResult(r, err, imageTrip)
		}),
		"routeOpenAIImagesEditsViaGeminiGenerateContent", callback(func(_ context.Context, a []any) (any, error) {
			var options images.RouteOptions
			if len(a) > 2 {
				options.Created = intField(asObject(a[2]), "created")
			}
			r, err := images.RouteOpenAIEditsViaGemini(parsed(asObject(a[0])), inlineImages(asArray(a[1])), options)
			return imageResult(r, err, imageTrip)
		}),
		"routeCanonicalImageViaOpenAIImagesGenerations", callback(func(_ context.Context, a []any) (any, error) {
			return imageTrip(images.RouteViaOpenAIGenerations(imageRequest(asObject(a[0])), str(a[1]), textField(asObject(a[2]), "modelVersion"))), nil
		}),
		"routeCanonicalImageViaOpenAIImagesEdits", callback(func(_ context.Context, a []any) (any, error) {
			var files []*common.UploadedFile
			for _, v := range asArray(a[2]).All() {
				files = append(files, uploadedFile(asObject(v)))
			}
			t := images.RouteViaOpenAIEdits(imageRequest(asObject(a[0])), str(a[1]), files, textField(asObject(a[3]), "modelVersion"))
			list := jsonx.NewArray()
			for _, v := range t.Target.Images {
				list.Append(object("type", string(v.Kind), "file", fileValue(v.File)))
			}
			return tripValue(object("images", list, "parameters", t.Target.Parameters), t.Error, t.Events), nil
		}))
}
