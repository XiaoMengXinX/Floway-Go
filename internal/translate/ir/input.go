package ir

import (
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Header is a request without its conversation.
type Header struct {
	// Settings always has the member "stream".
	Settings *jsonx.Object
	// Tools are the declarations. Nil and empty mean the same; every callable
	// identity (type, namespace, name) occurs once.
	Tools []*jsonx.Object
	// ToolChoice is "auto", "none", "required", a selector {type, namespace?,
	// name}, {type: "allowed_tools", mode, tools: selectors}, or nil if the
	// request states none.
	ToolChoice     jsonx.Value
	ToolChoiceNull bool // explicit null on the wire
}

// TurnKind distinguishes the variants of [Turn].
type TurnKind string

const (
	ClientTurn    TurnKind = "client"
	AssistantTurn TurnKind = "assistant"
	RestoredTurn  TurnKind = "restored"
)

// Turn is a step of the conversation.
type Turn struct {
	Kind TurnKind
	// Items belong to client and assistant turns and may be empty. Client turns
	// hold items of type instruction, message (with a role) and tool_result;
	// assistant turns hold message, reasoning, function_call and
	// custom_tool_call.
	Items []*jsonx.Object
	// Restored is set for a turn of kind RestoredTurn only.
	Restored *Restored
}

// Restored is an assistant turn recovered in the form in which the target
// protocol produced it. Only that protocol looks into it.
type Restored struct {
	Turn jsonx.Value
	// SourceCallIDs holds the IDs by which the client knows the calls of the
	// turn, in wire order, with jsonx.Undefined for a call without one.
	SourceCallIDs []jsonx.Value
}

// RequireStreaming returns an error unless the settings ask for a stream, which
// is all that targets can produce.
func RequireStreaming(settings *jsonx.Object) error {
	if stream, _ := settings.Bool("stream"); !stream {
		return errors.New("A translation target requires a streaming request, but the IR states a non-streaming one.")
	}
	return nil
}

// TextRange is a part of a text in UTF-16 code units.
type TextRange struct{ Start, EndExclusive int }

// Object returns the range in the form it has in a citation.
func (r TextRange) Object() *jsonx.Object {
	return jsonx.NewObject(
		jsonx.M("start", jsonx.Int(int64(r.Start))),
		jsonx.M("end_exclusive", jsonx.Int(int64(r.EndExclusive))),
	)
}

// CitationTextRange returns the output_text_range of a source citation; ok is
// false if it has none.
func CitationTextRange(citation *jsonx.Object) (r TextRange, ok bool) {
	object, ok := citation.Object("output_text_range")
	if !ok {
		return TextRange{}, false
	}
	start, _ := object.Number("start")
	end, _ := object.Number("end_exclusive")
	return TextRange{int(start.Float64()), int(end.Float64())}, true
}
