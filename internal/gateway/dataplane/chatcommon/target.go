// Package chatcommon implements shared chat pipeline stages and wire codecs.
package chatcommon

import (
	"encoding/base64"
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var (
	ChatTargetRequest                = common.GatewayTargetRequest.With(common.Candidate.Required())
	ChatAnthropicTargetRequest       = ChatTargetRequest.With(core.AnthropicBeta.Required())
	ChatOpenAIResponsesTargetRequest = ChatTargetRequest.With(core.Action.Required())
)

type TargetPicker struct{ preference []core.ProtocolOp }

func ChatTargetPicker(preference []core.ProtocolOp) TargetPicker { return TargetPicker{preference} }
func (p TargetPicker) find(endpoints shared.Endpoints) core.ProtocolOp {
	for _, key := range p.preference {
		if jsvalue.Truthy(endpoints.Field(string(key))) {
			return key
		}
	}
	return ""
}

func (p TargetPicker) CanServe(endpoints shared.Endpoints) bool { return p.find(endpoints) != "" }
func (p TargetPicker) Pick(endpoints shared.Endpoints) (core.ProtocolOp, error) {
	if k := p.find(endpoints); k != "" {
		return k, nil
	}
	return "", errors.New("chatTargetPicker.pick called on a candidate the picker rejects — filter via canServe first")
}

func EncodeBase64URLJSON(payload any) (string, error) {
	if payload == j.Undefined {
		return "", nil
	}
	b, err := j.Encode(payload)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func DecodeBase64URLJSON(s string) any {
	b, err := j.DecodeForgivingBase64URL(s)
	if err != nil {
		return nil
	}
	v, err := j.Parse(common.BufferedBodyText(protocol.BufferedHTTPBody{Kind: protocol.BodyBytes, Bytes: b}))
	if err != nil {
		return nil
	}
	return v
}
