package geminigeneratecontent

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestGeminiMalformedFields(t *testing.T) {
	const partsError = "(content.parts ?? []).entries is not a function or its return value is not iterable"
	const iteration = "object is not iterable (cannot read property Symbol(Symbol.iterator))"
	const nullText = "Cannot read properties of null (reading 'text')"
	for _, tc := range []struct{ op, input, want string }{
		{"billing", `{"candidatesTokenCount":5,"candidatesTokensDetails":[null]}`, "Cannot read properties of null (reading 'tokenCount')"},
		{"billing", `{"candidatesTokenCount":5,"candidatesTokensDetails":[{"modality":2}]}`, "entry.modality?.toUpperCase is not a function"},
		{"sum", `{"candidatesTokensDetails":[null]}`, "Cannot read properties of null (reading 'modality')"},
		{"affinity", `{"contents":[null]}`, "Cannot read properties of null (reading 'role')"},
		{"affinity", `{"contents":[{"role":"model","parts":[null]}]}`, "Cannot read properties of null (reading 'thoughtSignature')"},
		{"affinity", `{"contents":{}}`, iteration},
		{"affinity", `{"contents":[{"role":"model","parts":{}}]}`, partsError},
		{"affinity", `{"contents":[{"role":"model","parts":1}]}`, partsError},
		{"affinity", `{"contents":[{"role":"model","parts":false}]}`, partsError},
		{"roles", `{"contents":[],"systemInstruction":{"parts":[null]}}`, nullText},
		{"roles", "{}", "Cannot read properties of undefined (reading '0')"},
		{"roles", `{"contents":null}`, "Cannot read properties of null (reading '0')"},
		{"collect", `{"candidates":[{"content":{"parts":[null,{"text":"b","thoughtSignature":"s"}]}}]}`, nullText},
	} {
		v, err := j.Parse(tc.input)
		if err != nil {
			t.Fatal(err)
		}
		o := as(v)
		switch tc.op {
		case "billing":
			_, err = billableUsage(o)
		case "sum":
			_, err = sumUsage(o, o)
		case "affinity":
			_, err = unwrapAffinity(o, nil)
		case "roles":
			_, err = applyRoles(o, j.NewObject(j.M("instructionRole", "user")))
		case "collect":
			_, err = coalesce(o)
		}
		if _, ok := err.(*j.TypeError); !ok || err.Error() != tc.want {
			t.Errorf("%s %s: got %v, want %s", tc.op, tc.input, err, tc.want)
		}
	}
}
func TestGeminiTokenDetails(t *testing.T) {
	for _, tc := range []struct {
		details any
		image   int
	}{{"x", 0}, {j.NewArray(j.NewObject(j.M("modality", "ımage"), j.M("tokenCount", j.Int(3)))), 3}} {
		b, err := billableUsage(j.NewObject(j.M("candidatesTokenCount", j.Int(5)), j.M("candidatesTokensDetails", tc.details)))
		if err != nil || number(b, "output") != 5-tc.image || number(b, "outputImage") != tc.image || has(b, "outputImage") != (tc.image > 0) {
			t.Fatalf("billing %v: %v %v", tc.details, b, err)
		}
	}
	u := j.NewObject(j.M("promptTokensDetails", j.NewArray(j.NewObject(j.M("modality", nil), j.M("tokenCount", j.Int(2))))))
	sum, err := sumUsage(u, u)
	if err != nil {
		t.Fatal(err)
	}
	a := arr(sum, "promptTokensDetails")
	if a.Len() != 1 || as(a.At(0)).Field("modality") != nil || number(as(a.At(0)), "tokenCount") != 4 {
		t.Fatal(sum)
	}
}
func TestGeminiStringToolConfig(t *testing.T) {
	payload := j.NewObject(j.M("tools", j.NewArray()), j.M("toolConfig", "x"))
	cfg := field(normalizeTools(payload, j.NewObject(j.M("emptyToolsToolChoiceNone", true))), "toolConfig")
	if str(cfg, "0") != "x" || str(field(cfg, "functionCallingConfig"), "mode") != "NONE" {
		t.Fatal(cfg)
	}
}

func TestMissingThoughtSignatures(t *testing.T) {
	call := fields("functionCall", fields("name", "f"))
	signed := with(call, "thoughtSignature", "real")
	input := fields("contents", j.NewArray(
		content("model", j.NewArray(fields("text", "a"), call, call)),
		content("model", j.NewArray(call, signed)),
		content("user", j.NewArray(call)),
		content("model", j.NewArray(with(call, "thoughtSignature", ""))),
		content("model", j.NewArray(fields("functionCall", nil))),
	))
	if got := fillMissingThoughtSignatures(input, fields("geminiGenerateContentMissingThoughtSignature", "omit")); got != input {
		t.Fatal("omit changed contents")
	}
	out := fillMissingThoughtSignatures(input, fields())
	if call.Has("thoughtSignature") {
		t.Fatal("mutated input")
	}
	for i, want := range [][]string{{"", "skip_thought_signature_validator", ""}, {"", "real"}, {""}, {"skip_thought_signature_validator"}, {"skip_thought_signature_validator"}} {
		parts := arr(as(arr(out, "contents").At(i)), "parts")
		for k, sig := range want {
			if got := str(as(parts.At(k)), "thoughtSignature"); got != sig {
				t.Errorf("content %d part %d: signature %q, want %q", i, k, got, sig)
			}
		}
	}
}
