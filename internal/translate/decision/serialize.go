package decision

import (
	"errors"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func SerializeRequest(target Protocol, model string, req *Request) (*jsonx.Object, error) {
	reason, err := Incompatibility(target, req)
	if err != nil {
		return nil, err
	}
	if reason != "" {
		return nil, errors.New(reason)
	}
	if req.SourceProtocol != "" && target == req.SourceProtocol {
		body := req.Raw.ShallowCopy()
		body.Set("model", model)
		return body, nil
	}
	switch target {
	case systemOne:
		return serializeSystemOne(model, req)
	case openAI:
		return serializeOpenAI(model, req)
	case gemini:
		return serializeGemini(model, req), nil
	default:
		return nil, unhandled(target)
	}
}

func (l Level) entry() jsonx.Value {
	if l.Description == nil {
		return l.Label
	}
	return jsonx.NewObject(jsonx.M("label", l.Label), jsonx.M("description", l.Description))
}

func geminiText(v jsonx.Value) string {
	if s, ok := v.(string); ok {
		return s
	}
	return common.JSONText(v)
}

func (q Question) writeCriteria(out *jsonx.Object, target Protocol) {
	switch q.Type {
	case "noul":
		if q.Criteria == nil {
			return
		}
		if target == systemOne {
			out.Set("criteria", q.Criteria)
			return
		}
		c := jsonx.NewObject()
		for _, k := range []string{"true", "false"} {
			if entry, ok := q.Criteria.Get(k); ok {
				c.Set(k+"_description", geminiText(entry))
			}
		}
		if c.Len() != 0 {
			out.Set("criteria", c)
		}
	case "choice":
		c := jsonx.NewObject()
		for _, o := range q.Options {
			d := o.Description
			if target == gemini {
				if d == nil {
					d = ""
				} else {
					d = geminiText(d)
				}
			}
			c.Set(common.StringOf(o.Value), d)
		}
		out.Set("criteria", c)
	case "score":
		levels := jsonx.NewArray()
		for _, l := range q.Levels {
			entry := l.entry()
			if target == gemini {
				entry = geminiText(entry)
			}
			levels.Append(entry)
		}
		out.Set("criteria", levels)
	}
}

type carrier struct{ assets *jsonx.Object }

func (c carrier) value(content Content, state bool) (jsonx.Value, error) {
	if content.Kind != "parts" && len(content.Images) == 0 {
		return content.Value, nil
	}
	result := jsonx.NewArray()
	for i, p := range content.stateParts() {
		switch p.Type {
		case "text":
			result.Append(p.Text)
		case "json":
			result.Append(p.Data)
		default:
			format, data, reason := systemOneAsset(p, i)
			if reason != "" {
				return nil, errors.New(reason)
			}
			key := "image-" + strconv.Itoa(c.assets.Len())
			c.assets.Set(key, jsonx.NewObject(jsonx.M("type", "image"), jsonx.M("format", format), jsonx.M("data_base64", stripImageWhitespace(data))))
			result.Append(key)
		}
	}
	if content.Kind == "json" {
		result.Append(content.Value)
	}
	if state && result.Len() == 1 {
		return result.At(0), nil
	}
	return result, nil
}

func serializeSystemOne(model string, req *Request) (*jsonx.Object, error) {
	c := carrier{jsonx.NewObject()}
	questions := jsonx.NewObject()
	// Instruction assets receive the first references, even though state is written first.
	for _, q := range req.Questions {
		obj := jsonx.NewObject(jsonx.M("type", q.Type))
		if q.Instructions != nil {
			v, err := c.value(*q.Instructions, false)
			if err != nil {
				return nil, err
			}
			obj.Set("instructions", v)
		}
		q.writeCriteria(obj, systemOne)
		questions.Set(q.Name, obj)
	}
	state, err := c.value(req.State, true)
	if err != nil {
		return nil, err
	}
	body := jsonx.NewObject(jsonx.M("model", model), jsonx.M("state", state), jsonx.M("questions", questions))
	if c.assets.Len() > 0 {
		body.Set("assets", c.assets)
	}
	return body, nil
}

func openAIImageURL(p Part, i int) (jsonx.Value, error) {
	if reason := openAIMediaIncompatibility(p, i); reason != "" {
		return "", errors.New(reason)
	}
	if uri, ok := p.Source.String("uri"); ok {
		return uri, nil
	}
	return shared.ToBase64DataURL(p.Source.Field("mimeType"), p.Source.Field("data"))
}

func (c Content) openAIValue(state bool) (jsonx.Value, error) {
	if c.Kind == "text" {
		return c.Value, nil
	}
	if c.Kind == "json" {
		if !state {
			return common.JSONText(c.Value), nil
		}
		if len(c.Images) == 0 {
			return c.Value, nil
		}
	}
	parts := jsonx.NewArray()
	for i, p := range c.stateParts() {
		switch p.Type {
		case "text":
			parts.Append(jsonx.NewObject(jsonx.M("type", "input_text"), jsonx.M("text", p.Text)))
		case "json":
			parts.Append(jsonx.NewObject(jsonx.M("type", "input_json"), jsonx.M("data", p.Data)))
		default:
			url, err := openAIImageURL(p, i)
			if err != nil {
				return nil, err
			}
			parts.Append(jsonx.NewObject(jsonx.M("type", "input_image"), jsonx.M("image_url", url)))
		}
	}
	if c.Kind == "json" {
		parts.Append(jsonx.NewObject(jsonx.M("type", "input_json"), jsonx.M("data", c.Value)))
	}
	if !state {
		return parts, nil
	}
	return jsonx.NewArray(jsonx.NewObject(jsonx.M("role", "user"), jsonx.M("content", parts))), nil
}

func openAIType(kind string) string {
	if kind == "noul" {
		return "predicate"
	}
	return kind
}

func described(key string, value, d jsonx.Value) *jsonx.Object {
	o := jsonx.NewObject(jsonx.M(key, value))
	if d != nil {
		o.Set("description", d)
	}
	return o
}

func serializeOpenAI(model string, req *Request) (*jsonx.Object, error) {
	input, err := req.State.openAIValue(true)
	if err != nil {
		return nil, err
	}
	questions := jsonx.NewArray()
	for _, q := range req.Questions {
		o := jsonx.NewObject(jsonx.M("type", openAIType(q.Type)), jsonx.M("name", q.Name))
		if q.Instructions != nil {
			v, err := q.Instructions.openAIValue(false)
			if err != nil {
				return nil, err
			}
			o.Set("instructions", v)
		}
		switch q.Type {
		case "choice":
			choices := jsonx.NewArray()
			for _, opt := range q.Options {
				choices.Append(described("value", opt.Value, opt.Description))
			}
			o.Set("choices", choices)
		case "score":
			levels := jsonx.NewArray()
			for _, l := range q.Levels {
				levels.Append(described("label", l.Label, l.Description))
			}
			o.Set("levels", levels)
		}
		questions.Append(o)
	}
	return jsonx.NewObject(jsonx.M("model", model), jsonx.M("input", input), jsonx.M("questions", questions)), nil
}

func geminiBlock(p Part) *jsonx.Object {
	switch p.Type {
	case "text":
		return jsonx.NewObject(jsonx.M("type", "text"), jsonx.M("text", p.Text))
	case "json":
		return jsonx.NewObject(jsonx.M("type", "text"), jsonx.M("text", geminiText(p.Data)))
	}
	block := jsonx.NewObject(jsonx.M("type", p.Type))
	if data, ok := p.Source.Get("data"); ok {
		block.Set("data", data)
		block.Set("mime_type", p.Source.Field("mimeType"))
	} else {
		block.Set("uri", p.Source.Field("uri"))
	}
	return block
}

func (c Content) geminiValue(state bool) jsonx.Value {
	if c.Kind == "text" {
		return c.Value
	}
	if !state && c.Kind == "json" {
		return geminiText(c.Value)
	}
	blocks := jsonx.NewArray()
	for _, p := range c.stateParts() {
		blocks.Append(geminiBlock(p))
	}
	if c.Kind == "json" {
		block := geminiBlock(Part{Type: "json", Data: c.Value})
		if blocks.Len() == 0 {
			return block
		}
		blocks.Append(block)
	}
	return blocks
}

func serializeGemini(model string, req *Request) *jsonx.Object {
	questions := jsonx.NewObject()
	for _, q := range req.Questions {
		obj := jsonx.NewObject(jsonx.M("type", q.Type), jsonx.M("instructions", q.Instructions.geminiValue(false)))
		q.writeCriteria(obj, gemini)
		questions.Set(q.Name, obj)
	}
	return jsonx.NewObject(jsonx.M("model", model), jsonx.M("input", req.State.geminiValue(true)), jsonx.M("questions", questions))
}
