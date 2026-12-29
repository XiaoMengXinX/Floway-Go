package models

import (
	"net/http"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	testvec.RunWith(t, testvec.Options{Parallel: true}, testvec.Handlers{
		"user-agents": userAgentVector,
		"pi-catalog":  piVector,
		"omp-catalog": ompVector,
	})
}

func userAgentVector(c *testvec.Case) {
	if text(c.Raw, "symbol") == "isGeminiClient" {
		ua, goog, _ := strings.Cut(strings.TrimPrefix(text(c.Raw, "name"), "ua="), " goog=")
		h := make(http.Header)
		if ua != "null" {
			h.Set("user-agent", ua)
		}
		if goog != "null" {
			h.Set("x-goog-api-client", goog)
		}
		c.Check(IsGeminiClient(h), nil)
		return
	}
	ua, _ := c.Arg(0).(string)
	switch text(c.Raw, "symbol") {
	case "isPiUserAgent":
		c.Check(IsPiUserAgent(ua), nil)
	case "isOmpUserAgent":
		c.Check(IsOmpUserAgent(ua), nil)
	default:
		c.Fatal("unexpected user agent vector")
	}
}

func fixture(raw string) *jsonx.Object {
	v, err := jsonx.Parse(raw)
	if err != nil {
		panic(err)
	}
	return v.(*jsonx.Object)
}

// The catalog-level vectors supply case descriptions and golden outputs.
// Supply the model inputs here independently of the expected responses.
func piVector(c *testvec.Case) {
	m := fixture(`{"id":"model","display_name":"Model","kind":"generation","endpoints":{"openaiChatCompletions":{}},"limits":{"max_context_window_tokens":200000,"max_output_tokens":32000}}`)
	models := jsonx.NewArray(m)
	provider := "p"
	setReasoning := func(raw string) { m.Set("generation", jsonx.NewObject(jsonx.M("reasoning", fixture(raw)))) }
	switch text(c.Raw, "name") {
	case "text only defaults":
		provider = "floway"
	case "image + audio inputs filter audio":
		provider = "floway"
		m.Set("generation", fixture(`{"modalities":{"input":["text","audio","image"],"output":["text"]}}`))
	case "audio-only input is dropped":
		m.Set("generation", fixture(`{"modalities":{"input":["audio"],"output":["text"]}}`))
	case "embedding dropped":
		m.Set("kind", "embedding")
		m.Set("endpoints", fixture(`{"openaiEmbeddings":{}}`))
	case "image-output generation dropped":
		m.Set("generation", fixture(`{"modalities":{"input":["text"],"output":["image"]}}`))
	case "named efforts":
		setReasoning(`{"effort":{"supported":["low","medium","high"],"default":"medium"}}`)
	case "can_disable":
		setReasoning(`{"can_disable":true,"effort":{"supported":["high","max"],"default":"high"}}`)
	case "open-string efforts":
		setReasoning(`{"effort":{"supported":["fast","balanced","deep"],"default":"balanced"}}`)
	case "too many efforts":
		setReasoning(`{"effort":{"supported":["a","b","c","d","e","f","g"],"default":"a"}}`)
	case "budget tokens clamps":
		setReasoning(`{"can_disable":true,"budget_tokens":{"min":4096,"max":10000}}`)
	case "adaptive":
		setReasoning(`{"can_disable":true,"adaptive":true}`)
	case "adaptive: strips /v1 baseUrl":
		setReasoning(`{"adaptive":true}`)
	case "budget min only fits":
		setReasoning(`{"budget_tokens":{"min":1024}}`)
		m.Set("limits", fixture(`{"max_output_tokens":10000}`))
	case "budget does not fit":
		setReasoning(`{"budget_tokens":{"min":31000}}`)
	case "budget adaptive":
		setReasoning(`{"adaptive":true,"budget_tokens":{"min":2048,"max":8192}}`)
	case "effort + adaptive (effortOverrides omitted)":
		setReasoning(`{"adaptive":true,"effort":{"supported":["high"],"default":"high"}}`)
	case "effort + budget (effortOverrides emitted)":
		setReasoning(`{"effort":{"supported":["low","high"],"default":"high"},"budget_tokens":{"min":1024,"max":8192}}`)
	case "pricing tiers":
		m.Set("pricing", fixture(`{"entries":[
 {"rates":{"input_tokens":"0.000003","output_tokens":"0.000015","input_cache_read_tokens":"0.0000003","input_cache_write_tokens":"0.00000375"}},
 {"selector":{"inputTokens":{"operator":"gte","value":300000}},"rates":{"input_tokens":"0.000009","output_tokens":"0.000015","input_cache_read_tokens":"0.0000003","input_cache_write_tokens":"0.00000375"}},
 {"selector":{"serviceTier":"priority"},"rates":{}},
 {"selector":{"inputTokens":{"operator":"gt","value":200000}},"rates":{"input_tokens":"0.000006","output_tokens":"0.000015","input_cache_read_tokens":"0.0000003","input_cache_write_tokens":"0.00000375"}}]}`))
	case "pricing serviceTier only (no base entry) throws":
		m.Set("pricing", fixture(`{"entries":[{"selector":{"serviceTier":"priority"},"rates":{}}]}`))
	case "pricing invalid rate":
		m.Set("pricing", fixture(`{"entries":[{"rates":{"input_tokens":"invalid"}}]}`))
	case "display_name empty falls back to id":
		m.Set("display_name", "")
	case "limits absent defaults":
		m.Set("limits", jsonx.NewObject())
	case "max_prompt only":
		m.Set("limits", fixture(`{"max_prompt_tokens":65536}`))
	case "completions-only is not text chat":
		m.Set("endpoints", fixture(`{"openaiCompletions":{}}`))
	case "empty list":
		models = jsonx.NewArray()
	default:
		c.Fatal("unknown Pi case")
	}
	c.Check(ToPiCatalog(models, "https://gateway.example/v1", provider))
}

