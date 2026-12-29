package decision

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

var geminiQuestionKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func geminiOptionKey(s string) bool {
	if s == "" || len(s) > 512 || strings.HasPrefix(s, " ") || strings.HasSuffix(s, " ") {
		return false
	}
	s = jsonx.ToWellFormed(s)
	if utf8.RuneCountInString(s) > 128 {
		return false
	}
	for _, c := range s {
		if c != ' ' && (unicode.IsControl(c) || unicode.Is(unicode.Zs, c)) {
			return false
		}
	}
	return true
}

func (r *reader) geminiTextBlock(v jsonx.Value, field string) string {
	obj, _ := v.(*jsonx.Object)
	s, ok := obj.String("text")
	if !ok || obj.Field("type") != "text" {
		r.fail("%s must be a text content block", field)
	}
	return s
}

func (r *reader) geminiMediaPart(o *jsonx.Object, field string) Part {
	kind, _ := o.String("type")
	switch kind {
	case "image", "audio", "video", "document":
	default:
		r.fail("%s.type %s is not supported", field, jsonText(o.Field("type")))
		return Part{}
	}
	data, uri := o.Field("data"), o.Field("uri")
	if (data == jsonx.Undefined) == (uri == jsonx.Undefined) {
		r.fail("%s must carry exactly one of data or uri", field)
		return Part{}
	}
	if uri != jsonx.Undefined {
		return Part{Type: kind, Source: uriSource(r.requiredString(uri, field+".uri"))}
	}
	inlineData := r.requiredString(data, field+".data")
	mime := r.requiredString(o.Field("mime_type"), field+".mime_type")
	return Part{Type: kind, Source: inline(inlineData, mime)}
}

func (r *reader) geminiInput(v jsonx.Value) Content {
	if s, ok := v.(string); ok {
		if s == "" {
			r.fail("input must not be empty")
		}
		return textContent(s)
	}
	a, ok := v.(*jsonx.Array)
	if !ok {
		if !jsonx.IsObject(v) {
			r.fail("input must be a string, a content block, or an array of content blocks")
			return Content{}
		}
		a = jsonx.NewArray(v)
	}
	if a.Len() == 0 {
		r.fail("input must not be empty")
		return Content{}
	}
	var parts []Part
	var text *common.TextAccumulator
	flush := func() {
		if text != nil {
			parts = append(parts, Part{Type: "text", Text: text.String()})
			text = nil
		}
	}
	for i, item := range a.All() {
		field := fmt.Sprintf("input[%d]", i)
		o, ok := item.(*jsonx.Object)
		if !ok {
			r.fail("%s must be a content block", field)
			return Content{}
		}
		if o.Field("type") == "text" {
			if text == nil {
				text = &common.TextAccumulator{}
			}
			text.Append(r.geminiTextBlock(o, field))
		} else {
			flush()
			parts = append(parts, r.geminiMediaPart(o, field))
		}
		if r.err != nil {
			return Content{}
		}
	}
	flush()
	if len(parts) == 1 && parts[0].Type == "text" {
		if parts[0].Text == "" {
			r.fail("input must not be empty")
		}
		return textContent(parts[0].Text)
	}
	return mixed(parts)
}

func (r *reader) geminiInstructions(v jsonx.Value, field string) string {
	switch x := v.(type) {
	case string:
		return x
	case *jsonx.Array:
		if x.Len() == 0 {
			r.fail("%s must contain at least one text block", field)
		}
		var text common.TextAccumulator
		for i, b := range x.All() {
			text.Append(r.geminiTextBlock(b, fmt.Sprintf("%s[%d]", field, i)))
			if r.err != nil {
				break
			}
		}
		return text.String()
	default:
		if v == nil || v == jsonx.Undefined {
			r.fail("%s is required", field)
			return ""
		}
		return r.geminiTextBlock(v, field)
	}
}

func (r *reader) geminiQuestion(name string, v jsonx.Value) Question {
	if !geminiQuestionKey.MatchString(name) {
		r.fail("questions key %s must be 1-64 characters of A-Z, a-z, 0-9, _ or -", jsonx.Quote(name))
		return Question{}
	}
	field := "questions." + name
	obj := r.object(v, field)
	inst := textContent(r.geminiInstructions(obj.Field("instructions"), field+".instructions"))
	kind, _ := obj.String("type")
	q := Question{Type: kind, Name: name, Instructions: &inst}
	criteria := obj.Field("criteria")
	field += ".criteria"
	switch kind {
	case "noul":
		if criteria != jsonx.Undefined {
			c := r.object(criteria, field)
			for _, key := range []string{"true", "false"} {
				k := key + "_description"
				if s := r.optionalString(c.Field(k), field+"."+k); s != nil {
					if q.Criteria == nil {
						q.Criteria = jsonx.NewObject()
					}
					q.Criteria.Set(key, *s)
				}
			}
		}
	case "choice":
		for key, entry := range r.object(criteria, field).All() {
			if !geminiOptionKey(key) {
				r.fail("%s key %s is not a Gemini option ID", field, jsonx.Quote(key))
				return q
			}
			s, ok := entry.(string)
			if !ok {
				r.fail("%s.%s must be a string", field, key)
				return q
			}
			o := Option{Value: key}
			if s != "" {
				o.Description = s
			}
			q.Options = append(q.Options, o)
		}
		r.bounded(len(q.Options), field, choiceMin, choiceMax)
	case "score":
		levels, ok := criteria.(*jsonx.Array)
		if !ok {
			r.fail("%s must be an array of level descriptions", field)
			return q
		}
		for i, entry := range levels.All() {
			label := r.requiredString(entry, fmt.Sprintf("%s[%d]", field, i))
			if r.err != nil {
				return q
			}
			q.Levels = append(q.Levels, Level{Label: label})
		}
		r.bounded(len(q.Levels), field, scoreMin, geminiLevelMax)
	default:
		r.fail("questions.%s.type must be one of noul, choice, score", name)
	}
	return q
}

func (r *reader) parseGemini(req *Request) {
	body := req.Raw
	r.err = checkFields(body, "Gemini Decisions", "model", "input", "questions")
	if r.err != nil {
		return
	}
	if body.Field("input") == jsonx.Undefined {
		r.fail("input is required")
		return
	}
	req.State = r.geminiInput(body.Field("input"))
	if r.err != nil {
		return
	}
	req.Questions = r.keyedQuestions(body, r.geminiQuestion)
	if len(req.Questions) > geminiQuestionMax {
		r.fail("questions must contain at most %d questions", geminiQuestionMax)
	}
}
