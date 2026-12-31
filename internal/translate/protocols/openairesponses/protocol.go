// Package openairesponses translates requests and event streams between OpenAI Responses and the IR.
package openairesponses

import (
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

// Source serves clients speaking OpenAI Responses. Target uses Responses upstreams.
var (
	Source composition.SourceProtocol = source{}
	Target composition.TargetProtocol = target{}
)

type source struct{ options WriteOptions }
type target struct{}

func (source) Name() roundtrip.Protocol                                 { return roundtrip.OpenAIResponses }
func (target) Name() roundtrip.Protocol                                 { return roundtrip.OpenAIResponses }
func (source) Read(p *jsonx.Object) (*composition.SourceReading, error) { return ReadRequest(p) }
func (source) Recognition() roundtrip.Recognition                       { return recognition{turnDigest} }
func (source) WriteError(payload *jsonx.Object, status int) composition.SourceError {
	return composition.SourceError{Body: ErrorEventOf(payload)}
}

// WriteOptions supplies response defaults and optional ID and clock sources.
type WriteOptions struct {
	ID               *string
	Created          *int64
	EchoedTools      *jsonx.Array
	EchoedToolChoice any
	Now              func() time.Time
	ResponseID       func() string
	ItemID           func(wire.GeneratedItemType) string
}

func (opts WriteOptions) newResponseID() string {
	if opts.ResponseID != nil {
		return opts.ResponseID()
	}
	return GenerateResponseID()
}

// GenerateResponseID uses the first 24 hex digits of a random UUID.
func GenerateResponseID() string {
	var random [12]byte
	rand.Read(random[:])
	return responseID(random)
}

func responseID(random [12]byte) string {
	random[6] = random[6]&15 | 0x40
	random[8] = random[8]&63 | 0x80
	return "resp_" + hex.EncodeToString(random[:])
}

func (s source) WriteEvents(payload *jsonx.Object, records composition.Records, turns roundtrip.TurnWriter, _ composition.Options) composition.Frames {
	opts := s.options
	id := opts.newResponseID()
	opts.ID = &id
	tools, _ := payload.Array("tools")
	echoed := jsonx.NewArray()
	for _, v := range tools.All() {
		tool, _ := v.(*jsonx.Object)
		switch tool.Field("type") {
		case "function", "custom", "namespace":
			echoed.Append(tool)
		}
	}
	if echoed.Len() > 0 {
		opts.EchoedTools = echoed
	}
	opts.EchoedToolChoice = payload.Field("tool_choice")
	return WriteEvents(records, turns, opts)
}

func (target) Unspill() composition.UnspillOptions      { return composition.UnspillOptions{} }
func (target) ReadError(body any) (*jsonx.Object, bool) { return ReadErrorBody(body) }

const maxCallIDLength = 64

func restoredCalls(turn *ir.Restored) ([]composition.RestoredCall[struct{}], error) {
	var result []composition.RestoredCall[struct{}]
	for _, v := range turn.Turn.(*jsonx.Array).All() {
		item, _ := v.(*jsonx.Object)
		if !isCall(kind(item)) {
			continue
		}
		call := composition.RestoredCall[struct{}]{}
		call.Name, _ = item.String("name")
		if id, ok := item.String("call_id"); ok {
			call.CallID = &id
		}
		result = append(result, call)
	}
	return result, nil
}

func (target) Write(h ir.Header, turns []ir.Turn, options composition.Options) (composition.TargetRequest, error) {
	h = composition.WithBudgetEffort(h, options.BudgetToEffort)
	assigned, err := composition.AssignCallIDs(turns, composition.CallIDOptions[struct{}]{RestoredCalls: restoredCalls, MaxGeneratedLength: new(maxCallIDLength)})
	if err != nil {
		return composition.TargetRequest{}, err
	}
	payload, err := PayloadFromSegments(h, assigned)
	if err != nil {
		return composition.TargetRequest{}, err
	}
	return composition.TargetRequest{Payload: payload, ReadEvents: ReadEvents}, nil
}
