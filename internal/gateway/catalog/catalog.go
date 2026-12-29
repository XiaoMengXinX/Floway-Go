// Package catalog lists and resolves stored models and refreshes upstream catalogs.
package catalog

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

type InternalModel = *jsonx.Object

type CatalogUpstreamMeta struct {
	ID, Kind, Name string
	Hue            float64
}

type ModelContribution struct {
	Upstream CatalogUpstreamMeta
	Model    shared.Model
}

type CatalogAccumulator struct {
	IDs               []string
	ByID              map[string]InternalModel
	ContributionsByID map[string][]ModelContribution
	stateByID         map[string]*generationState
}

type generationState struct {
	seen, original, declared bool
	outputs                  []string
}

func CreateCatalogAccumulator() *CatalogAccumulator {
	return &CatalogAccumulator{ByID: make(map[string]InternalModel), ContributionsByID: make(map[string][]ModelContribution), stateByID: make(map[string]*generationState)}
}

func field(o *jsonx.Object, key string) string {
	v, _ := o.String(key)
	return v
}

func object(o *jsonx.Object, key string) *jsonx.Object {
	v, _ := o.Object(key)
	return v
}

func modelID(o shared.Model) string { return field(o, "id") }

func boundScope() shared.OpaqueBlobScope {
	return jsonx.NewObject(jsonx.M("bindToUpstream", true))
}

const scopeKey = "opaqueBlobCompatibilityScope"

func sameScope(a, b shared.OpaqueBlobScope) bool {
	return a.Field("bindToUpstream") == b.Field("bindToUpstream") && a.Field("key") == b.Field("key")
}

func internalModelFromSingle(m shared.Model, id string) InternalModel {
	out := jsonx.NewObject(
		jsonx.M("id", id),
		jsonx.M("limits", m.Field("limits")),
		jsonx.M("kind", m.Field("kind")),
		jsonx.M("endpoints", object(m, "endpoints").ShallowCopy()),
		jsonx.M(scopeKey, m.Field(scopeKey)),
	)
	for _, k := range []string{"display_name", "owned_by", "created", "pricing", "generation"} {
		out.Set(k, m.Field(k))
	}
	if m.Field("kind") == "generation" {
		g := object(m, "generation").ShallowCopy()
		g.Set("image_detail_original", g.Field("image_detail_original") == true)
		out.Set("generation", g)
	}
	return out
}

func unionEndpoints(dst, src shared.Endpoints) {
	for k, v := range src.All() {
		if old, ok := dst.Object(k); ok {
			merged := old.ShallowCopy()
			merged.Assign(v.(*jsonx.Object))
			v = merged
		}
		dst.Set(k, v)
	}
}

func (s *generationState) add(m shared.Model) {
	g := object(m, "generation")
	s.original = (!s.seen || s.original) && g.Field("image_detail_original") == true
	s.seen = true
	s.declared = s.declared || g.Has("modalities")
	for _, v := range shared.EffectiveOutputModalities(m) {
		if !slices.Contains(s.outputs, v) {
			s.outputs = append(s.outputs, v)
		}
	}
}

func (s *generationState) apply(out InternalModel, m shared.Model) {
	g := object(out, "generation").ShallowCopy()
	g.Set("image_detail_original", s.original)
	var outputs []string
	for _, v := range shared.OutputModalityOrder {
		if slices.Contains(s.outputs, v) {
			outputs = append(outputs, v)
		}
	}
	if s.declared || !slices.Equal(outputs, shared.DefaultOutputModalities(object(out, "endpoints"))) {
		input, ok := object(g, "modalities").Array("input")
		if !ok {
			input, ok = object(object(m, "generation"), "modalities").Array("input")
		}
		if !ok {
			input = jsonx.NewArray("text")
		}
		output := jsonx.NewArray()
		for _, v := range outputs {
			output.Append(v)
		}
		g.Set("modalities", jsonx.NewObject(jsonx.M("input", input), jsonx.M("output", output)))
	} else {
		g.Delete("modalities")
	}
	out.Set("generation", g)
}

func MergeIntoCatalog(acc *CatalogAccumulator, upstream CatalogUpstreamMeta, m shared.Model, publicID string) {
	acc.ContributionsByID[publicID] = append(acc.ContributionsByID[publicID], ModelContribution{upstream, m})
	out := acc.ByID[publicID]
	state := acc.stateByID[publicID]
	if state == nil {
		state = &generationState{}
		acc.stateByID[publicID] = state
	}
	generation := m.Field("kind") == "generation"
	if generation {
		state.add(m)
	}
	if out == nil {
		acc.IDs = append(acc.IDs, publicID)
		acc.ByID[publicID] = internalModelFromSingle(m, publicID)
		return
	}
	endpoints := object(out, "endpoints")
	unionEndpoints(endpoints, object(m, "endpoints"))
	out.Set("kind", string(shared.KindForEndpoints(endpoints)))
	if !out.Has("generation") {
		out.Set("generation", m.Field("generation"))
	}
	if generation {
		state.apply(out, m)
	}
	if !sameScope(object(out, scopeKey), object(m, scopeKey)) {
		out.Set(scopeKey, boundScope())
	}
}

func DistinctUpstreamsFromContributions(items []ModelContribution) []CatalogUpstreamMeta {
	seen := make(map[string]bool)
	var upstreams []CatalogUpstreamMeta
	for _, item := range items {
		if !seen[item.Upstream.ID] {
			seen[item.Upstream.ID] = true
			upstreams = append(upstreams, item.Upstream)
		}
	}
	return upstreams
}

var prefixRE = regexp.MustCompile("^[a-zA-Z]+")
var digitRuns = regexp.MustCompile("[0-9]+")

type sortKey struct {
	slash                     bool
	prefix, digits, lower, id string
}

func modelIDSortKey(id string) sortKey {
	var digits strings.Builder
	for _, run := range digitRuns.FindAllString(id, -1) {
		if len(run) == 1 {
			digits.WriteString(run)
		}
	}
	return sortKey{strings.Contains(id, "/"), strings.ToLower(prefixRE.FindString(id)), digits.String(), cases.Lower(language.Und).String(id), id}
}

func compareSortKeys(a, b sortKey) int {
	if a.slash != b.slash {
		if a.slash {
			return 1
		}
		return -1
	}
	if c := cmp.Compare(a.prefix, b.prefix); c != 0 {
		return c
	}
	if c := cmp.Compare(b.digits, a.digits); c != 0 {
		return c
	}
	if c := jsonx.Compare(b.lower, a.lower); c != 0 {
		return c
	}
	return jsonx.Compare(b.id, a.id)
}

// SortByModelID returns a stable ordering without changing items.
func SortByModelID[T any](items []T, idOf func(T) string) []T {
	type keyed struct {
		key  sortKey
		item T
	}
	keys := make([]keyed, len(items))
	for i, item := range items {
		keys[i] = keyed{modelIDSortKey(idOf(item)), item}
	}
	slices.SortStableFunc(keys, func(a, b keyed) int { return compareSortKeys(a.key, b.key) })
	out := make([]T, len(items))
	for i, k := range keys {
		out[i] = k.item
	}
	return out
}
