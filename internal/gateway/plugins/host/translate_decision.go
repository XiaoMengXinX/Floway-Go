package host

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
)

func textField(o *jsonx.Object, key string) string   { s, _ := o.String(key); return s }
func obj(o *jsonx.Object, key string) *jsonx.Object  { v, _ := o.Object(key); return v }
func array(o *jsonx.Object, key string) *jsonx.Array { v, _ := o.Array(key); return v }
func get(o *jsonx.Object, key string) any            { v, _ := o.Get(key); return v }
func optional(o *jsonx.Object, key string) *string {
	if s, ok := o.String(key); ok {
		return &s
	}
	return nil
}

func parts(a *jsonx.Array) []decision.Part {
	var result []decision.Part
	for _, v := range a.All() {
		p := v.(*jsonx.Object)
		result = append(result, decision.Part{Type: textField(p, "type"), Text: textField(p, "text"), Data: get(p, "data"), Source: obj(p, "source")})
	}
	return result
}

func content(o *jsonx.Object) decision.Content {
	return decision.Content{Kind: textField(o, "kind"), Value: get(o, "value"), Parts: parts(array(o, "parts")), Images: parts(array(o, "images"))}
}

func decisionRequest(o *jsonx.Object) *decision.Request {
	r := &decision.Request{Raw: obj(o, "raw"), SourceProtocol: decision.Protocol(textField(o, "sourceProtocol")), State: content(obj(o, "state"))}
	for _, v := range array(o, "questions").All() {
		x := v.(*jsonx.Object)
		q := decision.Question{Name: textField(x, "name"), Type: textField(x, "type"), Criteria: obj(x, "criteria")}
		if i := obj(x, "instructions"); i != nil {
			c := content(i)
			q.Instructions = &c
		}
		for _, v := range array(x, "options").All() {
			opt := v.(*jsonx.Object)
			q.Options = append(q.Options, decision.Option{Value: get(opt, "value"), Description: get(opt, "description")})
		}
		for _, v := range array(x, "levels").All() {
			l := v.(*jsonx.Object)
			q.Levels = append(q.Levels, decision.Level{Label: get(l, "label"), Description: get(l, "description")})
		}
		r.Questions = append(r.Questions, q)
	}
	for _, v := range array(o, "uncarriedAssetReferences").All() {
		x := v.(*jsonx.Object)
		r.UncarriedAssetReferences = append(r.UncarriedAssetReferences, decision.AssetReference{Question: textField(x, "question"), Reference: textField(x, "reference")})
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

func contentValue(c decision.Content) *jsonx.Object {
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

func decisionRequestValue(model string, r *decision.Request, err error) (any, error) {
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

func number(o *jsonx.Object, key string) jsonx.Number { n, _ := o.Number(key); return n }
func decisionResponse(o *jsonx.Object) *decision.Response {
	r := &decision.Response{Raw: obj(o, "raw"), Model: optional(o, "model")}
	usage := obj(o, "usage")
	count := func(k string) *float64 {
		if n, ok := jsonx.ReadFinite(usage.Field(k)); ok {
			return &n
		}
		return nil
	}
	r.Usage = decision.Usage{
		InputTokens:      count("inputTokens"),
		CachedTokens:     count("cachedTokens"),
		CacheWriteTokens: count("cacheWriteTokens"),
		OutputTokens:     count("outputTokens"),
	}
	if b := obj(o, "blocked"); b != nil {
		r.Blocked = &decision.Block{Reason: textField(b, "reason"), Message: optional(b, "message")}
	}
	for _, v := range array(o, "answers").All() {
		x := v.(*jsonx.Object)
		a := decision.Answer{
			Type:       textField(x, "type"),
			Name:       textField(x, "name"),
			Noul:       number(x, "noul"),
			Score:      number(x, "score"),
			Choice:     get(x, "choice"),
			Confidence: number(x, "confidence"),
			Legend:     obj(x, "legend"),
		}
		for _, v := range array(x, "probabilities").All() {
			p := v.(*jsonx.Object)
			a.Probabilities = append(a.Probabilities, decision.Probability{Value: get(p, "value"), Label: optional(p, "label"), Probability: number(p, "probability")})
		}
		r.Answers = append(r.Answers, a)
	}
	return r
}

func decisionResponseValue(r *decision.Response, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	out := jsonx.NewObject(jsonx.M("raw", r.Raw))
	if r.Model != nil {
		out.Set("model", *r.Model)
	}
	answers := jsonx.NewArray()
	for _, a := range r.Answers {
		o := jsonx.NewObject(jsonx.M("type", a.Type), jsonx.M("name", a.Name))
		switch a.Type {
		case "noul":
			o.Set("noul", a.Noul)
		case "choice", "score":
			if a.Type == "choice" {
				o.Set("choice", a.Choice)
			} else {
				o.Set("score", a.Score)
			}
			o.Set("confidence", a.Confidence)
			probs := jsonx.NewArray()
			for _, p := range a.Probabilities {
				item := jsonx.NewObject(jsonx.M("value", p.Value))
				if p.Label != nil {
					item.Set("label", *p.Label)
				}
				item.Set("probability", p.Probability)
				probs.Append(item)
			}
			o.Set("probabilities", probs)
			if a.Legend != nil {
				o.Set("legend", a.Legend)
			}
		}
		answers.Append(o)
	}
	out.Set("answers", answers)
	if b := r.Blocked; b != nil {
		block := jsonx.NewObject(jsonx.M("reason", b.Reason))
		if b.Message != nil {
			block.Set("message", *b.Message)
		}
		out.Set("blocked", block)
	}
	u := jsonx.NewObject()
	put := func(key string, n *float64) {
		if n != nil {
			u.Set(key, jsonx.Float(*n))
		}
	}
	put("inputTokens", r.Usage.InputTokens)
	put("cachedTokens", r.Usage.CachedTokens)
	put("cacheWriteTokens", r.Usage.CacheWriteTokens)
	put("outputTokens", r.Usage.OutputTokens)
	out.Set("usage", u)
	return out, nil
}
