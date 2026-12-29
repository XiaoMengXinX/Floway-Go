package contracts

import (
	"cmp"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/collation"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// KeySources lists where the text of a new API key can come from.
var KeySources = []string{"generate", "custom"}

// CustomAPIKeyMaxLength limits API keys chosen by the user.
const CustomAPIKeyMaxLength = 4096

// NamedAPIKey is what API keys are sorted by.
type NamedAPIKey struct{ ID, Name string }

// CompareAPIKeyNames orders names for people, with numbers in them by value.
func CompareAPIKeyNames(a, b string) int {
	return cmp.Or(collation.CompareNumeric(a, b), jsonx.Compare(a, b))
}

// CompareAPIKeysByName orders by name, then id.
func CompareAPIKeysByName(a, b NamedAPIKey) int {
	return cmp.Or(CompareAPIKeyNames(a.Name, b.Name), jsonx.Compare(a.ID, b.ID))
}

// SortAPIKeysByName returns the keys in order. Identify returns what a key is
// sorted by.
func SortAPIKeysByName[K any](keys []K, identify func(K) NamedAPIKey) []K {
	sorted := slices.Clone(keys)
	slices.SortStableFunc(sorted, func(a, b K) int { return CompareAPIKeysByName(identify(a), identify(b)) })
	return sorted
}

// SortAPIKeyIDsByName returns the ids in the order of the names. An id without a
// name is its own name.
func SortAPIKeyIDsByName(ids []string, nameByID map[string]string) []string {
	return SortAPIKeysByName(ids, func(id string) NamedAPIKey {
		name, ok := nameByID[id]
		if !ok {
			name = id
		}
		return NamedAPIKey{id, name}
	})
}
