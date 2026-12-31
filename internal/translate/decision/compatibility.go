package decision

import (
	"fmt"
	"regexp"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func (c Content) stateParts() []Part {
	if c.Kind == "json" {
		return c.Images
	}
	return c.Parts
}

var httpURL = regexp.MustCompile(`^[hH][tT][tT][pP][sS]?://`)

func openAIMediaIncompatibility(p Part, i int) string {
	if p.Type != "image" {
		return p.Type + " evidence cannot reach an OpenAI Decisions target"
	}
	if uri, ok := p.Source.String("uri"); ok && !httpURL.MatchString(uri) {
		return fmt.Sprintf("image %d must be a base64 data URL or an HTTP(S) URL to reach an OpenAI Decisions target", i)
	}
	return ""
}

func mediaIncompatibility(target Protocol, parts []Part) string {
	for i, p := range parts {
		if p.Type == "text" || p.Type == "json" {
			continue
		}
		var reason string
		switch target {
		case systemOne:
			_, _, reason = systemOneAsset(p, i)
		case openAI:
			reason = openAIMediaIncompatibility(p, i)
		case gemini:
			if uri, ok := p.Source.String("uri"); ok && !httpURL.MatchString(uri) {
				return fmt.Sprintf("%s URI %s cannot reach a Gemini Decisions target", p.Type, jsonx.Quote(uri))
			}
		}
		if reason != "" {
			return reason
		}
	}
	return ""
}

func (q Question) choiceKeyCollision(label string) string {
	seen := map[string]bool{}
	for _, opt := range q.Options {
		key := common.StringOf(opt.Value)
		if seen[key] {
			return fmt.Sprintf("choice question %s has values that collapse to the same %s", q.Name, label)
		}
		seen[key] = true
	}
	return ""
}

func (q Question) geminiIncompatibility() string {
	if !geminiQuestionKey.MatchString(q.Name) {
		return fmt.Sprintf("question name %s is not a Gemini question key", jsonx.Quote(q.Name))
	}
	if q.Instructions == nil {
		return fmt.Sprintf("question %s has no instructions, which Gemini Decisions requires", q.Name)
	}
	for _, p := range q.Instructions.Parts {
		if p.Type != "text" && p.Type != "json" {
			return fmt.Sprintf("question %s has %s instructions, which Gemini Decisions cannot express", q.Name, p.Type)
		}
	}
	if reason := q.choiceKeyCollision("Gemini option ID"); reason != "" {
		return reason
	}
	for _, opt := range q.Options {
		key := common.StringOf(opt.Value)
		if !geminiOptionKey(key) {
			return fmt.Sprintf("choice question %s has option %s, which is not a Gemini option ID", q.Name, jsonx.Quote(key))
		}
	}
	for _, l := range q.Levels {
		if geminiText(l.entry()) == "" {
			return fmt.Sprintf("score question %s has an empty level, which Gemini Decisions rejects", q.Name)
		}
	}
	return ""
}

// Incompatibility returns an empty reason if the target can carry the request.
func Incompatibility(target Protocol, req *Request) (string, error) {
	if req.SourceProtocol != "" && target == req.SourceProtocol {
		return "", nil
	}
	if len(req.UncarriedAssetReferences) > 0 {
		ref := req.UncarriedAssetReferences[0]
		return fmt.Sprintf("question %s references the image asset %s, which only System One can express", ref.Question, jsonx.Quote(ref.Reference)), nil
	}
	switch target {
	case gemini:
		if len(req.Questions) > geminiQuestionMax {
			return fmt.Sprintf("the request has %d questions, and Gemini Decisions allows at most %d", len(req.Questions), geminiQuestionMax), nil
		}
		if req.State.Kind == "text" && req.State.Value == "" {
			return "empty text input cannot reach a Gemini Decisions target", nil
		}
		if reason := mediaIncompatibility(target, req.State.stateParts()); reason != "" {
			return reason, nil
		}
		for _, q := range req.Questions {
			if reason := q.geminiIncompatibility(); reason != "" {
				return reason, nil
			}
		}
		return "", nil
	case openAI:
		for _, q := range req.Questions {
			if q.Type == "noul" && q.Criteria != nil {
				return fmt.Sprintf("question %s defines noul criteria, which OpenAI Decisions cannot express", q.Name), nil
			}
			if len(q.Levels) > scoreMax {
				return fmt.Sprintf("score question %s has %d levels, and OpenAI Decisions allows at most %d", q.Name, len(q.Levels), scoreMax), nil
			}
		}
	case systemOne:
		for _, q := range req.Questions {
			if reason := q.choiceKeyCollision("System One label"); reason != "" {
				return reason, nil
			}
			if q.Instructions != nil {
				if reason := mediaIncompatibility(target, q.Instructions.Parts); reason != "" {
					return reason, nil
				}
			}
		}
	default:
		return "", unhandled(target)
	}
	return mediaIncompatibility(target, req.State.stateParts()), nil
}
