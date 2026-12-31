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
)

var (
	ChatTargetRequest                = common.GatewayTargetRequest.With(common.Candidate.Required())
	ChatAnthropicTargetRequest       = ChatTargetRequest.With(core.AnthropicBeta.Required())
	ChatOpenAIResponsesTargetRequest = ChatTargetRequest.With(core.Action.Required())
)

type TargetPicker struct{ preference []core.ProtocolOp }

func ChatTargetPicker(preference []core.ProtocolOp) TargetPicker { return TargetPicker{preference} }

// pickPreferredProtocol chooses native, then a configured available
// alternate, then the first remaining available protocol.
func pickPreferredProtocol(preference []core.ProtocolOp, options *j.Object, available func(core.ProtocolOp) bool) core.ProtocolOp {
	if len(preference) == 0 {
		return ""
	}
	native := preference[0]
	if available(native) {
		return native
	}
	configured, _ := options.String(string(native) + "TargetProtocol")
	for _, op := range preference[1:] {
		if op == core.ProtocolOp(configured) && available(op) {
			return op
		}
	}
	for _, op := range preference[1:] {
		if available(op) {
			return op
		}
	}
	return ""
}
func (p TargetPicker) find(model *j.Object) core.ProtocolOp {
	endpoints, _ := model.Object("endpoints")
	options, _ := model.Object("options")
	return pickPreferredProtocol(p.preference, options, func(op core.ProtocolOp) bool { return jsvalue.Truthy(endpoints.Field(string(op))) })
}
func (p TargetPicker) CanServe(model *j.Object) bool { return p.find(model) != "" }
func (p TargetPicker) Pick(model *j.Object) (core.ProtocolOp, error) {
	if k := p.find(model); k != "" {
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
