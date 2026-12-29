package geminigeneratecontent

import (
	"fmt"
	"regexp"
	"strings"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

var (
	bareResponseID    = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)
	generated         = regexp.MustCompile(`(gs|gi|uc)_[0-9a-f]{16}`)
	responseIDPattern = regexp.MustCompile(`"responseId":"[A-Za-z0-9_-]{22}"`)
	carrierPattern    = regexp.MustCompile("[A-Za-z0-9+/_=-]{40,}")
	stackPattern      = regexp.MustCompile(`"stack":"(?:[^"\\]|\\.)*"`)
	entriesPattern    = regexp.MustCompile(`"stackEntries":\[(?:"(?:[^"\\]|\\.)*",?)*\]`)
)

func errorValue(err error) *j.Object { return field(as(coretest.Value(err)), "$error") }

func normalizeGolden(c *testvec.Case, actual *j.Object, inputs map[string]string) *j.Object {
	c.Helper()
	codec, err := chat.NewAffinityCodec(serverSecret)
	check(c, err)
	tokens := map[string]string{}
	for name, value := range inputs {
		tokens[value] = name
	}
	carriers := j.NewArray()
	var id string
	ids := map[string]string{}
	normalizeID := func(v string) string {
		if id != "" && v != id {
			c.Error("response id changed")
		}
		id = v
		return "{{b64url22#1}}"
	}
	normalize := func(s string) string {
		s = generated.ReplaceAllStringFunc(s, func(v string) string {
			if ids[v] == "" {
				ids[v] = fmt.Sprintf("%s{{hex16#%d}}", v[:3], len(ids)+1)
			}
			return ids[v]
		})
		s = stackPattern.ReplaceAllString(s, `"stack":"<stack>"`)
		s = entriesPattern.ReplaceAllString(s, `"stackEntries":["<stack>"]`)
		s = responseIDPattern.ReplaceAllStringFunc(s, func(v string) string {
			return `"responseId":"` + normalizeID(v[len(`"responseId":"`):len(v)-1]) + `"`
		})
		return carrierPattern.ReplaceAllStringFunc(s, func(value string) string {
			if name, ok := tokens[value]; ok {
				return name
			}
			domain := affinityDomain
			blob, err := codec.Unwrap(value, domain)
			check(c, err)
			if blob.Kind != "owned" {
				return value
			}
			meta := fields("domain", domain, "upstreamId", blob.Affinity.UpstreamID, "modelId", blob.Affinity.ModelID, "compatibility", blob.Compatibility)
			if blob.Value != nil {
				meta.Set("value", *blob.Value)
			}
			if blob.SyntheticItem {
				meta.Set("syntheticItem", true)
			}
			if blob.Affinity.Rules != nil {
				meta.Set("rules", blob.Affinity.Rules)
			}
			carriers.Append(meta)
			name := fmt.Sprintf("{{affinity#%d}}", carriers.Len())
			tokens[value] = name
			return name
		})
	}
	var visit func(any) any
	visit = func(v any) any {
		switch x := v.(type) {
		case string:
			return normalize(x)
		case []byte:
			return []byte(normalize(string(x)))
		case *j.Object:
			out := j.NewObject()
			for k, val := range x.All() {
				switch k {
				case "responseId":
					if s, ok := val.(string); ok && bareResponseID.MatchString(s) {
						out.Set(k, normalizeID(s))
					} else {
						out.Set(k, visit(val))
					}
				case "stack":
					out.Set(k, "<stack>")
				case "stackEntries":
					out.Set(k, j.NewArray("<stack>"))
				default:
					out.Set(k, visit(val))
				}
			}
			return out
		case *j.Array:
			out := j.NewArray()
			for _, val := range x.All() {
				out.Append(visit(val))
			}
			return out
		}
		return v
	}
	actual = as(visit(actual))
	if carriers.Len() > 0 {
		actual.Set("affinity", carriers)
	}
	return actual
}
func compareGolden(c *testvec.Case, actual *j.Object, inputs map[string]string) {
	actual = normalizeGolden(c, actual, inputs)
	expected := field(c.Raw, "expect")
	for key, want := range expected.All() {
		if diff := testvec.Diff(c.Expect(want), testvec.AnyOrder(actual.Field(key))); diff != "" {
			c.Errorf("%s: %s", key, strings.TrimSpace(diff))
		}
	}
	for k := range actual.All() {
		if !expected.Has(k) {
			c.Errorf("unexpected field %q", k)
		}
	}
}
