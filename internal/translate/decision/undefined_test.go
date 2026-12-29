package decision_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
)

func TestUndefinedInput(t *testing.T) {
	t.Parallel()
	for protocol, key := range map[decision.Protocol]string{
		"typesafe-systemone": "state", "openai-decisions": "input", "gemini-decisions": "input",
	} {
		body := jsonx.NewObject(jsonx.M("model", "m"))
		body.Define(key, jsonx.Undefined)
		if _, _, err := decision.ParseRequest(protocol, body); err == nil || err.Error() != key+" is required" {
			t.Errorf("%s: got %v", protocol, err)
		}
	}
}

func TestSystemOneUndefinedMembers(t *testing.T) {
	t.Parallel()
	criteria := jsonx.NewObject()
	criteria.Define("true", jsonx.Undefined)
	question := jsonx.NewObject(jsonx.M("type", "noul"), jsonx.M("criteria", criteria))
	question.Define("instructions", jsonx.Undefined)
	body := jsonx.NewObject(jsonx.M("model", "m"), jsonx.M("state", "s"),
		jsonx.M("questions", jsonx.NewObject(jsonx.M("q", question))))
	body.Define("assets", jsonx.Undefined)
	_, req, err := decision.ParseRequest("typesafe-systemone", body)
	if err != nil {
		t.Fatal(err)
	}
	if q := req.Questions[0]; q.Instructions != nil || q.Criteria == nil || q.Criteria.Len() != 0 {
		t.Fatalf("unexpected question: %+v", q)
	}
	asset := jsonx.NewObject(jsonx.M("data_base64", "X"))
	asset.Define("type", jsonx.Undefined)
	asset.Define("part", jsonx.Undefined)
	body.Set("assets", jsonx.NewObject(jsonx.M("s", asset)))
	_, req, err = decision.ParseRequest("typesafe-systemone", body)
	if err != nil || len(req.State.Parts) != 1 || req.State.Parts[0].Source.Field("data") != "X" {
		t.Fatalf("asset reference: %+v, %v", req, err)
	}
}

func TestGeminiUndefinedMembers(t *testing.T) {
	t.Parallel()
	inline := jsonx.NewObject(jsonx.M("type", "image"), jsonx.M("data", "X"), jsonx.M("mime_type", "image/png"))
	inline.Define("uri", jsonx.Undefined)
	link := jsonx.NewObject(jsonx.M("type", "image"), jsonx.M("uri", "https://example.org"))
	link.Define("data", jsonx.Undefined)
	question := jsonx.NewObject(jsonx.M("type", "noul"), jsonx.M("instructions", "i"))
	body := jsonx.NewObject(jsonx.M("model", "m"), jsonx.M("input", jsonx.NewArray(inline, link)),
		jsonx.M("questions", jsonx.NewObject(jsonx.M("q", question))))
	_, req, err := decision.ParseRequest("gemini-decisions", body)
	if err != nil || len(req.State.Parts) != 2 || req.State.Parts[0].Source.Field("data") != "X" || req.State.Parts[1].Source.Field("uri") != link.Field("uri") {
		t.Fatalf("media input: %+v, %v", req, err)
	}
	blocked := jsonx.NewObject(jsonx.M("prompt_feedback", jsonx.NewObject(jsonx.M("block_reason", "X"))))
	blocked.Define("answers", jsonx.Undefined)
	response, err := decision.ParseResponse("gemini-decisions", blocked)
	if err != nil || response.Blocked == nil || response.Blocked.Reason != "X" {
		t.Fatalf("blocked response: %+v, %v", response, err)
	}
}

func TestGeminiUndefinedScoreLegend(t *testing.T) {
	t.Parallel()
	legend := jsonx.NewObject()
	legend.Define("1", jsonx.Undefined)
	probabilities := jsonx.NewObject(jsonx.M("1", jsonx.Int(1)))
	score := jsonx.NewObject(jsonx.M("type", "score"), jsonx.M("score", jsonx.Int(1)), jsonx.M("confidence", jsonx.Int(1)),
		jsonx.M("legend", legend), jsonx.M("probabilities", probabilities))
	body := jsonx.NewObject(jsonx.M("answers", jsonx.NewObject(jsonx.M("q", score))))
	renderLegend := func() *object {
		t.Helper()
		response, err := decision.ParseResponse("typesafe-systemone", body)
		if err != nil {
			t.Fatal(err)
		}
		rendered, err := decision.RenderResponse("gemini-decisions", response)
		if err != nil {
			t.Fatal(err)
		}
		return obj(obj(obj(rendered, "answers"), "q"), "legend")
	}
	if got := renderLegend(); got == nil || got.Len() != 0 {
		t.Fatalf("expected an empty legend, got %v", got)
	}
	legend.Set("02", "two")
	legend.Define("2", jsonx.Undefined)
	probabilities.Set("02", jsonx.Int(0))
	if got := renderLegend(); got.Len() != 1 || got.Field("2") != "two" {
		t.Fatalf("unexpected legend: %v", got)
	}
}
