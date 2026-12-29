package decision

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

var dataURL = regexp.MustCompile(`(?s)^data:([^;,]+)(?:;[^;,]+)*;[bB][aA][sS][eE]64,(.*)$`)

func (r *reader) openAIImageSource(url, field string) *jsonx.Object {
	if !strings.HasPrefix(url, "data:") {
		return uriSource(url)
	}
	match := dataURL.FindStringSubmatch(url)
	if match == nil {
		r.fail("%s must be a base64 data URL", field)
		return nil
	}
	return inline(match[2], match[1])
}

func (r *reader) openAIPart(v jsonx.Value, field string) Part {
	o := r.object(v, field)
	switch kind := o.Field("type"); kind {
	case "input_text":
		return Part{Type: "text", Text: r.requiredString(o.Field("text"), field+".text")}
	case "input_image":
		switch o.Field("detail") {
		case nil, jsonx.Undefined, "low", "high", "auto", "original":
		default:
			r.fail("%s.detail must be one of low, high, auto, original", field)
		}
		url := r.requiredString(o.Field("image_url"), field+".image_url")
		return Part{Type: "image", Source: r.openAIImageSource(url, field+".image_url")}
	case "input_json":
		data := o.Field("data")
		if !structured(data) {
			r.fail("%s.data must be an object or an array", field)
		}
		return Part{Type: "json", Data: data}
	default:
		r.fail("%s.type %s is not supported", field, jsonText(kind))
	}
	return Part{}
}

func (r *reader) openAIContent(v jsonx.Value, field string) Content {
	if s, ok := v.(string); ok {
		return textContent(s)
	}
	a, _ := v.(*jsonx.Array)
	if a.Len() == 0 {
		r.fail("%s must be a string or a non-empty array of parts", field)
		return Content{}
	}
	var parts []Part
	for i, item := range a.All() {
		parts = append(parts, r.openAIPart(item, fmt.Sprintf("%s[%d]", field, i)))
		if r.err != nil {
			break
		}
	}
	return mixed(parts)
}

func (r *reader) openAIInput(v jsonx.Value) Content {
	if s, ok := v.(string); ok {
		return textContent(s)
	}
	messages, _ := v.(*jsonx.Array)
	if messages.Len() == 0 {
		r.fail("input must be a string or a non-empty array")
		return Content{}
	}
	var parts []Part
	for i, item := range messages.All() {
		field := fmt.Sprintf("input[%d]", i)
		m := r.object(item, field)
		if r.err != nil {
			return Content{}
		}
		role, err := common.ToString(m.Field("role"))
		if err != nil {
			r.err = err
			return Content{}
		}
		switch role {
		case "user", "developer", "system", "assistant":
		default:
			r.fail("%s.role is not supported", field)
			return Content{}
		}
		c := r.openAIContent(m.Field("content"), field+".content")
		if r.err != nil {
			return Content{}
		}
		if c.Kind == "text" {
			parts = append(parts, Part{Type: "text", Text: c.Value.(string)})
		} else {
			parts = append(parts, c.Parts...)
		}
	}
	if len(parts) == 1 && parts[0].Type == "json" {
		return jsonContent(parts[0].Data)
	}
	return mixed(parts)
}

func (r *reader) openAIQuestion(v jsonx.Value, i int) Question {
	field := fmt.Sprintf("questions[%d]", i)
	obj := r.object(v, field)
	kind, _ := obj.String("type")
	name := r.requiredString(obj.Field("name"), field+".name")
	c := r.openAIContent(obj.Field("instructions"), field+".instructions")
	q := Question{Type: kind, Name: name, Instructions: &c}
	switch kind {
	case "predicate":
		q.Type = "noul"
	case "choice", "score":
		member, low, high := "choices", choiceMin, choiceMax
		if kind == "score" {
			member, low, high = "levels", scoreMin, scoreMax
		}
		field += "." + member
		list := r.array(obj.Field(member), field)
		for j, entry := range list.All() {
			path := fmt.Sprintf("%s[%d]", field, j)
			item := r.object(entry, path)
			if kind == "choice" {
				value := item.Field("value")
				if !choiceValue(value) {
					r.fail("%s.value must be a string or boolean", path)
				}
				q.Options = append(q.Options, Option{Value: value, Description: r.openAIDescription(item, path)})
			} else {
				label := r.requiredString(item.Field("label"), path+".label")
				q.Levels = append(q.Levels, Level{Label: label, Description: r.openAIDescription(item, path)})
			}
			if r.err != nil {
				return q
			}
		}
		r.bounded(list.Len(), field, low, high)
	default:
		r.fail("%s.type must be one of predicate, choice, score", field)
	}
	return q
}

func (r *reader) openAIDescription(obj *jsonx.Object, field string) jsonx.Value {
	if d := r.optionalString(obj.Field("description"), field+".description"); d != nil {
		return *d
	}
	return nil
}

func (r *reader) parseOpenAI(req *Request) {
	body := req.Raw
	r.err = checkFields(body, "OpenAI Decisions", "model", "input", "questions", "prompt_cache_key", "prompt_cache_options", "safety_identifier")
	if r.err != nil {
		return
	}
	if body.Field("input") == jsonx.Undefined {
		r.fail("input is required")
		return
	}
	req.State = r.openAIInput(body.Field("input"))
	if r.err != nil {
		return
	}
	for i, v := range r.array(body.Field("questions"), "questions").All() {
		req.Questions = append(req.Questions, r.openAIQuestion(v, i))
		if r.err != nil {
			return
		}
	}
}