func ompVector(c *testvec.Case) {
	if text(c.Raw, "symbol") == "toOmpModel" {
		c.Check(ToOmpModel(testvec.Arg[*jsonx.Object](c, 0), testvec.Arg[string](c, 1)))
		return
	}
	m := fixture(`{"id":"operator-alias","display_name":"Operator Alias","kind":"generation","endpoints":{"openaiChatCompletions":{}},
 "limits":{"max_context_window_tokens":128000,"max_output_tokens":16384},
 "generation":{"modalities":{"input":["text","image"],"output":["text"]},"reasoning":{"effort":{"supported":["low","medium","high"],"default":"medium"}}},
 "pricing":{"entries":[{"rates":{"input_tokens":"0.000002","output_tokens":"0.000008","input_cache_read_tokens":"0.0000002"}}]}}`)
	models := jsonx.NewArray(m)
	url := "https://gateway.example/gateway"
	budget := func(tokens int64, raw string) {
		object(m, "limits").Set("max_output_tokens", jsonx.Int(tokens))
		m.Set("generation", jsonx.NewObject(jsonx.M("reasoning", jsonx.NewObject(jsonx.M("budget_tokens", fixture(raw))))))
	}
	switch text(c.Raw, "name") {
	case "mixed kinds":
		for _, raw := range []string{
			`{"id":"embedding","kind":"embedding","endpoints":{"openaiEmbeddings":{}}}`,
			`{"id":"image","kind":"generation","endpoints":{"openaiImagesGenerations":{}}}`,
			`{"id":"nano-banana-3","kind":"generation","endpoints":{"geminiGenerateContent":{}},"generation":{"modalities":{"input":["text","image"],"output":["image"]}}}`,
			`{"id":"ignored","kind":"rerank"}`,
		} {
			item := fixture(raw)
			for _, k := range []string{"display_name", "limits", "pricing"} {
				item.Set(k, m.Field(k))
			}
			models.Append(item)
		}
	case "budget model url and presets":
		budget(12000, `{"min":1000,"max":1100}`)
	case "budget min exceeds output buffer":
		budget(12000, `{"min":8001}`)
	case "budget equal to output buffer boundary (maxTokens-4000=1024)":
		budget(5024, `{"min":1024}`)
	case "budget just below boundary throws":
		budget(5023, `{}`)
	case "reasoning without effort / budget / adaptive":
		m.Set("generation", fixture(`{"reasoning":{"can_disable":true}}`))
	case "adaptive + effort: payloadRemovals empty":
		m.Set("generation", fixture(`{"reasoning":{"adaptive":true,"effort":{"supported":["high"],"default":"high"}}}`))
	case "empty catalog":
		models = jsonx.NewArray()
	case "gateway url with trailing /v1 for openai-responses chat":
		url = "https://gateway.example/v1"
	default:
		c.Fatal("unknown OMP case")
	}
	c.Check(ToOmpCatalog(jsonx.NewObject(jsonx.M("data", models)), url, "floway"))
}
