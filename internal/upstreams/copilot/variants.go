package copilot

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/collation"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var (
	dateSuffix      = regexp.MustCompile("-[0-9]{8}$")
	digits          = regexp.MustCompile("^[0-9]+$")
	dotted          = regexp.MustCompile("([0-9])[.]([0-9])")
	canonicalBase   = regexp.MustCompile("^claude-[a-z0-9-]+-[0-9]+(?:[.][0-9]+)?$")
	variantSuffixes = []string{"1m-internal", "1m", "xhigh", "high", "fast"}
	millionContext  = regexp.MustCompile("-1m(?:-|$)")
	inlineVersion   = regexp.MustCompile("^claude-[a-z]+-([0-9]+)(?:[.-]([0-9]+))?$")
)

const Context1MBeta = "context-1m-2025-08-07"

func StripClaudeDateSuffix(id string) string {
	if !strings.HasPrefix(id, "claude-") {
		return id
	}
	return dateSuffix.ReplaceAllString(id, "")
}

func RawModelID(id string) string {
	if !strings.HasPrefix(id, "claude-") {
		return id
	}
	parts := strings.Split(id, "-")
	out := parts[:1]
	for i := 1; i < len(parts); i++ {
		v := parts[i]
		if i+1 < len(parts) && digits.MatchString(v) && digits.MatchString(parts[i+1]) {
			v += "." + parts[i+1]
			i++
		}
		out = append(out, v)
	}
	return strings.Join(out, "-")
}

func PublicModelID(id string) string {
	if !strings.HasPrefix(id, "claude-") {
		return id
	}
	return dotted.ReplaceAllString(StripClaudeDateSuffix(RawModelID(id)), "$1-$2")
}

func versionAtLeast(m []string, major, minor int) bool {
	if m == nil {
		return false
	}
	a, _ := strconv.Atoi(m[1])
	b, _ := strconv.Atoi(m[2])
	return a > major || a == major && b >= minor
}

func DefaultOptionsForModel(id string) *j.Object {
	o := j.NewObject()
	if strings.HasPrefix(id, "claude-") {
		mode := "rewrite-all"
		if versionAtLeast(inlineVersion.FindStringSubmatch(id), 4, 8) {
			mode = "rewrite-disallowed"
		}
		o.Set("inlineSystem", mode)
	}
	return o
}

type VariantIndex struct {
	IDs      []string
	Families map[string][]*j.Object
	catalog  map[string]bool
}

func NewVariantIndex(models *j.Array) *VariantIndex {
	idx := &VariantIndex{Families: map[string][]*j.Object{}, catalog: map[string]bool{}}
	for _, v := range models.All() {
		idx.catalog[StripClaudeDateSuffix(text(obj(v), "id"))] = true
	}
	for _, v := range models.All() {
		m := obj(v)
		id := idx.PublicIDOf(text(m, "id"))
		if _, ok := idx.Families[id]; !ok {
			idx.IDs = append(idx.IDs, id)
		}
		idx.Families[id] = append(idx.Families[id], m)
	}
	return idx
}

func (idx *VariantIndex) split(raw string) (string, string) {
	id := StripClaudeDateSuffix(raw)
	for _, suffix := range variantSuffixes {
		if base, ok := strings.CutSuffix(id, "-"+suffix); ok && (idx.catalog[base] || canonicalBase.MatchString(base)) {
			return base, suffix
		}
	}
	return id, ""
}

func (idx *VariantIndex) PublicIDOf(raw string) string {
	base, _ := idx.split(raw)
	return PublicModelID(base)
}

func (idx *VariantIndex) SuffixOf(raw string) string { _, suffix := idx.split(raw); return suffix }
func ModelSupportsFastVariant(models *j.Array) bool {
	idx := NewVariantIndex(models)
	for _, v := range models.All() {
		if idx.SuffixOf(text(obj(v), "id")) == "fast" {
			return true
		}
	}
	return false
}

