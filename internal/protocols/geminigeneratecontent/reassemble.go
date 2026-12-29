package geminigeneratecontent

import (
	"iter"
	"maps"
	"slices"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
)

// ResultKeys and CandidateKeys are the members of a response and of a candidate
// for which reassembly has rules of its own. Others accumulate as described at
// [common.CaptureExtras].
var (
	ResultKeys    = []string{"candidates", "modelVersion", "responseId", "turnToken", "usageMetadata"}
	CandidateKeys = []string{"index", "content", "finishReason", "finishMessage", "safetyRatings", "logprobsResult"}
)

// IsTerminalFinishReason reports whether reason, a finishReason, ends the
// candidate. Unknown reasons do.
func IsTerminalFinishReason(reason jsonx.Value) bool {
	text, ok := reason.(string)
	return ok && text != "" && text != "FINISH_REASON_UNSPECIFIED"
}

// MergeLogprobsResult joins the logprobsResult of consecutive chunks. Either may
// be Undefined.
func MergeLogprobsResult(earlier, later jsonx.Value) (jsonx.Value, error) {
	if later == jsonx.Undefined {
		return earlier, nil
	}
	second, err := common.ReadableObject(later, "chosenCandidates")
	if err != nil {
		return nil, err
	}
	first, _ := earlier.(*jsonx.Object)
	merged := jsonx.NewObject()
	for _, key := range []string{"chosenCandidates", "topCandidates"} {
		left, right := first.Field(key), second.Field(key)
		if left == jsonx.Undefined && right == jsonx.Undefined {
			continue
		}
		head, err := logprobItems(left, "earlier?.", key)
		if err != nil {
			return nil, err
		}
		tail, err := logprobItems(right, "later.", key)
		if err != nil {
			return nil, err
		}
		merged.Set(key, jsonx.NewArray(slices.Concat(head, tail)...))
	}
	const sumKey = "logProbabilitySum"
	sum, known := 0.0, false
	for _, part := range []*jsonx.Object{first, second} {
		if value := part.Field(sumKey); value != nil && value != jsonx.Undefined {
			number, err := jsonx.RequireFinite(value, "Gemini logprobsResult.logProbabilitySum")
			if err != nil {
				return nil, err
			}
			sum, known = sum+number, true
		}
	}
	if known {
		merged.Set(sumKey, jsonx.Float(sum))
	}
	return merged, nil
}

func logprobItems(value jsonx.Value, source, key string) ([]jsonx.Value, error) {
	if array, ok := value.(*jsonx.Array); ok {
		return array.Items(), nil
	}
	var items []jsonx.Value
	err := EachItem(value, func(item jsonx.Value) error {
		items = append(items, item)
		return nil
	})
	if err != nil {
		return nil, jsonx.TypeErrorf("(%s%s ?? []) is not iterable", source, key)
	}
	return items, nil
}

// EventAccumulator reassembles the events of a stream into a response. An event
// that fails may have been applied in part; later ones are still accepted.
//
// The objects it returns are its own state: later events change them.
type EventAccumulator struct {
	candidates map[int64]*candidate
	fields     *jsonx.Object
	extras     *jsonx.Object
}

type candidate struct {
	value   *jsonx.Object
	content *jsonx.Object // nil if there is none
	parts   *PartList     // of content
	extras  *jsonx.Object
}

// NewEventAccumulator returns an accumulator for one response.
func NewEventAccumulator() *EventAccumulator {
	return &EventAccumulator{candidates: map[int64]*candidate{}, fields: jsonx.NewObject(), extras: jsonx.NewObject()}
}

// EachItem iterates an optional Gemini collection, treating null and undefined
// as empty and strings as sequences of code points.
func EachItem(v jsonx.Value, visit func(jsonx.Value) error) error {
	switch x := v.(type) {
	case nil:
		return nil
	case *jsonx.Array:
		for _, item := range x.All() {
			if err := visit(item); err != nil {
				return err
			}
		}
	case string:
		for x != "" {
			ch, rest := jsonx.CutUTF16(x, 1)
			if err := visit(ch); err != nil {
				return err
			}
			x = rest
		}
	default:
		if v == jsonx.Undefined {
			return nil
		}
		kind := "object"
		switch x := v.(type) {
		case jsonx.Number:
			if !x.IsRaw() {
				kind = "number " + x.String()
			}
		case bool:
			kind = "boolean " + strconv.FormatBool(x)
		}
		return jsonx.TypeErrorf("%s is not iterable (cannot read property Symbol(Symbol.iterator))", kind)
	}
	return nil
}

