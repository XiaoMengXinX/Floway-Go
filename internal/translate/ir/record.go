package ir

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

// Record is an element of an output IR stream: a [Write], or one of the events
// [Start], [PartEnd], [ItemEnd], [ChoiceEnd], [Finish], [Failure] and [Ping].
//
// A stream has one Start and ends with a Finish or a Failure. Writes and pings
// may precede the Start.
type Record interface{ isRecord() }

// WriteKind says what a [Write] does.
type WriteKind string

const (
	// Initialize creates a value where there is none. Creating a choice, an
	// item or a content part opens that unit.
	Initialize WriteKind = "initialize"
	// Assign sets or replaces a value other than an append target.
	Assign WriteKind = "assign"
	// Append adds text to an append target.
	Append WriteKind = "append"
)

// Write changes the document.
type Write struct {
	Kind  WriteKind
	Path  Path
	Value jsonx.Value
	// FragmentIDs names the pieces of upstream text that make up the value of an
	// append, as registered with a roundtrip.ReferenceBuilder. It is nil for text
	// of other origin.
	FragmentIDs []int
}

type (
	// Start begins the response.
	Start struct {
		ID      *string
		Created *int64 // Unix seconds
	}
	// PartEnd ends a content part.
	PartEnd struct{ Choice, Item, Part int }
	// ItemEnd ends an item.
	ItemEnd struct {
		Choice, Item int
		Status       Status // may be empty
	}
	// ChoiceEnd ends a choice.
	ChoiceEnd struct {
		Choice       int
		FinishReason FinishReason
	}
	// Finish ends the stream.
	Finish struct{ Status Status }
	// Failure ends the stream with an error. Error has a string message and may
	// have type, code, param, provider_specific_fields and any other member.
	Failure struct{ Error *jsonx.Object }
	// Ping has no meaning beyond keeping a connection alive.
	Ping struct{}
)

func (Write) isRecord()     {}
func (Start) isRecord()     {}
func (PartEnd) isRecord()   {}
func (ItemEnd) isRecord()   {}
func (ChoiceEnd) isRecord() {}
func (Finish) isRecord()    {}
func (Failure) isRecord()   {}
func (Ping) isRecord()      {}

// Status says whether something was cut short.
type Status string

const (
	Completed  Status = "completed"
	Incomplete Status = "incomplete"
)

// FinishReason is why a choice ended.
type FinishReason string

const (
	FinishStop          FinishReason = "stop"
	FinishLength        FinishReason = "length"
	FinishToolCalls     FinishReason = "tool_calls"
	FinishContentFilter FinishReason = "content_filter"
)

// Absent is the call_id of a call that is known to have none, whereas a missing
// call_id may still arrive. It is not a JSON value and cannot be serialized.
var Absent jsonx.Value = absent{}

type absent struct{}

// Missing takes the place of jsonx.Undefined as a member of an object in a
// written value. Setting a member to jsonx.Undefined omits it, which is right
// for optional members, whereas the reference rejects a value that has a member
// with the value undefined. See [Require].
var Missing jsonx.Value = missing{}

type missing struct{}

// Require returns a member of an upstream object for use in a written value, or
// [Missing] if there is none, so that the write fails.
func Require(object *jsonx.Object, key string) jsonx.Value {
	if value, ok := object.Get(key); ok {
		return value
	}
	return Missing
}

func isUndefined(value jsonx.Value) bool { return value == jsonx.Undefined || value == Missing }
