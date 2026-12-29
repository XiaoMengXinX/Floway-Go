package composition

import (
	"slices"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

// RestoredCall is a call in a restored turn. Data is for the target's own use.
type RestoredCall[T any] struct {
	Name   string
	CallID *string // nil if the call has none
	Data   T
}

// MatchedCall is the call that a tool result answers.
type MatchedCall[T any] struct {
	Order    int // position among all calls of the conversation
	Name     jsonx.Value
	CallID   jsonx.Value
	Restored *RestoredCall[T] // set if the call is in a restored turn
}

// CallIDOptions parameterize [AssignCallIDs].
type CallIDOptions[T any] struct {
	// RestoredCalls lists the calls of a restored turn, in order.
	RestoredCalls func(turn *ir.Restored) ([]RestoredCall[T], error)
	// MaxGeneratedLength limits the length of new IDs in UTF-16 code units
	// when supplied.
	MaxGeneratedLength *int
	// OnMatch, which may be nil, is called for every tool result in order, with
	// the item that is in the returned turns.
	OnMatch func(result *jsonx.Object, call MatchedCall[T])
}

// AssignCallIDs returns turns in which every function_call, custom_tool_call and
// tool_result has a call_id. Results without one are matched to an earlier call
// by name or, failing that, by order.
func AssignCallIDs[T any](turns []ir.Turn, options CallIDOptions[T]) ([]ir.Turn, error) {
	used := map[string]bool{}
	restoredCalls := make([][]RestoredCall[T], len(turns))
	for i, turn := range turns {
		if turn.Kind == ir.RestoredTurn {
			calls, err := options.RestoredCalls(turn.Restored)
			if err != nil {
				return nil, err
			}
			restoredCalls[i] = calls
			for _, call := range calls {
				if call.CallID != nil {
					used[*call.CallID] = true
				}
			}
			continue
		}
		for _, item := range turn.Items {
			if id, ok := item.String("call_id"); ok && (isCall(item) || isToolResult(item)) {
				used[id] = true
			}
		}
	}

	a := &callIDAssigner[T]{used: used, maxLength: options.MaxGeneratedLength}
	assigned := slices.Clone(turns)
	for i, turn := range turns {
		for _, call := range restoredCalls[i] {
			var id jsonx.Value
			if call.CallID != nil {
				id = *call.CallID
			}
			if _, err := a.add(call.Name, id, &call); err != nil {
				return nil, err
			}
		}
		if turn.Kind == ir.RestoredTurn {
			continue
		}
		assigned[i].Items = make([]*jsonx.Object, len(turn.Items))
		for j, item := range turn.Items {
			switch {
			case isCall(item):
				id, err := a.add(item.Field("name"), item.Field("call_id"), nil)
				if err != nil {
					return nil, err
				}
				item = withCallID(item, id)
			case isToolResult(item):
				call, err := a.match(item)
				if err != nil {
					return nil, err
				}
				item = withCallID(item, call.CallID)
				if options.OnMatch != nil {
					options.OnMatch(item, call)
				}
			}
			assigned[i].Items[j] = item
		}
	}
	return assigned, nil
}

func isCall(item *jsonx.Object) bool {
	kind, _ := item.String("type")
	return kind == "function_call" || kind == "custom_tool_call"
}

func isToolResult(item *jsonx.Object) bool {
	kind, _ := item.String("type")
	return kind == "tool_result"
}

func withCallID(item *jsonx.Object, id jsonx.Value) *jsonx.Object {
	copied := item.ShallowCopy()
	copied.Set("call_id", id)
	return copied
}

type callIDAssigner[T any] struct {
	used      map[string]bool
	maxLength *int
	generated int
	order     int
	pending   []pendingCall[T]
}

type pendingCall[T any] struct {
	order    int
	name     jsonx.Value
	id       jsonx.Value
	restored *RestoredCall[T]
}

// add registers a call and returns its ID.
func (a *callIDAssigner[T]) add(name, id jsonx.Value, restored *RestoredCall[T]) (jsonx.Value, error) {
	if id == nil || id == jsonx.Undefined {
		var err error
		id, err = a.generate(name)
		if err != nil {
			return nil, err
		}
	}
	a.pending = append(a.pending, pendingCall[T]{order: a.order, name: name, id: id, restored: restored})
	a.order++
	return id, nil
}

func (a *callIDAssigner[T]) generate(name jsonx.Value) (string, error) {
	for {
		a.generated++
		suffix := "_call_" + strconv.Itoa(a.generated)
		var prefix string
		var err error
		if a.maxLength != nil {
			prefix, err = sliceName("name", name, max(*a.maxLength, len(suffix))-len(suffix))
		} else {
			prefix, err = common.ToString(name)
		}
		if err != nil {
			return "", err
		}
		if id := prefix + suffix; !a.used[id] {
			a.used[id] = true
			return id, nil
		}
	}
}

// match takes the call that a result answers from the pending ones.
func (a *callIDAssigner[T]) match(result *jsonx.Object) (MatchedCall[T], error) {
	id := result.Field("call_id")
	name := result.Field("name")
	at := slices.IndexFunc(a.pending, func(call pendingCall[T]) bool {
		switch {
		case id != jsonx.Undefined:
			return sameValue(call.id, id)
		case name != jsonx.Undefined:
			return sameValue(call.name, name)
		}
		return true
	})
	if at < 0 {
		message := "Cannot translate a tool result that answers no call."
		switch {
		case id != jsonx.Undefined:
			text, err := common.ToString(id)
			if err != nil {
				return MatchedCall[T]{}, err
			}
			message = "Cannot translate a tool result answering '" + text + "': no call of this conversation states that id."
		case name != jsonx.Undefined:
			text, err := common.ToString(name)
			if err != nil {
				return MatchedCall[T]{}, err
			}
			message = "Cannot translate a tool result that answers no call (name: " + text + ")."
		}
		return MatchedCall[T]{}, shared.NewInputError(message)
	}
	call := a.pending[at]
	a.pending = slices.Delete(a.pending, at, at+1)
	return MatchedCall[T]{Order: call.order, Name: call.name, CallID: call.id, Restored: call.restored}, nil
}

// sameValue compares call identifiers and names like JavaScript's ===. Raw
// numbers and objects are objects there, so separate occurrences never match.
func sameValue(a, b jsonx.Value) bool {
	switch a := a.(type) {
	case nil:
		return b == nil
	case string:
		value, ok := b.(string)
		return ok && a == value
	case bool:
		value, ok := b.(bool)
		return ok && a == value
	case jsonx.Number:
		value, ok := b.(jsonx.Number)
		return ok && !a.IsRaw() && !value.IsRaw() && a == value
	case *jsonx.Object:
		value, ok := b.(*jsonx.Object)
		return ok && a == value
	case *jsonx.Array:
		value, ok := b.(*jsonx.Array)
		return ok && a == value
	}
	return false
}
