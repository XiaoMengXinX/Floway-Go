package decision_test

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
)

type object = jsonx.Object

func str(o *object, key string) string         { s, _ := o.String(key); return s }
func obj(o *object, key string) *object        { v, _ := o.Object(key); return v }
func array(o *object, key string) *jsonx.Array { v, _ := o.Array(key); return v }
func get(o *object, key string) any            { v, _ := o.Get(key); return v }
func optional(o *object, key string) *string {
	if s, ok := o.String(key); ok {
		return &s
	}
	return nil
}

func parts(a *jsonx.Array) []decision.Part {
	var result []decision.Part
	for _, v := range a.All() {
		p := v.(*object)
		result = append(result, decision.Part{Type: str(p, "type"), Text: str(p, "text"), Data: get(p, "data"), Source: obj(p, "source")})
	}
	return result
}

func content(o *object) decision.Content {
	return decision.Content{Kind: str(o, "kind"), Value: get(o, "value"), Parts: parts(array(o, "parts")), Images: parts(array(o, "images"))}
}

func request(o *object) *decision.Request {
	r := &decision.Request{Raw: obj(o, "raw"), SourceProtocol: decision.Protocol(str(o, "sourceProtocol")), State: content(obj(o, "state"))}
	for _, v := range array(o, "questions").All() {
		x := v.(*object)
		q := decision.Question{Name: str(x, "name"), Type: str(x, "type"), Criteria: obj(x, "criteria")}
		if i := obj(x, "instructions"); i != nil {
			c := content(i)
			q.Instructions = &c
		}
		for _, v := range array(x, "options").All() {
			opt := v.(*object)
			q.Options = append(q.Options, decision.Option{Value: get(opt, "value"), Description: get(opt, "description")})
		}
		for _, v := range array(x, "levels").All() {
			l := v.(*object)
			q.Levels = append(q.Levels, decision.Level{Label: get(l, "label"), Description: get(l, "description")})
		}
		r.Questions = append(r.Questions, q)
	}
	for _, v := range array(o, "uncarriedAssetReferences").All() {
		x := v.(*object)
		r.UncarriedAssetReferences = append(r.UncarriedAssetReferences, decision.AssetReference{Question: str(x, "question"), Reference: str(x, "reference")})
	}
	return r
}

func partsValue(parts []decision.Part) *jsonx.Array {
	a := jsonx.NewArray()
	for _, p := range parts {
		o := jsonx.NewObject(jsonx.M("type", p.Type))
		switch p.Type {
		case "text":
			o.Set("text", p.Text)
		case "json":
			o.Set("data", p.Data)
		default:
			o.Set("source", p.Source)
		}
		a.Append(o)
	}
	return a
}

func contentValue(c decision.Content) *object {
	out := jsonx.NewObject(jsonx.M("kind", c.Kind))
	if c.Kind == "parts" {
		out.Set("parts", partsValue(c.Parts))
	} else {
		out.Set("value", c.Value)
	}
	if len(c.Images) != 0 {
		out.Set("images", partsValue(c.Images))
	}
	return out
}

func requestValue(model string, r *decision.Request, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	questions := jsonx.NewArray()
	for _, q := range r.Questions {
		o := jsonx.NewObject(jsonx.M("type", q.Type), jsonx.M("name", q.Name))
		if q.Instructions != nil {
			o.Set("instructions", contentValue(*q.Instructions))
		}
		if q.Criteria != nil {
			o.Set("criteria", q.Criteria)
		}
		if q.Options != nil {
			opts := jsonx.NewArray()
			for _, opt := range q.Options {
				item := jsonx.NewObject(jsonx.M("value", opt.Value))
				if opt.Description != nil {
					item.Set("description", opt.Description)
				}
				opts.Append(item)
			}
			o.Set("options", opts)
		}
		if q.Levels != nil {
			levels := jsonx.NewArray()
			for _, l := range q.Levels {
				item := jsonx.NewObject(jsonx.M("label", l.Label))
				if l.Description != nil {
					item.Set("description", l.Description)
				}
				levels.Append(item)
			}
			o.Set("levels", levels)
		}
		questions.Append(o)
	}
	out := jsonx.NewObject(jsonx.M("sourceProtocol", string(r.SourceProtocol)), jsonx.M("raw", r.Raw), jsonx.M("state", contentValue(r.State)), jsonx.M("questions", questions))
	if r.SourceProtocol == "typesafe-systemone" {
		refs := jsonx.NewArray()
		for _, ref := range r.UncarriedAssetReferences {
			refs.Append(jsonx.NewObject(jsonx.M("question", ref.Question), jsonx.M("reference", ref.Reference)))
		}
		out.Set("uncarriedAssetReferences", refs)
	}
	return jsonx.NewObject(jsonx.M("model", model), jsonx.M("request", out)), nil
}

func multipart(a *jsonx.Array) []common.HTTPMultipartPart {
	var result []common.HTTPMultipartPart
	for _, v := range a.All() {
		o := v.(*object)
		p := common.HTTPMultipartPart{Name: str(o, "name"), ContentType: optional(o, "contentType"), Value: str(o, "value")}
		if f := obj(o, "value"); f != nil {
			p.File = &common.UploadedFile{Name: str(f, "name"), MediaType: str(f, "mediaType")}
			if f.Has("lazyBase64") {
				p.File.Lazy = &common.LazyFileContent{Base64: f.Field("lazyBase64").(jsonx.LazyText)}
			} else {
				p.File.Bytes = f.Field("bytes").([]byte)
			}
		}
		result = append(result, p)
	}
	return result
}
