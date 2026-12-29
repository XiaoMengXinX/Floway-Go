package core

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/rerank"
)

// DecisionResponse is a decision response in the canonical format.
type DecisionResponse = decision.Response

// ParseDecisionResponse decodes the response of a decision target.
func ParseDecisionResponse(protocol decision.Protocol, body *jsonx.Object) (*DecisionResponse, error) {
	return decision.ParseResponse(protocol, body)
}

// ParseRerankResponse decodes the response of a rerank target.
func ParseRerankResponse(protocol rerank.Protocol, body jsonx.Value) (*rerank.Response, error) {
	return rerank.ParseResponse(protocol, body)
}
