// Package decision translates System One, OpenAI and Gemini decision requests and answers.
package decision

import (
	"fmt"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/decision"
)

type Protocol = decision.Protocol

const (
	systemOne         = decision.TypesafeSystemOne
	openAI            = decision.OpenAIDecisions
	gemini            = decision.GeminiDecisions
	choiceMin         = 2
	choiceMax         = 255
	scoreMin          = 2
	scoreMax          = 10
	geminiLevelMax    = 255
	geminiQuestionMax = 1000
)

type Request struct {
	SourceProtocol           Protocol
	Raw                      *jsonx.Object
	State                    Content
	Questions                []Question
	UncarriedAssetReferences []AssetReference
}

type AssetReference struct{ Question, Reference string }

// Content holds a text or JSON value, or a sequence of parts. Images accompany
// structured state whose JSON still contains the original references.
type Content struct {
	Kind          string
	Value         jsonx.Value
	Parts, Images []Part
}

type Part struct {
	Type   string
	Text   string
	Data   jsonx.Value
	Source *jsonx.Object
}

type Question struct {
	Type, Name   string
	Instructions *Content
	Criteria     *jsonx.Object
	Options      []Option
	Levels       []Level
}

type Option struct{ Value, Description jsonx.Value }
type Level struct{ Label, Description jsonx.Value }

func textContent(text string) Content   { return Content{Kind: "text", Value: text} }
func jsonContent(v jsonx.Value) Content { return Content{Kind: "json", Value: v} }
func mixed(parts []Part) Content        { return Content{Kind: "parts", Parts: parts} }
func inline(data jsonx.Value, mime string) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("data", data), jsonx.M("mimeType", mime))
}

func uriSource(uri string) *jsonx.Object { return jsonx.NewObject(jsonx.M("uri", uri)) }

func jsonText(v jsonx.Value) string {
	if v == jsonx.Undefined {
		return "undefined"
	}
	return common.JSONText(v)
}

func structured(v jsonx.Value) bool {
	switch v.(type) {
	case *jsonx.Object, *jsonx.Array:
		return true
	}
	return false
}

func description(v jsonx.Value) bool {
	_, ok := v.(string)
	return ok || structured(v)
}

func choiceValue(v jsonx.Value) bool {
	switch v.(type) {
	case bool, string:
		return true
	}
	return false
}

// A reader keeps the first error in wire validation order.
type reader struct{ err error }

func (r *reader) fail(format string, args ...any) {
	if r.err == nil {
		r.err = fmt.Errorf(format, args...)
	}
}

func (r *reader) requiredString(v jsonx.Value, field string) string {
	s, _ := v.(string)
	if s == "" {
		r.fail("%s must be a non-empty string", field)
	}
	return s
}

func (r *reader) optionalString(v jsonx.Value, field string) *string {
	if v == jsonx.Undefined {
		return nil
	}
	s, ok := v.(string)
	if !ok {
		r.fail("%s must be a string", field)
		return nil
	}
	return &s
}

func (r *reader) object(v jsonx.Value, field string) *jsonx.Object {
	o, ok := v.(*jsonx.Object)
	if !ok {
		r.fail("%s must be an object", field)
	}
	return o
}

func (r *reader) array(v jsonx.Value, field string) *jsonx.Array {
	a, ok := v.(*jsonx.Array)
	if !ok {
		r.fail("%s must be an array", field)
	}
	return a
}

func (r *reader) bounded(n int, field string, min, max int) {
	if n < min || n > max {
		r.fail("%s must have %d-%d entries", field, min, max)
	}
}

func checkFields(body *jsonx.Object, dialect string, allowed ...string) error {
	var unknown []string
	for k := range body.All() {
		if !slices.Contains(allowed, k) {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("%s does not support %s", dialect, strings.Join(unknown, ", "))
	}
	return nil
}

func unhandled(p Protocol) error { return fmt.Errorf("Unhandled decision protocol: %s", p) }

// ParseRequest returns the model and a canonical request sharing its raw body with the caller.
func ParseRequest(p Protocol, value jsonx.Value) (string, *Request, error) {
	body, ok := value.(*jsonx.Object)
	if !ok {
		return "", nil, fmt.Errorf("Decision request body must be an object")
	}
	var r reader
	model := r.requiredString(body.Field("model"), "model")
	if r.err != nil {
		return "", nil, r.err
	}
	req := &Request{SourceProtocol: p, Raw: body}
	switch p {
	case systemOne:
		r.parseSystemOne(req)
	case openAI:
		r.parseOpenAI(req)
	case gemini:
		r.parseGemini(req)
	default:
		return "", nil, unhandled(p)
	}
	if len(req.Questions) == 0 {
		r.fail("questions must contain at least one question")
	}
	if r.err != nil {
		return "", nil, r.err
	}
	return model, req, nil
}

func (r *reader) keyedQuestions(body *jsonx.Object, parse func(string, jsonx.Value) Question) []Question {
	obj, ok := body.Object("questions")
	if !ok {
		r.fail("questions must be an object keyed by question name")
		return nil
	}
	qs := make([]Question, 0, obj.Len())
	for name, v := range obj.All() {
		qs = append(qs, parse(name, v))
		if r.err != nil {
			break
		}
	}
	return qs
}
