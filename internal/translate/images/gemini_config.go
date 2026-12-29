package images

import (
	"math"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

var geminiRatios = []struct {
	label string
	ratio float64
}{
	{"1:1", 1}, {"3:2", 3.0 / 2}, {"2:3", 2.0 / 3}, {"4:3", 4.0 / 3}, {"3:4", 3.0 / 4},
	{"5:4", 5.0 / 4}, {"4:5", 4.0 / 5}, {"16:9", 16.0 / 9}, {"9:16", 9.0 / 16}, {"21:9", 21.0 / 9},
}

func closestRatio(d Dimensions) string {
	best := geminiRatios[0].label
	distance := math.Inf(1)
	for _, candidate := range geminiRatios {
		delta := math.Abs(math.Log((d.Width / d.Height) / candidate.ratio))
		if delta < distance {
			best, distance = candidate.label, delta
		}
	}
	return best
}

var namedRatios = map[string]string{
	"ONE_BY_ONE": "1:1", "NINE_BY_SIXTEEN": "9:16", "TWO_BY_THREE": "2:3", "SIXTEEN_BY_NINE": "16:9",
	"THREE_BY_TWO": "3:2", "TWENTY_ONE_BY_NINE": "21:9", "THREE_BY_FOUR": "3:4", "ONE_BY_EIGHT": "1:8",
	"FOUR_BY_THREE": "4:3", "EIGHT_BY_ONE": "8:1", "FOUR_BY_FIVE": "4:5", "ONE_BY_FOUR": "1:4",
	"FIVE_BY_FOUR": "5:4", "FOUR_BY_ONE": "4:1",
}

const configPath = "generationConfig.imageConfig."

func normalizeRatio(raw string) (*AspectRatio, error) {
	label := jsonx.Trim(raw)
	name := upper(label)
	if label == "" || name == "ASPECT_RATIO_UNSPECIFIED" {
		return nil, nil
	}
	const prefix = "ASPECT_RATIO_"
	if suffix, ok := strings.CutPrefix(name, prefix); ok {
		if named, ok := namedRatios[suffix]; ok {
			label = named
		} else if len(label) >= len(prefix) && strings.EqualFold(label[:len(prefix)], prefix) {
			// Numeric labels strip only an ASCII prefix on the original string.
			label = label[len(prefix):]
		}
	}
	label = strings.Replace(label, "_", ":", 1)
	d, ok := ParseAspectRatio(label)
	if !ok {
		return nil, inputError(configPath+"aspectRatio", "Unsupported generationConfig.imageConfig.aspectRatio '%s'.", raw)
	}
	return &AspectRatio{label, d}, nil
}

func configString(primary, secondary *jsonx.Object, key, message string) (string, bool, error) {
	v := primary.Field(key)
	if v == nil || v == jsonx.Undefined {
		v = secondary.Field(key)
	}
	switch v {
	case jsonx.Undefined:
		return "", false, nil
	case nil:
		return "", false, jsonx.TypeErrorf("Cannot read properties of null (reading 'trim')")
	}
	s, ok := v.(string)
	if !ok {
		return "", false, jsonx.TypeErrorf("%s", message)
	}
	return s, true, nil
}

func readSizing(r *Request, ic, rf *jsonx.Object) error {
	raw, _, err := configString(ic, rf, "imageSize", "imageSize.trim is not a function")
	if err != nil {
		return err
	}
	size, ok := sizeValue(raw)
	if !ok {
		switch upper(jsonx.Trim(raw)) {
		case "IMAGE_SIZE_UNSPECIFIED", "IMAGE_SIZE_FIVE_TWELVE", "IMAGE_SIZE_ONE_K", "IMAGE_SIZE_TWO_K", "IMAGE_SIZE_FOUR_K", "512", "512PX", "0.5K", "1K", "2K", "4K", "8K":
		default:
			return inputError(configPath+"imageSize", "Unsupported generationConfig.imageConfig.imageSize '%s'.", raw)
		}
	}
	r.Size = size
	ratio, _, err := configString(ic, rf, "aspectRatio", "rawRatio.trim is not a function")
	if err != nil {
		return err
	}
	r.AspectRatio, err = normalizeRatio(ratio)
	return err
}

func geminiBackground(v jsonx.Value) (string, error) {
	switch v {
	case jsonx.Undefined:
		return "", nil
	case nil:
		return "", jsonx.TypeErrorf("Cannot read properties of null (reading 'toUpperCase')")
	}
	s, ok := v.(string)
	if !ok {
		return "", jsonx.TypeErrorf("raw.toUpperCase is not a function")
	}
	switch upper(s) {
	case "BACKGROUND_UNSPECIFIED", "AUTO":
		return "auto", nil
	case "TRANSPARENT":
		return "transparent", nil
	case "OPAQUE":
		return "opaque", nil
	}
	return "", inputError(configPath+"background", "Unsupported generationConfig.imageConfig.background '%s'.", s)
}

func readOutputOptions(r *Request, ic, rf *jsonx.Object) error {
	const path = configPath + "imageOutputOptions."
	opts := object(ic, "imageOutputOptions")
	raw, present, err := configString(opts, rf, "mimeType", "header.charCodeAt is not a function")
	if err != nil {
		return err
	}
	if present {
		r.OutputFormat = MIMEToOutputFormat(raw)
		if r.OutputFormat == "" {
			switch name := lower(jsonx.Trim(raw)); name {
			case "image_png", "image_jpeg", "image_webp":
				r.OutputFormat = strings.TrimPrefix(name, "image_")
			default:
				return inputError(path+"mimeType", "Unsupported Gemini image output mimeType '%s'.", raw)
			}
		}
	}
	if v := opts.Field("compressionQuality"); v != jsonx.Undefined {
		n, ok := jsonx.ReadSafeInteger(v)
		if !ok || n < 0 || n > 100 {
			return inputError(path+"compressionQuality", path+"compressionQuality must be an integer between 0 and 100.")
		}
		quality := float64(n)
		r.OutputCompression = &quality
	}
	return nil
}

func readConfig(gc *jsonx.Object) (Request, error) {
	r := Request{N: 1, Operation: "generate"}
	ic := object(gc, "imageConfig")
	rf := object(object(gc, "responseFormat"), "image")
	if err := readSizing(&r, ic, rf); err != nil {
		return Request{}, err
	}
	bg, err := geminiBackground(ic.Field("background"))
	if err != nil {
		return Request{}, err
	}
	r.Background = bg
	if err := readOutputOptions(&r, ic, rf); err != nil {
		return Request{}, err
	}
	if v := gc.Field("candidateCount"); v != jsonx.Undefined {
		n, ok := jsonx.ReadSafeInteger(v)
		if !ok || n < 1 {
			return Request{}, inputError("generationConfig.candidateCount", "generationConfig.candidateCount must be a positive integer.")
		}
		r.N = n
	}
	return r, nil
}

func writeConfig(r Request) *jsonx.Object {
	gc := jsonx.NewObject(jsonx.M("responseModalities", jsonx.NewArray("IMAGE")))
	ic := jsonx.NewObject()
	if r.AspectRatio != nil {
		ic.Set("aspectRatio", r.AspectRatio.Label)
	} else if r.Size != nil && r.Size.Raw != "auto" {
		ic.Set("aspectRatio", closestRatio(r.Size.Dimensions))
	}
	putString(ic, "background", upper(r.Background))
	opts := jsonx.NewObject()
	if r.OutputFormat != "" {
		opts.Set("mimeType", OutputFormatToMIME(r.OutputFormat))
	}
	if r.OutputCompression != nil {
		opts.Set("compressionQuality", jsonx.Float(*r.OutputCompression))
	}
	if opts.Len() > 0 {
		ic.Set("imageOutputOptions", opts)
	}
	if ic.Len() > 0 {
		gc.Set("imageConfig", ic)
	}
	return gc
}
