package roundtrip

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

// These estimates of encoded sizes decide which references are worthwhile. They
// are part of the format in so far as equal turns should give equal sidecars.
const (
	referenceOverhead     = 8
	hashCostEstimate      = 16
	hashTableCostEstimate = 32
)

func estimateReferenceCost(reference *ContentReference) int {
	cost := referenceOverhead
	for _, part := range reference.Parts {
		if part.Whole {
			cost += 4
		} else {
			cost += 16
		}
	}
	return cost
}

func estimateLiteralCost(value jsonx.Value) (int, error) {
	return literalCost(value, map[jsonx.Value]bool{})
}

func literalCost(value jsonx.Value, active map[jsonx.Value]bool) (int, error) {
	switch value.(type) {
	case *jsonx.Array, *jsonx.Object:
		if active[value] {
			return 0, jsonx.TypeErrorf("JSON reference cost requires an acyclic value")
		}
		active[value] = true
		defer delete(active, value)
	}
	cost := 0
	switch value := value.(type) {
	case nil, bool:
		return 1, nil
	case jsonx.Number:
		if value.IsRaw() {
			return len(value.String()), nil
		}
		return 1, nil
	case string:
		return jsonx.UTF16Len(value), nil
	case *jsonx.Array:
		for _, item := range value.All() {
			itemCost, err := literalCost(item, active)
			if err != nil {
				return 0, err
			}
			cost += itemCost
		}
	case *jsonx.Object:
		for key, item := range value.All() {
			itemCost, err := literalCost(item, active)
			if err != nil {
				return 0, err
			}
			cost += jsonx.UTF16Len(key) + itemCost
		}
	default:
		return 0, jsonx.TypeErrorf("JSON reference cost requires a JSON value")
	}
	return cost, nil
}

type referenceCandidate struct {
	field     *ReadField
	reference *ContentReference
	savings   int
	hashes    []int // distinct
}

// referenceTurn returns the native turn with fields replaced by references where
// that makes the sidecar smaller, and the hashes for them, which are nil if
// nothing was replaced. The turn itself is not modified.
func referenceTurn(turn, fieldState jsonx.Value, builder *ReferenceBuilder, placements map[int]TextPlacement) (jsonx.Value, [][]byte, error) {
	referencer := newFieldReferencer(builder, placements)
	candidates, err := findCandidates(turn, fieldState, referencer)
	if err != nil || len(candidates) == 0 {
		return turn, nil, err
	}

	// A hash pays off if the fields that use it save more than it costs.
	benefit := make([]float64, len(referencer.hashes))
	for _, c := range candidates {
		for _, hash := range c.hashes {
			benefit[hash] += float64(c.savings) / float64(len(c.hashes))
		}
	}
	selected := map[*ReadField]*ContentReference{}
	used := make([]bool, len(referencer.hashes))
	savings, usedCount := 0, 0
	for _, c := range candidates {
		if slices.ContainsFunc(c.hashes, func(hash int) bool { return benefit[hash] <= hashCostEstimate }) {
			continue
		}
		selected[c.field] = c.reference
		savings += c.savings
		for _, hash := range c.hashes {
			if !used[hash] {
				used[hash] = true
				usedCount++
			}
		}
	}
	if savings <= hashTableCostEstimate+hashCostEstimate*usedCount {
		return turn, nil, nil
	}

	var hashes [][]byte
	newIndex := make([]int, len(referencer.hashes))
	for i, hash := range referencer.hashes {
		if used[i] {
			newIndex[i] = len(hashes)
			hashes = append(hashes, hash)
		}
	}
	for _, reference := range selected {
		for i := range reference.Parts {
			reference.Parts[i].HashIndex = newIndex[reference.Parts[i].HashIndex]
		}
	}
	referenced, err := replaceFields(turn, fieldState, selected)
	return referenced, hashes, err
}

func findCandidates(value, state jsonx.Value, referencer *fieldReferencer) ([]referenceCandidate, error) {
	var candidates []referenceCandidate
	var visit func(_ any, value, state jsonx.Value) error
	visit = func(_ any, value, state jsonx.Value) error {
		field, ok := state.(*ReadField)
		if !ok {
			return walkState(value, state, visit)
		}
		if field.Kind == TextField {
			if _, ok := value.(string); !ok {
				return jsonx.TypeErrorf("Text field state does not match its assistant turn")
			}
		} else if _, err := shared.RequireJSONObject(value); err != nil {
			return err
		}
		literalCost, err := estimateLiteralCost(value)
		if err != nil || literalCost <= referenceOverhead+4 {
			return err
		}
		reference, err := referencer.reference(value, field)
		if err != nil || reference == nil {
			return err
		}
		if savings := literalCost - estimateReferenceCost(reference); savings > 0 {
			var hashes []int
			for _, part := range reference.Parts {
				if !slices.Contains(hashes, part.HashIndex) {
					hashes = append(hashes, part.HashIndex)
				}
			}
			candidates = append(candidates, referenceCandidate{field, reference, savings, hashes})
		}
		return nil
	}
	return candidates, visit(nil, value, state)
}

// replaceFields copies the containers above the selected fields.
func replaceFields(value, state jsonx.Value, selected map[*ReadField]*ContentReference) (jsonx.Value, error) {
	if field, ok := state.(*ReadField); ok {
		if reference := selected[field]; reference != nil {
			return reference, nil
		}
		return value, nil
	}
	switch container := value.(type) {
	case *jsonx.Array:
		value = container.ShallowCopy()
	case *jsonx.Object:
		value = container.ShallowCopy()
	}
	err := walkState(value, state, func(key any, child, state jsonx.Value) error {
		child, err := replaceFields(child, state, selected)
		if err != nil {
			return err
		}
		switch container := value.(type) {
		case *jsonx.Array:
			if i := key.(int); i < container.Len() {
				container.Set(i, child)
			}
		case *jsonx.Object:
			container.Set(key.(string), child)
		}
		return nil
	})
	return value, err
}