func modelLimits(m *j.Object) *j.Object   { return child(child(m, "capabilities"), "limits") }
func modelSupports(m *j.Object) *j.Object { return child(child(m, "capabilities"), "supports") }
func limitPrimitive(v j.Value) (j.Value, error) {
	if v == nil || v == j.Undefined {
		return j.Int(0), nil
	}
	switch n := v.(type) {
	case bool, string:
		return v, nil
	case j.Number:
		if !n.IsRaw() {
			return n, nil
		}
	}
	return common.ToString(v)
}

func supports1M(m *j.Object) (bool, error) {
	if millionContext.MatchString(text(m, "id")) {
		return true, nil
	}
	limits := modelLimits(m)
	if n, ok := limits.Number("max_context_window_tokens"); ok && !n.IsRaw() {
		return n.Float64() >= 1e6, nil
	}
	prompt, err := limitPrimitive(limits.Field("max_prompt_tokens"))
	if err != nil {
		return false, err
	}
	output, err := limitPrimitive(limits.Field("max_output_tokens"))
	if err != nil {
		return false, err
	}
	_, p := prompt.(string)
	_, o := output.(string)
	if p || o {
		return zodx.ToNumber(common.StringOf(prompt)+common.StringOf(output)) >= 1e6, nil
	}
	return zodx.ToNumber(prompt)+zodx.ToNumber(output) >= 1e6, nil
}

func supportsEffort(m *j.Object, effort string) (bool, error) {
	if effort == "" {
		return true, nil
	}
	switch raw := modelSupports(m).Field("reasoning_effort").(type) {
	case string:
		return strings.Contains(raw, effort), nil
	case *j.Array:
		return slices.Contains(raw.Items(), any(effort)), nil
	default:
		if raw == nil || raw == j.Undefined {
			return false, nil
		}
		return false, j.TypeErrorf("model.capabilities?.supports?.reasoning_effort?.includes is not a function")
	}
}

func byPreference(a, b *j.Object) int {
	x, y := text(a, "id"), text(b, "id")
	if c := cmp.Compare(strings.Count(x, "-"), strings.Count(y, "-")); c != 0 {
		return c
	}
	return collation.Compare(x, y)
}

type SelectionHints struct {
	Context1M, Fast bool
	ReasoningEffort string
}

func (idx *VariantIndex) choose(candidates []*j.Object, exact *j.Object, h SelectionHints) (*j.Object, error) {
	var fast []*j.Object
	if h.Fast {
		for _, m := range candidates {
			if idx.SuffixOf(text(m, "id")) == "fast" {
				fast = append(fast, m)
			}
		}
	}
	if len(fast) > 0 {
		candidates = fast
	} else if !h.Context1M && h.ReasoningEffort == "" {
		if exact != nil {
			return exact, nil
		}
		return slices.MinFunc(candidates, byPreference), nil
	}
	var best *j.Object
	bestRank := 3
	for _, m := range candidates {
		long, err := supports1M(m)
		if err != nil {
			return nil, err
		}
		effort := false
		if !h.Context1M || long {
			effort, err = supportsEffort(m, h.ReasoningEffort)
			if err != nil {
				return nil, err
			}
		}
		rank := 2
		if long && effort {
			rank = 0
		} else if h.Context1M && long || !h.Context1M && effort {
			rank = 1
		}
		if rank < bestRank || rank == bestRank && byPreference(m, best) < 0 {
			best, bestRank = m, rank
		}
	}
	return best, nil
}

func ResolveRawModel(models *j.Array, id string, h SelectionHints) (*j.Object, error) {
	idx := NewVariantIndex(models)
	id = RawModelID(StripClaudeDateSuffix(id))
	var exact *j.Object
	for _, v := range models.All() {
		if text(obj(v), "id") == id {
			exact = obj(v)
			break
		}
	}
	if exact != nil && idx.SuffixOf(id) != "" {
		return exact, nil
	}
	group := idx.Families[idx.PublicIDOf(id)]
	if len(group) == 0 {
		return exact, nil
	}
	return idx.choose(group, exact, h)
}

