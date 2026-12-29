// Package images translates requests and event streams between OpenAI Images
// and Gemini generateContent.
package images

import (
	"errors"
	"fmt"
	"iter"
	"regexp"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

type Request struct {
	Operation                string
	N                        int64
	HasMask                  bool
	Size                     *Size
	AspectRatio              *AspectRatio
	Background, OutputFormat string
	OutputCompression        *float64
	ResponseFormat           string
}

type Dimensions struct{ Width, Height float64 }
type Size struct {
	Raw string // "auto" has no dimensions
	Dimensions
}

type AspectRatio struct {
	Label string
	Dimensions
}

type InlineImage struct {
	MIMEType string
	Data     jsonx.Value
}

type ParsedGeminiRequest struct {
	Request        Request
	PromptSegments []jsonx.Value
	InputImages    []InlineImage
}

type ParsedOpenAIRequest struct {
	Request Request
	Prompt  string
	Stream  bool
	Echo    Echo
}

type Echo struct {
	Background, OutputFormat, Size string
	Quality                        *string
}

type Frame = common.ProtocolFrame[*jsonx.Object]
type Frames = composition.Frames

// Records carries image, partial-image, usage and terminal error records.
type Records = iter.Seq2[*jsonx.Object, error]

// Result distinguishes a rejected input from an error in the translation.
type Result[T any] struct {
	Value   T
	Failure *shared.InputError
}

func captureInputError[T any](value T, err error) (Result[T], error) {
	if err == nil {
		return Result[T]{Value: value}, nil
	}
	var input *shared.InputError
	if errors.As(err, &input) {
		return Result[T]{Failure: input}, nil
	}
	return Result[T]{}, err
}

func inputError(field, message string, args ...any) error {
	return &shared.InputError{Message: fmt.Sprintf(message, args...), Param: &field}
}

func upper(s string) string { return cases.Upper(language.Und).String(s) }
func lower(s string) string { return cases.Lower(language.Und).String(s) }

func OutputFormatToMIME(format string) string {
	switch lower(format) {
	case "jpeg", "jpg":
		return "image/jpeg"
	case "webp":
		return "image/webp"
	default:
		return "image/png"
	}
}

func MIMEToOutputFormat(mime string) string {
	switch common.MediaTypeEssence(mime) {
	case "image/png", "image/x-png":
		return "png"
	case "image/jpeg", "image/jpg", "image/pjpeg":
		return "jpeg"
	case "image/webp":
		return "webp"
	}
	return ""
}

var pixels = regexp.MustCompile(`^(\d+)[xX](\d+)$`)
var ratio = regexp.MustCompile(`^(\d+(?:\.\d+)?):(\d+(?:\.\d+)?)$`)

func dimensions(pattern *regexp.Regexp, s string) (Dimensions, bool) {
	m := pattern.FindStringSubmatch(jsonx.Trim(s))
	if m == nil {
		return Dimensions{}, false
	}
	width, ew := strconv.ParseFloat(m[1], 64)
	height, eh := strconv.ParseFloat(m[2], 64)
	if ew != nil || eh != nil || width == 0 || height == 0 {
		return Dimensions{}, false
	}
	return Dimensions{width, height}, true
}

func ParsePixelDimensions(s string) (Dimensions, bool) { return dimensions(pixels, s) }
func ParseAspectRatio(s string) (Dimensions, bool)     { return dimensions(ratio, s) }

func object(o *jsonx.Object, key string) *jsonx.Object { child, _ := o.Object(key); return child }
func array(o *jsonx.Object, key string) *jsonx.Array   { child, _ := o.Array(key); return child }
func text(o *jsonx.Object, key string) string          { s, _ := o.String(key); return s }
func putString(o *jsonx.Object, key, value string) {
	if value != "" {
		o.Set(key, value)
	}
}

func sizeValue(raw string) (*Size, bool) {
	s := jsonx.Trim(raw)
	if s == "" {
		return nil, true
	}
	if lower(s) == "auto" {
		return &Size{Raw: "auto"}, true
	}
	d, ok := ParsePixelDimensions(s)
	if !ok {
		return nil, false
	}
	return &Size{s, d}, true
}
