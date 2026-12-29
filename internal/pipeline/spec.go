package pipeline

import (
	"fmt"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Presence states whether a declared key always exists. The zero Presence is
// invalid, which is what a plugin's unrecognized marker maps to.
type Presence uint8

const (
	Required Presence = iota + 1
	Optional
)

func (p Presence) valid() bool { return p == Required || p == Optional }

// presenceLabel names what is known about a key; the zero Presence means that
// the key cannot be present.
func presenceLabel(p Presence) string {
	switch p {
	case Required:
		return "required"
	case Optional:
		return "optional"
	}
	return "unavailable"
}

// Slot declares one key.
type Slot struct {
	Key      string
	Presence Presence
}

// Spec lists the declared keys of a record. Where a declaration may be left
// out, a nil Spec is absent and an empty one is present.
type Spec []Slot

// With returns a copy extended by slots, which replace those of the same key.
// Use it to build on a shared Spec.
func (s Spec) With(slots ...Slot) Spec {
	if s == nil && len(slots) == 0 {
		return nil
	}
	return append(slices.Clip(s), slots...).unique()
}

func (s Spec) get(key string) Presence {
	for _, slot := range s {
		if slot.Key == key {
			return slot.Presence
		}
	}
	return 0
}

func (s *Spec) set(key string, presence Presence) {
	for i, slot := range *s {
		if slot.Key == key {
			(*s)[i].Presence = presence
			return
		}
	}
	*s = append(*s, Slot{key, presence})
}

func (s *Spec) remove(key string) {
	*s = slices.DeleteFunc(*s, func(slot Slot) bool { return slot.Key == key })
}

// Keys lists keys without a presence.
type Keys []AnyKey

// Edge declares what a stage does to the record passing it in one direction.
// Keys it does not mention must be passed on unchanged.
type Edge struct {
	// Needs are the keys the stage reads.
	Needs Spec
	// Provides are the keys the stage adds or replaces.
	Provides Spec
	// Consumes are the keys the stage removes. Combined with Provides, the old
	// value is removed and a new one takes its place.
	Consumes Keys
}

// edge is a validated Edge.
type edge struct {
	needs, provides Spec
	consumes        []string
}

func (s Spec) unique() Spec {
	return objectLiteral(s, func(slot Slot) string { return slot.Key })
}

func normalizeStageSpec(spec Spec, context string) (Spec, error) {
	spec = spec.unique()
	for _, slot := range spec {
		if !slot.Presence.valid() {
			return nil, fmt.Errorf(`Invalid slot marker for key "%s" in %s; call required<T>() or optional<T>()`, slot.Key, context)
		}
	}
	return spec, nil
}

func normalizeComposeSpec(spec Spec, context string) (Spec, error) {
	spec = spec.unique()
	for _, slot := range spec {
		if !slot.Presence.valid() {
			return nil, fmt.Errorf(`Invalid presence marker for key "%s" in %s`, slot.Key, context)
		}
	}
	return spec, nil
}

func normalizeConsumes(keys Keys) []string {
	var names []string
	for _, key := range keys {
		if !slices.Contains(names, key.Name()) {
			names = append(names, key.Name())
		}
	}
	return names
}

func normalizeDirectionEdge(declared Edge, context string) (edge, error) {
	needs, err := normalizeStageSpec(declared.Needs, context+".needs")
	if err != nil {
		return edge{}, err
	}
	provides, err := normalizeStageSpec(declared.Provides, context+".provides")
	if err != nil {
		return edge{}, err
	}
	return edge{needs, provides, normalizeConsumes(declared.Consumes)}, nil
}

// Space is the identity of a vocabulary of keys, such as those of one protocol
// operation. A pipeline names the spaces whose keys it uses.
type Space struct{ defined bool }

// DefineSpace returns a new, distinct Space.
func DefineSpace() *Space { return &Space{defined: true} }

type serviceMarker struct{}

// Service returns the marker that a plugin stage uses to declare that it needs
// services. It has no meaning to Go stages, which use [ServicesOf].
func Service() any { return serviceMarker{} }

func validateServiceMarker(marker any, context string) error {
	if marker != nil && marker != jsonx.Undefined && marker != Service() {
		return fmt.Errorf("Invalid services marker in %s; call service<S>()", context)
	}
	return nil
}
