package decision

import (
	"fmt"
	"math"
	"math/big"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func (usage Usage) render(p Protocol) *jsonx.Object {
	out := jsonx.NewObject()
	put := func(o *jsonx.Object, key string, n *float64) {
		if n != nil {
			o.Set(key, jsonx.Float(*n))
		}
	}
	if p == gemini {
		put(out, "total_input_tokens", usage.InputTokens)
		put(out, "total_cached_tokens", usage.CachedTokens)
		put(out, "total_output_tokens", usage.OutputTokens)
	} else {
		put(out, "input_tokens", usage.InputTokens)
		if p == openAI && (usage.CachedTokens != nil || usage.CacheWriteTokens != nil) {
			d := jsonx.NewObject()
			put(d, "cached_tokens", usage.CachedTokens)
			put(d, "cache_write_tokens", usage.CacheWriteTokens)
			out.Set("input_tokens_details", d)
		}
		put(out, "output_tokens", usage.OutputTokens)
	}
	return out
}

func decimalComplement(p float64) float64 {
	if p <= 0 {
		return 1
	}
	if p >= 1 {
		return 1 - p
	}
	// Subtract the shortest decimal representation before rounding to binary.
	decimal, _ := new(big.Rat).SetString(jsonx.FormatFloat(p))
	n, _ := decimal.Sub(big.NewRat(1, 1), decimal).Float64()
	return n
}

func (a Answer) openAIValue() *jsonx.Object {
	o := jsonx.NewObject(jsonx.M("type", openAIType(a.Type)), jsonx.M("name", a.Name))
	switch a.Type {
	case "refusal":
		return o
	case "noul":
		o.Set("probability", a.Noul)
		return o
	case "choice":
		o.Set("choice", a.Choice)
	case "score":
		o.Set("score", a.Score)
	}
	o.Set("confidence", a.Confidence)
	probs := jsonx.NewArray()
	for _, b := range a.Probabilities {
		entry := jsonx.NewObject(jsonx.M("value", b.Value))
		if b.Label != nil {
			entry.Set("label", *b.Label)
		}
		entry.Set("probability", b.Probability)
		probs.Append(entry)
	}
	o.Set("probabilities", probs)
	return o
}

func (a Answer) mappedValue(p Protocol) (*jsonx.Object, error) {
	o := jsonx.NewObject(jsonx.M("type", a.Type))
	switch a.Type {
	case "refusal":
		dialect := "System One"
		if p == gemini {
			dialect = "Gemini Decisions"
		}
		return nil, fmt.Errorf("answers.%s is a refusal, which %s cannot express", a.Name, dialect)
	case "noul":
		o.Set("noul", a.Noul)
		if p == gemini {
			n := a.Noul.Float64()
			o.Set("confidence", jsonx.Float(math.Max(n, decimalComplement(n))))
		}
		return o, nil
	case "choice":
		o.Set("choice", common.StringOf(a.Choice))
	case "score":
		o.Set("score", a.Score)
	}
	o.Set("confidence", a.Confidence)
	probs := jsonx.NewObject()
	legend := a.Legend
	if p == gemini && a.Type == "score" {
		legend = jsonx.NewObject()
	}
	for _, b := range a.Probabilities {
		key := common.StringOf(b.Value)
		probs.Set(key, b.Probability)
		if p == gemini && a.Type == "score" {
			if value := a.Legend.Field(key); value != nil && value != jsonx.Undefined {
				legend.Set(key, geminiText(value))
			} else if b.Label != nil {
				legend.Set(key, *b.Label)
			}
		}
	}
	o.Set("probabilities", probs)
	if legend != nil {
		o.Set("legend", legend)
	}
	return o, nil
}

func (b Block) promptError(p Protocol) error {
	dialect := "System One"
	if p == openAI {
		dialect = "OpenAI Decisions"
	}
	detail := b.Reason
	if b.Message != nil {
		detail += ": " + *b.Message
	}
	return fmt.Errorf("the upstream blocked the prompt under its input policy (%s), which %s cannot express", detail, dialect)
}

func RenderResponse(p Protocol, res *Response) (*jsonx.Object, error) {
	if p != gemini && p != openAI && p != systemOne {
		return nil, unhandled(p)
	}
	body := jsonx.NewObject()
	if res.Model != nil && p != gemini {
		body.Set("model", *res.Model)
	}
	if b := res.Blocked; b != nil {
		if p != gemini {
			return nil, b.promptError(p)
		}
		feedback := jsonx.NewObject(jsonx.M("block_reason", b.Reason))
		if b.Message != nil {
			feedback.Set("block_reason_message", *b.Message)
		}
		body.Set("answers", jsonx.NewObject())
		body.Set("prompt_feedback", feedback)
	} else if p == openAI {
		answers := jsonx.NewArray()
		for _, a := range res.Answers {
			answers.Append(a.openAIValue())
		}
		body.Set("answers", answers)
	} else {
		answers := jsonx.NewObject()
		for _, a := range res.Answers {
			value, err := a.mappedValue(p)
			if err != nil {
				return nil, err
			}
			answers.Set(a.Name, value)
		}
		body.Set("answers", answers)
	}
	if u := res.Usage.render(p); u.Len() != 0 {
		body.Set("usage", u)
	}
	return body, nil
}
