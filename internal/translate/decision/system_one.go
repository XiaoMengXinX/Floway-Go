package decision

import (
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func (r *reader) parseSystemOne(req *Request) {
	body := req.Raw
	r.err = checkFields(body, "System One", "model", "state", "questions", "assets")
	if r.err != nil {
		return
	}
	assets, err := validateAssets(body, nil)
	if err != nil {
		r.err = err
		return
	}
	if body.Field("state") == jsonx.Undefined {
		r.fail("state is required")
		return
	}
	idx := buildAssetIndex(assets)
	req.State = r.systemOneContent(body.Field("state"), "state", idx)
	if r.err != nil {
		return
	}
	req.Questions = r.keyedQuestions(body, func(name string, v jsonx.Value) Question { return r.systemOneQuestion(name, v, idx) })
	for _, q := range req.Questions {
		req.UncarriedAssetReferences = append(req.UncarriedAssetReferences, idx.questionReferences(q)...)
	}
}

func (r *reader) systemOneContent(v jsonx.Value, field string, idx assetIndex) Content {
	if s, ok := v.(string); ok {
		if parts := idx.split(s); parts != nil {
			return mixed(parts)
		}
		return textContent(s)
	}
	if structured(v) {
		c := jsonContent(v)
		if field == "state" {
			c.Images = idx.collect(v)
		}
		return c
	}
	if field == "state" {
		r.fail("state must be a string, an object, or an array")
	} else {
		r.fail("%s must be a string, an object, an array, or null", field)
	}
	return Content{}
}

func (r *reader) systemOneQuestion(name string, v jsonx.Value, idx assetIndex) Question {
	field := "questions." + name
	obj := r.object(v, field)
	kind, _ := obj.String("type")
	q := Question{Type: kind, Name: name}
	if kind != "noul" && kind != "choice" && kind != "score" {
		r.fail("%s.type must be one of noul, choice, score", field)
		return q
	}
	if i := obj.Field("instructions"); i != jsonx.Undefined && i != nil {
		c := r.systemOneContent(i, field+".instructions", idx)
		q.Instructions = &c
	}
	criteria := obj.Field("criteria")
	field += ".criteria"
	switch kind {
	case "noul":
		if criteria != nil && criteria != jsonx.Undefined {
			src := r.object(criteria, field)
			q.Criteria = jsonx.NewObject()
			for _, k := range []string{"true", "false"} {
				if entry := src.Field(k); entry != jsonx.Undefined {
					if !description(entry) {
						r.fail("%s.%s must be a string, an object, or an array", field, k)
						return q
					}
					q.Criteria.Set(k, entry)
				}
			}
		}
	case "choice":
		for k, entry := range r.object(criteria, field).All() {
			if entry != nil && !description(entry) {
				r.fail("%s.%s must be a string, an object, an array, or null", field, k)
				return q
			}
			q.Options = append(q.Options, Option{k, entry})
		}
		if len(q.Options) < choiceMin || len(q.Options) > choiceMax {
			r.fail("%s must have %d-%d options", field, choiceMin, choiceMax)
		}
	case "score":
		levels, ok := criteria.(*jsonx.Array)
		if !ok {
			r.fail("%s must be an array of level descriptions", field)
			return q
		}
		if levels.Len() < scoreMin || levels.Len() > scoreMax {
			r.fail("%s must have %d-%d levels", field, scoreMin, scoreMax)
			return q
		}
		for i, label := range levels.All() {
			if !description(label) {
				r.fail("%s[%d] must be a string, an object, or an array", field, i)
				return q
			}
			q.Levels = append(q.Levels, Level{Label: label})
		}
	}
	return q
}

func validateAssets(body *jsonx.Object, resolve func(string, *jsonx.Object) (*jsonx.Object, error)) (*jsonx.Object, error) {
	if body.Field("assets") == jsonx.Undefined {
		return nil, nil
	}
	assets, ok := body.Object("assets")
	if !ok {
		return nil, fmt.Errorf("assets must be an object keyed by reference")
	}
	if resolve != nil {
		assets = assets.ShallowCopy()
	}
	for key, value := range assets.All() {
		if jsonx.Trim(key) == "" {
			return nil, fmt.Errorf("assets reference key must be a non-empty string")
		}
		obj, ok := value.(*jsonx.Object)
		if !ok {
			return nil, fmt.Errorf("assets.%s must be an object", key)
		}
		if kind := obj.Field("type"); kind != jsonx.Undefined && kind != "image" {
			return nil, fmt.Errorf("assets.%s.type must be \"image\"", key)
		}
		if obj.Field("part") == jsonx.Undefined {
			continue
		}
		if resolve == nil {
			return nil, fmt.Errorf("assets.%s.part requires a multipart/form-data request", key)
		}
		asset, err := resolve(key, obj)
		if err != nil {
			return nil, err
		}
		assets.Set(key, asset)
	}
	return assets, nil
}
