package chatcommon

import (
	"strings"
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	tv "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func parse(t testing.TB, s string) any {
	t.Helper()
	v, err := j.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func obj(t testing.TB, s string) *j.Object { return parse(t, s).(*j.Object) }

func TestVectors(t *testing.T) {
	t.Parallel()
	parallel := func(handler func(*tv.Case)) func(*tv.Case) {
		return func(c *tv.Case) { c.TB.(*testing.T).Parallel(); handler(c) }
	}
	// Roundtrip cases refer to the preceding encode case.
	var encoded string
	tv.Run(t, tv.Handlers{
		"alias-rules":        parallel(testAlias),
		"first-output-token": parallel(testToken),
		"affinity":           parallel(testAffinity),
		"misc":               parallel(testMisc),
		"base64url-json": func(c *tv.Case) {
			name := text(c.Raw, "name")
			switch {
			case strings.HasPrefix(name, "encode "):
				var err error
				encoded, err = EncodeBase64URLJSON(parse(c, strings.TrimPrefix(name, "encode ")))
				c.Check(encoded, err)
			case name == "decode roundtrip of encode above":
				c.Check(DecodeBase64URLJSON(encoded), nil)
			default:
				c.Check(DecodeBase64URLJSON(parse(c, strings.TrimPrefix(name, "decode ")).(string)), nil)
			}
		},
	})
}

var aliasBodies = map[string]string{
	"chat body":                             `{"model":"m","messages":[],"reasoning_effort":"old","temperature":1}`,
	"responses body":                        `{"model":"m","input":[],"reasoning":{"summary":"auto","effort":"old"},"text":{"format":"x"}}`,
	"anthropic full body":                   `{"model":"m","messages":[],"thinking":{"type":"enabled","budget_tokens":1024,"display":"summarized"},"output_config":{"effort":"low","format":"x"},"service_tier":"priority","speed":"standard"}`,
	"anthropic no thinking/output_config":   `{"model":"m","messages":[]}`,
	"anthropic thinking disabled":           `{"model":"m","messages":[],"thinking":{"type":"disabled"}}`,
	"anthropic output_config only format":   `{"model":"m","output_config":{"format":"x"}}`,
	"anthropic adaptive thinking":           `{"model":"m","thinking":{"type":"adaptive"}}`,
	"anthropic enabled thinking no display": `{"model":"m","thinking":{"type":"enabled","budget_tokens":500}}`,
	"gemini empty":                          `{"model":"m","contents":[]}`,
	"gemini existing thinking":              `{"model":"m","generationConfig":{"thinkingConfig":{"thinkingBudget":1000,"includeThoughts":true},"temperature":0.5}}`,
	"gemini existing level":                 `{"model":"m","generationConfig":{"thinkingConfig":{"thinkingLevel":"LOW"}}}`,
}

func testAlias(c *tv.Case) {
	apply := map[string]func(*j.Object, *j.Object) (*j.Object, error){
		"applyRulesToAnthropicMessages":     ApplyRulesToAnthropicMessages,
		"applyRulesToGeminiGenerateContent": ApplyRulesToGeminiGenerateContent,
		"applyRulesToOpenAIResponses":       ApplyRulesToOpenAIResponses,
		"applyRulesToOpenAIChatCompletions": ApplyRulesToOpenAIChatCompletions,
	}[text(c.Raw, "symbol")]
	key, rules, ok := strings.Cut(text(c.Raw, "name"), ", rules ")
	if !ok {
		body := j.NewObject()
		got, err := apply(body, j.NewObject())
		c.Check(got == body, err)
		return
	}
	body := obj(c, aliasBodies[key])
	got, err := apply(body, obj(c, rules))
	c.Check(got, err)
	if !j.Equal(body, obj(c, aliasBodies[key])) {
		c.Error("body mutated")
	}
	if rules == "{}" && got != body {
		c.Error("no-op cloned body")
	}
}

func testMisc(c *tv.Case) {
	plain := obj(c, `{"a":1}`)
	slots := OpaqueBlobAffinitySlots{"s": {Compatibility: obj(c, `{"key":"k"}`)}}
	marked := WithOpaqueBlobAffinity(plain, slots)
	switch text(c.Raw, "name") {
	case "has plain":
		c.Check(HasOpaqueBlobAffinity(plain), nil)
	case "has with slots":
		c.Check(HasOpaqueBlobAffinity(marked), nil)
	case "with keeps props and copies":
		c.Check(j.NewObject(j.M("out", marked), j.M("same", plain == marked), j.M("has", HasOpaqueBlobAffinity(marked))), nil)
	case "read slots":
		v := ReadOpaqueBlobAffinitySlots(marked)["s"]
		b, err := j.Encode(j.NewObject(j.M("s", j.NewObject(j.M("compatibility", v.Compatibility)))))
		c.Check(string(b), err)
	case "read slots from plain":
		if ReadOpaqueBlobAffinitySlots(plain) != nil {
			c.Fatal("unexpected slots")
		}
		c.Check(nil, nil)
	case "strip identity when absent":
		c.Check(StripOpaqueBlobAffinity(plain) == plain, nil)
	case "strip removes symbol":
		stripped := StripOpaqueBlobAffinity(marked)
		c.Check(j.NewObject(j.M("c", stripped), j.M("has", HasOpaqueBlobAffinity(stripped))), nil)
	default:
		var ua *string
		if s, ok := c.Arg(2).(string); ok {
			ua = &s
		}
		c.Check(ShouldSerializeStreamItems(tv.Arg[string](c, 0), core.ProtocolOp(tv.Arg[string](c, 1)), ua), nil)
	}
}

func TestTargetAndOverlay(t *testing.T) {
	t.Parallel()
	picker := ChatTargetPicker([]core.ProtocolOp{core.AnthropicMessages, core.OpenAIResponses})
	model := obj(t, `{"endpoints":{"anthropicMessages":{},"openaiResponses":true}}`)
	if k, err := picker.Pick(model); err != nil || k != core.AnthropicMessages || !picker.CanServe(model) {
		t.Fatal(k, err)
	}
	if _, err := picker.Pick(nil); err == nil || picker.CanServe(nil) || err.Error() != "chatTargetPicker.pick called on a candidate the picker rejects — filter via canServe first" {
		t.Fatal(err)
	}
	b := obj(t, aliasBodies["responses body"])
	out, err := ApplyRulesToOpenAIResponses(b, obj(t, `{"reasoning":{"effort":"low"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if out == b || object(out, "reasoning") == object(b, "reasoning") || object(out, "text") != object(b, "text") {
		t.Fatal("overlay reference identity")
	}
	if s, err := EncodeBase64URLJSON(j.Undefined); err != nil || s != "" {
		t.Fatal(s, err)
	}
	if !j.IsRawNumber(DecodeBase64URLJSON("MS4w")) {
		t.Fatal("raw number lost")
	}
}