// Accept applies one event. An error event is returned as a
// [*common.EventError] and changes nothing.
func (a *EventAccumulator) Accept(event *jsonx.Object) error {
	if event == nil {
		return jsonx.TypeErrorf("Cannot use 'in' operator to search for 'error' in null")
	}
	if detail, ok := event.Object("error"); ok {
		status, err := common.ToString(detail.Field("status"))
		if err != nil {
			return err
		}
		message, err := common.ToString(detail.Field("message"))
		if err != nil {
			return err
		}
		return &common.EventError{Message: status + ": " + message, Event: event}
	}
	err := EachItem(event.Field("candidates"), func(item jsonx.Value) error {
		update, index, err := readCandidate(item)
		if err != nil {
			return err
		}
		state := a.candidates[index]
		if state == nil {
			state = &candidate{
				value:  jsonx.NewObject(jsonx.M("index", jsonx.Int(index))),
				extras: jsonx.NewObject(),
			}
			a.candidates[index] = state
		}
		return state.update(update)
	})
	if err != nil {
		return err
	}
	assign(a.fields, event, "candidates")
	common.CaptureExtras(event, ResultKeys, a.extras)
	return nil
}

func readCandidate(value jsonx.Value) (candidate *jsonx.Object, index int64, err error) {
	if _, ok := value.(*jsonx.Object); !ok {
		if _, err = common.ReadableObject(value, "index"); err != nil {
			return nil, 0, err
		}
		candidate, _ = jsvalue.OwnProperties(value)
		return candidate, 0, nil
	}
	candidate = value.(*jsonx.Object)
	raw := candidate.Field("index")
	if raw == jsonx.Undefined {
		return candidate, 0, nil
	}
	index, err = jsonx.RequireNonNegativeSafeInteger(raw, "Gemini candidate index")
	return candidate, index, err
}

// assign copies the members of source except the given ones. A member named
// __proto__ is lost, as with JavaScript assignment.
func assign(target, source *jsonx.Object, except ...string) {
	for key, value := range source.All() {
		if key != "__proto__" && !slices.Contains(except, key) {
			target.Set(key, value)
		}
	}
}

func (c *candidate) update(update *jsonx.Object) error {
	if content := update.Field("content"); content != jsonx.Undefined {
		if err := c.updateContent(content); err != nil {
			return err
		}
	}
	assign(c.value, update, "content", "finishReason", "logprobsResult")
	previous := c.value.Field("logprobsResult")
	if proto, ok := update.Object("__proto__"); ok && !c.value.Has("logprobsResult") {
		previous = proto.Field("logprobsResult")
	}
	logprobs, err := MergeLogprobsResult(previous, update.Field("logprobsResult"))
	if err != nil {
		return err
	}
	c.value.Set("logprobsResult", logprobs)
	if reason := update.Field("finishReason"); reason != jsonx.Undefined &&
		(IsTerminalFinishReason(reason) || !IsTerminalFinishReason(c.value.Field("finishReason"))) {
		c.value.Set("finishReason", reason)
	}
	common.CaptureExtras(update, CandidateKeys, c.extras)
	return nil
}

func (c *candidate) updateContent(value jsonx.Value) error {
	update, err := common.ReadableObject(value, "role")
	if err != nil {
		return err
	}
	if c.content == nil {
		c.parts = NewPartList(jsonx.NewArray())
		c.content = jsonx.NewObject(jsonx.M("parts", c.parts.Array()))
	}
	if role := update.Field("role"); role != jsonx.Undefined {
		c.content.Set("role", role)
	}
	err = EachItem(update.Field("parts"), func(part jsonx.Value) error {
		_, err := c.parts.Append(part)
		return err
	})
	if err != nil {
		return err
	}
	c.value.Set("content", c.content)
	return nil
}

func (c *candidate) finalize() *jsonx.Object {
	assign(c.value, c.extras)
	return c.value
}

// Candidate returns the candidate with the given index as far as it has been
// received.
func (a *EventAccumulator) Candidate(index int64) (*jsonx.Object, bool) {
	candidate := a.candidates[index]
	if candidate == nil {
		return nil, false
	}
	return candidate.finalize(), true
}

// Result returns the response as far as it has been received.
func (a *EventAccumulator) Result() *jsonx.Object {
	result := a.fields.ShallowCopy()
	if len(a.candidates) > 0 {
		candidates := jsonx.NewArray()
		for _, index := range slices.Sorted(maps.Keys(a.candidates)) {
			candidates.Append(a.candidates[index].finalize())
		}
		result.Set("candidates", candidates)
	}
	assign(result, a.extras)
	return result
}

// Reassemble returns the response described by events, complete or not; see
// [CollectResult].
func Reassemble(events iter.Seq2[*jsonx.Object, error]) (*jsonx.Object, error) {
	accumulator := NewEventAccumulator()
	for event, err := range events {
		if err != nil {
			return nil, err
		}
		if err := accumulator.Accept(event); err != nil {
			return nil, err
		}
	}
	return accumulator.Result(), nil
}