func pickBase(id string, group []*j.Object) *j.Object {
	base := group[0]
	for _, m := range group {
		if text(m, "id") == id {
			return m
		}
		if j.UTF16Len(text(m, "id")) < j.UTF16Len(text(base, "id")) {
			base = m
		}
	}
	return base
}

var limitFields = []string{"max_context_window_tokens", "max_prompt_tokens", "max_output_tokens"}

func appendUniqueStrings(out *j.Array, value any) error {
	seen := make([]j.Value, 0, out.Len())
	for _, existing := range out.Items() {
		seen = append(seen, existing)
	}
	appendUnique := func(item j.Value) {
		for _, existing := range seen {
			if unionValuesEqual(existing, item) {
				return
			}
		}
		seen = append(seen, item)
		out.Append(normalizeParsedJSON(item))
	}
	switch value := value.(type) {
	case string:
		units := j.UTF16Units(value)
		for i := 0; i < len(units); i++ {
			start := i
			if i+1 < len(units) && units[i] >= 0xD800 && units[i] < 0xDC00 && units[i+1] >= 0xDC00 && units[i+1] <= 0xDFFF {
				i++
			}
			appendUnique(j.FromUTF16(units[start : i+1]))
		}
		return nil
	case *j.Array:
		for _, item := range value.All() {
			appendUnique(item)
		}
		return nil
	default:
		return j.TypeErrorf("list is not iterable")
	}
}

func parsedTruthy(value any) bool {
	switch value := value.(type) {
	case nil:
		return false
	case bool:
		return value
	case string:
		return value != ""
	case j.Number:
		f := value.Float64()
		return f != 0 && !math.IsNaN(f)
	}
	return value != j.Undefined
}

func unionValuesEqual(a, b any) bool {
	if left, ok := a.(j.Number); ok {
		right, ok := b.(j.Number)
		if !ok {
			return false
		}
		lf, rf := left.Float64(), right.Float64()
		if math.IsNaN(lf) && math.IsNaN(rf) {
			return true
		}
		return lf == rf
	}
	return a == b
}

func mergeVariantGroup(id string, group []*j.Object) (*j.Object, error) {
	m := pickBase(id, group).ShallowCopy()
	display := m.Field("display_name")
	if display == nil || display == j.Undefined {
		display = m.Field("name")
	}
	if display == nil || display == j.Undefined {
		display = id
	}
	m.Set("id", id)
	m.Set("name", display)
	m.Set("version", id)
	m.Set("display_name", display)
	caps := child(m, "capabilities").ShallowCopy()
	limits := modelLimits(m).ShallowCopy()
	supports := modelSupports(m).ShallowCopy()
	for _, key := range limitFields {
		limits.Delete(key)
		for _, v := range group {
			if n, ok := modelLimits(v).Number(key); ok && (!limits.Has(key) || n.Float64() > number(limits, key)) {
				limits.Set(key, n)
			}
		}
	}
	supports.Delete("reasoning_effort")
	efforts := j.NewArray()
	present := false
	for _, v := range group {
		value := modelSupports(v).Field("reasoning_effort")
		if !parsedTruthy(value) {
			continue
		}
		present = true
		if err := appendUniqueStrings(efforts, value); err != nil {
			return nil, err
		}
	}
	if present {
		supports.Set("reasoning_effort", efforts)
	}
	caps.Set("limits", limits)
	caps.Set("supports", supports)
	m.Set("capabilities", caps)
	return m, nil
}

func MergeVariants(idx *VariantIndex) ([]*j.Object, error) {
	out := make([]*j.Object, len(idx.IDs))
	for i, id := range idx.IDs {
		m, err := mergeVariantGroup(id, idx.Families[id])
		if err != nil {
			return nil, err
		}
		out[i] = m
	}
	return out, nil
}
