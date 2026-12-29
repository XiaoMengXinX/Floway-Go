package anthropicmessages

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

// Source translates requests from clients that speak Anthropic Messages.
var Source composition.SourceProtocol = source{}

type source struct{}

func (source) Name() roundtrip.Protocol { return roundtrip.AnthropicMessages }

func (source) Recognition() roundtrip.Recognition { return recognition{} }

func (source) Read(payload *jsonx.Object) (*composition.SourceReading, error) {
	settings, err := readSettings(payload)
	if err != nil {
		return nil, err
	}
	reading := &composition.SourceReading{Request: ir.Header{Settings: settings}}
	if err := readTools(payload, &reading.Request); err != nil {
		return nil, err
	}
	instruction, err := readSystem(payload.Field("system"))
	if err != nil {
		return nil, err
	}
	if instruction != nil {
		reading.Turns = append(reading.Turns, composition.SourceTurn{
			ToIR: func() ([]ir.Turn, error) {
				return []ir.Turn{{Kind: ir.ClientTurn, Items: []*jsonx.Object{instruction}}}, nil
			},
		})
	}
	messages, ok := payload.Array("messages")
	if !ok {
		text, ok := payload.String("messages")
		if !ok {
			return nil, jsonx.TypeErrorf("messages is not iterable")
		}
		messages = stringItems(text)
	}
	turns, err := partitionTurns(messages)
	if err != nil {
		return nil, err
	}
	for _, turn := range turns {
		slot := composition.SourceTurn{ToIR: turn.toIR}
		if turn.role == ir.AssistantTurn {
			slot.Assistant = &composition.SourceAssistantTurn{Turn: turn.items, CallIDs: turn.callIDs}
		}
		reading.Turns = append(reading.Turns, slot)
	}
	return reading, nil
}

func stringItems(text string) *jsonx.Array {
	items := jsonx.NewArray()
	for text != "" {
		head, rest := jsonx.CutUTF16(text, 1)
		items.Append(head)
		text = rest
	}
	return items
}

type messageTurn struct {
	role  ir.TurnKind
	items *jsonx.Array
	first int
}

func partitionTurns(messages *jsonx.Array) ([]messageTurn, error) {
	var turns []messageTurn
	for i, value := range messages.All() {
		message, err := common.ReadableObject(value, "role")
		if err != nil {
			return nil, err
		}
		role := ir.ClientTurn
		if message.Field("role") == "assistant" {
			role = ir.AssistantTurn
		}
		if len(turns) == 0 || turns[len(turns)-1].role != role {
			turns = append(turns, messageTurn{role: role, items: jsonx.NewArray(), first: i})
		}
		turns[len(turns)-1].items.Append(value)
	}
	return turns, nil
}

func (turn messageTurn) callIDs() ([]jsonx.Value, error) {
	var ids []jsonx.Value
	for _, value := range turn.items.All() {
		message := value.(*jsonx.Object)
		blocks, _ := message.Array("content")
		for _, item := range blocks.All() {
			block, err := common.ReadableObject(item, "type")
			if err != nil {
				return nil, err
			}
			if block.Field("type") == "tool_use" {
				ids = append(ids, block.Field("id"))
			}
		}
	}
	return ids, nil
}
