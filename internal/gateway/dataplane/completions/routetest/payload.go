package routetest

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/rerank"
)

func payloadValue(v any) any {
	switch r := v.(type) {
	case *rerank.Request:
		o := fields("sourceProtocol", string(r.SourceProtocol), "raw", r.Raw, "query", r.Query, "documents", j.NewArray(r.Documents...))
		if r.TopN != nil {
			o.Set("topN", j.Int(*r.TopN))
		}
		if r.RankFields != nil {
			o.Set("rankFields", j.NewArray(r.RankFields...))
		}
		if r.ReturnDocuments != nil {
			o.Set("returnDocuments", *r.ReturnDocuments)
		}
		if r.MaxChunksPerDocument != nil {
			o.Set("maxChunksPerDocument", j.Int(*r.MaxChunksPerDocument))
		}
		if r.MaxTokensPerDocument != nil {
			o.Set("maxTokensPerDocument", j.Int(*r.MaxTokensPerDocument))
		}
		if r.Priority != nil {
			o.Set("priority", j.Int(*r.Priority))
		}
		if r.Truncation != nil {
			o.Set("truncation", *r.Truncation)
		}
		if r.MaxDocumentLength != nil {
			o.Set("maxDocumentLength", j.Int(*r.MaxDocumentLength))
		}
		if r.ReturnEmbeddings != nil {
			o.Set("returnEmbeddings", *r.ReturnEmbeddings)
		}
		return o
	case *decision.Request:
		questions := j.NewArray()
		for _, q := range r.Questions {
			o := fields("type", q.Type, "name", q.Name)
			if q.Instructions != nil {
				o.Set("instructions", content(*q.Instructions))
			}
			if q.Criteria != nil {
				o.Set("criteria", q.Criteria)
			}
			if q.Options != nil {
				options := j.NewArray()
				for _, option := range q.Options {
					e := fields("value", option.Value)
					if option.Description != nil {
						e.Set("description", option.Description)
					}
					options.Append(e)
				}
				o.Set("options", options)
			}
			if q.Levels != nil {
				levels := j.NewArray()
				for _, level := range q.Levels {
					e := fields("label", level.Label)
					if level.Description != nil {
						e.Set("description", level.Description)
					}
					levels.Append(e)
				}
				o.Set("levels", levels)
			}
			questions.Append(o)
		}
		out := fields("sourceProtocol", string(r.SourceProtocol), "raw", r.Raw, "state", content(r.State), "questions", questions)
		if r.SourceProtocol == "typesafe-systemone" {
			refs := j.NewArray()
			for _, ref := range r.UncarriedAssetReferences {
				refs.Append(fields("question", ref.Question, "reference", ref.Reference))
			}
			out.Set("uncarriedAssetReferences", refs)
		}
		return out
	}
	return v
}

func content(c decision.Content) *j.Object {
	parts := func(items []decision.Part) *j.Array {
		out := j.NewArray()
		for _, p := range items {
			o := fields("type", p.Type)
			switch p.Type {
			case "text":
				o.Set("text", p.Text)
			case "json":
				o.Set("data", p.Data)
			default:
				o.Set("source", p.Source)
			}
			out.Append(o)
		}
		return out
	}
	o := fields("kind", c.Kind)
	if c.Kind == "parts" {
		o.Set("parts", parts(c.Parts))
	} else {
		o.Set("value", c.Value)
	}
	if len(c.Images) > 0 {
		o.Set("images", parts(c.Images))
	}
	return o
}
