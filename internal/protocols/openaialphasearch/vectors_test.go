package openaialphasearch_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaialphasearch"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	t.Parallel()
	testvec.Run(t, testvec.Handlers{
		"OPENAI_ALPHA_SEARCH_CONTEXT_SIZES":    func(c *testvec.Case) { c.Check(openaialphasearch.ContextSizes, nil) },
		"OPENAI_ALPHA_SEARCH_RESPONSE_LENGTHS": func(c *testvec.Case) { c.Check(openaialphasearch.ResponseLengths, nil) },
		"isOpenAIAlphaSearchContextSize": func(c *testvec.Case) {
			c.Check(openaialphasearch.IsContextSize(c.Arg(0)), nil)
		},
		"isOpenAIAlphaSearchResponseLength": func(c *testvec.Case) {
			c.Check(openaialphasearch.IsResponseLength(c.Arg(0)), nil)
		},
	})
}
