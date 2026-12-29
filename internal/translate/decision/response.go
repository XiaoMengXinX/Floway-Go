package decision

import (
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type Response struct {
	Raw     *jsonx.Object
	Model   *string
	Answers []Answer
	Blocked *Block
	Usage   Usage
}

type Block struct {
	Reason  string
	Message *string
}

type Usage struct {
	InputTokens, CachedTokens, CacheWriteTokens, OutputTokens *float64
}

type Answer struct {
	Type, Name              string
	Noul, Score, Confidence jsonx.Number
	Choice                  jsonx.Value
	Probabilities           []Probability
	Legend                  *jsonx.Object
}

type Probability struct {
	Value       jsonx.Value
	Label       *string
	Probability jsonx.Number
}

// InputUsage reports absent token counts as jsonx.Undefined.
func (r *Response) InputUsage() (input, cached, cacheWrite jsonx.Value) {
	count := func(n *float64) jsonx.Value {
		if n == nil {
			return jsonx.Undefined
		}
		return jsonx.Float(*n)
	}
	return count(r.Usage.InputTokens), count(r.Usage.CachedTokens), count(r.Usage.CacheWriteTokens)
}

func parseUsage(p Protocol, body *jsonx.Object) Usage {
	u, _ := body.Object("usage")
	read := func(v jsonx.Value) *float64 {
		if n, ok := jsonx.ReadFinite(v); ok {
			return &n
		}
		return nil
	}
	if p == gemini {
		return Usage{
			InputTokens:  read(u.Field("total_input_tokens")),
			CachedTokens: read(u.Field("total_cached_tokens")),
			OutputTokens: read(u.Field("total_output_tokens")),
		}
	}
	d, _ := u.Object("input_tokens_details")
	return Usage{
		InputTokens:      read(u.Field("input_tokens")),
		CachedTokens:     read(d.Field("cached_tokens")),
		CacheWriteTokens: read(d.Field("cache_write_tokens")),
		OutputTokens:     read(u.Field("output_tokens")),
	}
}

func (r *reader) finiteNumber(v jsonx.Value, field string) jsonx.Number {
	if r.err != nil {
		return jsonx.Number{}
	}
	n, err := jsonx.ParseNumber(v, field)
	r.err = err
	return n
}

func (r *reader) mapAnswer(p Protocol, name string, v jsonx.Value) Answer {
	field := "answers." + name
	o := r.object(v, field)
	kind, _ := o.String("type")
	a := Answer{Type: kind, Name: name}
	if kind == "noul" {
		if p == gemini {
			r.finiteNumber(o.Field("confidence"), field+".confidence")
		}
		a.Noul = r.finiteNumber(o.Field("noul"), field+".noul")
		return a
	}
	a.Confidence = r.finiteNumber(o.Field("confidence"), field+".confidence")
	switch kind {
	case "choice":
		a.Choice = r.requiredString(o.Field("choice"), field+".choice")
	case "score":
		a.Score = r.finiteNumber(o.Field("score"), field+".score")
		a.Legend, _ = o.Object("legend")
		if p == gemini && a.Legend == nil {
			r.fail("%s.legend must be an object", field)
		}
	default:
		r.fail("%s.type must be one of noul, choice, score", field)
		return a
	}
	field += ".probabilities"
	for key, entry := range r.object(o.Field("probabilities"), field).All() {
		prob := Probability{Value: key, Probability: r.finiteNumber(entry, field+"."+key)}
		if r.err != nil {
			break
		}
		if kind == "score" {
			prob.Value = jsonx.Float(zodx.ToNumber(key))
			if label, ok := a.Legend.String(key); ok {
				prob.Label = &label
			}
		}
		a.Probabilities = append(a.Probabilities, prob)
	}
	return a
}

func (r *reader) openAIProbabilities(v jsonx.Value, field string, score bool) []Probability {
	var probs []Probability
	for i, item := range r.array(v, field).All() {
		path := fmt.Sprintf("%s[%d]", field, i)
		obj := r.object(item, path)
		prob := Probability{Value: obj.Field("value")}
		if score {
			n, ok := jsonx.ReadFinite(prob.Value)
			if !ok {
				r.fail("%s.value must be a number", path)
			}
			prob.Value = jsonx.Float(n)
			prob.Label = r.optionalString(obj.Field("label"), path+".label")
		} else if !choiceValue(prob.Value) {
			r.fail("%s.value must be a string or boolean", path)
		}
		prob.Probability = r.finiteNumber(obj.Field("probability"), path+".probability")
		if r.err != nil {
			break
		}
		probs = append(probs, prob)
	}
	return probs
}

func (r *reader) openAIAnswer(i int, v jsonx.Value) Answer {
	o := r.object(v, fmt.Sprintf("answers[%d]", i))
	name := r.requiredString(o.Field("name"), "answers[].name")
	field := "answers." + name
	kind, _ := o.String("type")
	a := Answer{Name: name, Type: kind}
	switch kind {
	case "refusal":
		return a
	case "predicate":
		a.Type = "noul"
		a.Noul = r.finiteNumber(o.Field("probability"), field+".probability")
		return a
	}
	a.Confidence = r.finiteNumber(o.Field("confidence"), field+".confidence")
	switch kind {
	case "choice":
		a.Choice = o.Field("choice")
		if !choiceValue(a.Choice) {
			r.fail("%s.choice must be a string or boolean", field)
		}
		a.Probabilities = r.openAIProbabilities(o.Field("probabilities"), field+".probabilities", false)
	case "score":
		a.Probabilities = r.openAIProbabilities(o.Field("probabilities"), field+".probabilities", true)
		a.Score = r.finiteNumber(o.Field("score"), field+".score")
		for _, item := range a.Probabilities {
			if item.Label != nil {
				if a.Legend == nil {
					a.Legend = jsonx.NewObject()
				}
				a.Legend.Set(item.Value.(jsonx.Number).String(), *item.Label)
			}
		}
	default:
		r.fail("answers[%d].type %s is not supported", i, jsonText(o.Field("type")))
	}
	return a
}

func ParseResponse(p Protocol, body *jsonx.Object) (*Response, error) {
	res := &Response{Raw: body, Usage: parseUsage(p, body)}
	var r reader
	if model, ok := body.String("model"); ok && p != gemini {
		res.Model = &model
	}
	switch p {
	case openAI:
		answers := r.array(body.Field("answers"), "answers")
		if r.err != nil {
			return nil, r.err
		}
		for i, v := range answers.All() {
			res.Answers = append(res.Answers, r.openAIAnswer(i, v))
			if r.err != nil {
				return nil, r.err
			}
		}
	case systemOne, gemini:
		answers, ok := body.Object("answers")
		if p == gemini {
			f, _ := body.Object("prompt_feedback")
			reason := r.optionalString(f.Field("block_reason"), "prompt_feedback.block_reason")
			if r.err != nil {
				return nil, r.err
			}
			if reason != nil {
				if body.Field("answers") != jsonx.Undefined && (!ok || answers.Len() != 0) {
					return nil, fmt.Errorf("answers must be empty when prompt_feedback.block_reason is set")
				}
				msg := r.optionalString(f.Field("block_reason_message"), "prompt_feedback.block_reason_message")
				if r.err != nil {
					return nil, r.err
				}
				res.Blocked = &Block{*reason, msg}
				return res, nil
			}
		}
		if !ok {
			return nil, fmt.Errorf("answers must be an object keyed by question name")
		}
		for name, v := range answers.All() {
			res.Answers = append(res.Answers, r.mapAnswer(p, name, v))
			if r.err != nil {
				return nil, r.err
			}
		}
	default:
		return nil, unhandled(p)
	}
	return res, nil
}
