package decision_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
)

func number(o *object, key string) jsonx.Number { n, _ := o.Number(key); return n }
func response(o *object) *decision.Response {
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
		r.Blocked = &decision.Block{Reason: str(b, "reason"), Message: optional(b, "message")}
	}
	for _, v := range array(o, "answers").All() {
		x := v.(*object)
		a := decision.Answer{
			Type:       str(x, "type"),
			Name:       str(x, "name"),
			Noul:       number(x, "noul"),
			Score:      number(x, "score"),
			Choice:     get(x, "choice"),
			Confidence: number(x, "confidence"),
			Legend:     obj(x, "legend"),
		}
		for _, v := range array(x, "probabilities").All() {
			p := v.(*object)
			a.Probabilities = append(a.Probabilities, decision.Probability{Value: get(p, "value"), Label: optional(p, "label"), Probability: number(p, "probability")})
		}
		r.Answers = append(r.Answers, a)
	}
	return r
}

func responseValue(r *decision.Response, err error) (any, error) {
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

func mapObject(d *testvec.Decoder, m *object) (any, error) {
	v, err := d.Decode(m.Field("$map"))
	if err != nil {
		return nil, err
	}
	o := jsonx.NewObject()
	for _, v := range v.(*jsonx.Array).All() {
		pair := v.(*jsonx.Array)
		o.Set(pair.At(0).(string), pair.At(1))
	}
	return o, nil
}

func protocol(c *testvec.Case) decision.Protocol { return decision.Protocol(testvec.Arg[string](c, 0)) }
func TestVectors(t *testing.T) {
	t.Parallel()
	testvec.RunWith(t, testvec.Options{Parallel: true, Markers: testvec.Markers{"$map": mapObject}}, testvec.Handlers{
		"parseDecisionRequest": func(c *testvec.Case) { c.Check(requestValue(decision.ParseRequest(protocol(c), c.JSArg(1)))) },
		"parseSystemOneMultipartRequest": func(c *testvec.Case) {
			c.Check(requestValue(decision.ParseSystemOneMultipartRequest(multipart(testvec.Arg[*jsonx.Array](c, 0)))))
		},
		"decisionRequestIncompatibility": func(c *testvec.Case) {
			text, err := decision.Incompatibility(protocol(c), request(testvec.Arg[*object](c, 1)))
			if text == "" {
				c.Check(nil, err)
			} else {
				c.Check(text, err)
			}
		},
		"serializeDecisionRequest": func(c *testvec.Case) {
			c.Check(decision.SerializeRequest(protocol(c), testvec.Arg[string](c, 1), request(testvec.Arg[*object](c, 2))))
		},
		"parseDecisionResponse": func(c *testvec.Case) {
			c.Check(responseValue(decision.ParseResponse(protocol(c), testvec.Arg[*object](c, 1))))
		},
		"renderDecisionResponse": func(c *testvec.Case) {
			c.Check(decision.RenderResponse(protocol(c), response(testvec.Arg[*object](c, 1))))
		},
	})
}

func TestSystemOneTopLevelKeys(t *testing.T) {
	t.Parallel()
	question := jsonx.NewObject(jsonx.M("type", "noul"), jsonx.M("instructions", "i"))
	body := jsonx.NewObject(jsonx.M("model", "m"), jsonx.M("state", "s"), jsonx.M("questions", jsonx.NewObject(jsonx.M("q", question))))
	_, req, err := decision.ParseRequest("typesafe-systemone", body)
	if err != nil || req.Raw != body {
		t.Fatalf("parse failed to retain the body: %v", err)
	}
	copy := body.ShallowCopy()
	copy.Set("stream", nil)
	if _, _, err := decision.ParseRequest("typesafe-systemone", copy); err == nil || err.Error() != "System One does not support stream" {
		t.Fatalf("unexpected error for stream: %v", err)
	}
}

func TestSystemOneImageData(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mime     string
		accepted bool
	}{
		{"IMAGE/JpG", true},
		{"İmage/jpeg", false},
	} {
		t.Run(tc.mime, func(t *testing.T) {
			t.Parallel()
			data := jsonx.FromUTF16([]uint16{0xd83d, 0xfeff, 0x20, 0xde00})
			source := jsonx.NewObject(jsonx.M("data", data), jsonx.M("mimeType", tc.mime))
			req := &decision.Request{
				SourceProtocol: "gemini-decisions",
				State:          decision.Content{Kind: "parts", Parts: []decision.Part{{Type: "image", Source: source}}},
				Questions:      []decision.Question{{Type: "noul", Name: "q"}},
			}
			body, err := decision.SerializeRequest("typesafe-systemone", "m", req)
			if !tc.accepted {
				if err == nil || err.Error() != "image 0 must be png or jpg to reach a System One target" {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			asset := obj(obj(body, "assets"), "image-0")
			if asset.Field("data_base64") != "😀" || asset.Field("format") != "jpeg" {
				t.Fatalf("unexpected asset: %v", asset)
			}
		})
	}
}
