package images

import (
	"regexp"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
)

type params struct {
	body *jsonx.Object
	form bool
	err  error
}

func (p *params) optionalString(key string) string {
	v := p.body.Field(key)
	if p.err != nil || v == jsonx.Undefined {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		p.err = inputError(key, "%s must be a string.", key)
	}
	return s
}

var formInteger = regexp.MustCompile(`^-?\d+$`)

func (p *params) integer(key string) *float64 {
	v := p.body.Field(key)
	if v == jsonx.Undefined || p.err != nil {
		return nil
	}
	if s, ok := v.(string); p.form && ok {
		s = jsonx.Trim(s)
		if formInteger.MatchString(s) {
			n, _ := strconv.ParseFloat(s, 64)
			if _, ok := jsonx.Float(n).SafeInteger(); ok {
				return &n
			}
		}
	}
	n, ok := jsonx.ReadSafeInteger(v)
	if !ok {
		p.err = inputError(key, "%s must be an integer.", key)
		return nil
	}
	value := float64(n)
	return &value
}

func (p *params) boolean(key string) bool {
	v := p.body.Field(key)
	if v == jsonx.Undefined || p.err != nil {
		return false
	}
	if b, ok := v.(bool); ok {
		return b
	}
	if s, ok := v.(string); p.form && ok {
		switch lower(jsonx.Trim(s)) {
		case "true":
			return true
		case "false":
			return false
		}
	}
	p.err = inputError(key, "%s must be a boolean.", key)
	return false
}

func (p *params) background() string {
	raw := p.optionalString("background")
	if p.err != nil || p.body.Field("background") == jsonx.Undefined {
		return ""
	}
	switch name := lower(jsonx.Trim(raw)); name {
	case "auto", "transparent", "opaque":
		return name
	}
	p.err = inputError("background", "Unsupported background '%s'. Expected 'auto', 'transparent', or 'opaque'.", raw)
	return ""
}

func (p *params) outputFormat() string {
	raw := p.optionalString("output_format")
	if p.err != nil || p.body.Field("output_format") == jsonx.Undefined {
		return ""
	}
	if format := MIMEToOutputFormat(raw); format != "" {
		return format
	}
	switch name := lower(jsonx.Trim(raw)); name {
	case "png", "webp", "jpeg":
		return name
	case "jpg":
		return "jpeg"
	}
	p.err = inputError("output_format", "Unsupported output_format '%s'. Expected 'png', 'jpeg', or 'webp'.", raw)
	return ""
}

func readOpenAIParams(operation string, body *jsonx.Object, mask bool) (*ParsedOpenAIRequest, error) {
	p := params{body: body, form: operation == "edit"}
	prompt := jsonx.Trim(p.optionalString("prompt"))
	if p.err != nil {
		return nil, p.err
	}
	if prompt == "" {
		return nil, inputError("prompt", "prompt must be a non-empty string.")
	}
	req := Request{Operation: operation, HasMask: mask, N: 1}
	if n := p.integer("n"); n != nil {
		if *n < 1 {
			return nil, inputError("n", "n must be a positive integer.")
		}
		req.N = int64(*n)
	}
	if raw := p.optionalString("response_format"); p.err == nil && body.Field("response_format") != jsonx.Undefined {
		req.ResponseFormat = lower(jsonx.Trim(raw))
		if req.ResponseFormat != "b64_json" && req.ResponseFormat != "url" {
			return nil, inputError("response_format", "Unsupported response_format '%s'.", raw)
		}
	}
	stream := p.boolean("stream")
	raw := p.optionalString("size")
	if p.err != nil {
		return nil, p.err
	}
	size, ok := sizeValue(raw)
	if !ok {
		return nil, inputError("size", "Unsupported image size '%s'. Expected 'auto' or '<width>x<height>'.", raw)
	}
	req.Size = size
	req.Background = p.background()
	req.OutputFormat = p.outputFormat()
	req.OutputCompression = p.integer("output_compression")
	if n := req.OutputCompression; n != nil && (*n < 0 || *n > 100) {
		return nil, inputError("output_compression", "output_compression must be an integer between 0 and 100.")
	}
	quality := jsonx.Trim(p.optionalString("quality"))
	if p.err != nil {
		return nil, p.err
	}
	echo := Echo{OutputFormat: req.OutputFormat}
	if req.Background != "auto" {
		echo.Background = req.Background
	}
	if size != nil && size.Raw != "auto" {
		echo.Size = size.Raw
	}
	if body.Field("quality") != jsonx.Undefined && lower(quality) != "auto" {
		echo.Quality = &quality
	}
	return &ParsedOpenAIRequest{Request: req, Prompt: prompt, Stream: stream, Echo: echo}, nil
}

func ReadOpenAIGenerationsRequest(body *jsonx.Object) (*ParsedOpenAIRequest, error) {
	return readOpenAIParams("generate", body, false)
}

func ReadOpenAIEditsRequest(body *openaiimages.EditsRequest) (*ParsedOpenAIRequest, error) {
	if len(body.Images) == 0 {
		return nil, inputError("image", "Image edits require at least one input image.")
	}
	return readOpenAIParams("edit", body.Parameters, body.Mask != nil)
}

func standardSize(d Dimensions) string {
	if d.Width == d.Height {
		return "1024x1024"
	}
	if d.Width > d.Height {
		return "1536x1024"
	}
	return "1024x1536"
}

func openAISize(r Request) string {
	if r.Size != nil {
		switch r.Size.Raw {
		case "auto", "1024x1024", "1536x1024", "1024x1536":
			return r.Size.Raw
		}
		return standardSize(r.Size.Dimensions)
	}
	if r.AspectRatio != nil {
		return standardSize(r.AspectRatio.Dimensions)
	}
	return ""
}

func WriteOpenAIGenerationsPayload(r Request, prompt string) *jsonx.Object {
	o := jsonx.NewObject(jsonx.M("prompt", prompt), jsonx.M("n", jsonx.Int(r.N)))
	putString(o, "size", openAISize(r))
	putString(o, "background", r.Background)
	putString(o, "output_format", r.OutputFormat)
	if r.OutputCompression != nil && (r.OutputFormat == "jpeg" || r.OutputFormat == "webp") {
		o.Set("output_compression", jsonx.Float(*r.OutputCompression))
	}
	return o
}

func WriteOpenAIEditsRequest(r Request, prompt string, files []*common.UploadedFile) *openaiimages.EditsRequest {
	out := &openaiimages.EditsRequest{Parameters: WriteOpenAIGenerationsPayload(r, prompt)}
	for _, f := range files {
		out.Images = append(out.Images, openaiimages.EditsSource{Kind: openaiimages.EditsUpload, File: f})
	}
	return out
}
