package openaichatcompletions

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

func TestVectors(t *testing.T) {
	handlers := testvec.Handlers{}
	for _, name := range []string{"shape", "errors", "usage", "affinity"} {
		handlers[name] = functionVector
	}
	for _, name := range []string{"collect-stream", "normalize-stream", "shape-request", "shim-custom-tool", "stamp-affinity-egress"} {
		handlers["stage-"+name] = stageVector
	}
	runRouteVector := newRouteVector(t)
	for _, file := range []string{"specifics", "affinity", "targets", "candidates", "cancellation", "early-stream", "stream-errors", "upstream-errors"} {
		handlers["scenario-"+file] = runRouteVector
	}
	testvec.RunWith(t, vectorOptions, handlers)
}

var (
	responseID     = regexp.MustCompile("chatcmpl-[0-9a-f]{32}")
	carrierPattern = regexp.MustCompile("[A-Za-z0-9+/_=-]{40,}")
	stackPattern   = regexp.MustCompile(`"stack":"(?:[^"\\]|\\.)*"`)
	entriesPattern = regexp.MustCompile(`"stackEntries":\[(?:"(?:[^"\\]|\\.)*",?)*\]`)
)

func errorValue(err error) *j.Object { return child(object(coretest.Value(err)), "$error") }

func compareGolden(c *testvec.Case, actual *j.Object, inputs map[string]string) {
	c.Helper()
	codec, err := chat.NewAffinityCodec(serverSecret)
	check(c, err)
	tokens := map[string]string{}
	for name, value := range inputs {
		tokens[value] = name
	}
	carriers := j.NewArray()
	var id string
	normalize := func(s string) string {
		s = stackPattern.ReplaceAllString(s, `"stack":"<stack>"`)
		s = entriesPattern.ReplaceAllString(s, `"stackEntries":["<stack>"]`)
		s = responseID.ReplaceAllStringFunc(s, func(v string) string {
			if id != "" && v != id {
				c.Error("response id changed")
			}
			id = v
			return "chatcmpl-{{hex32#1}}"
		})
		return carrierPattern.ReplaceAllStringFunc(s, func(value string) string {
			if name, ok := tokens[value]; ok {
				return name
			}
			for _, domain := range []string{opaqueDomain, detailDomain} {
				blob, err := codec.Unwrap(value, domain)
				check(c, err)
				if blob.Kind != "owned" {
					continue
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
			}
			return value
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
	actual = object(visit(actual))
	if carriers.Len() > 0 {
		actual.Set("affinity", carriers)
	}
	expected := child(c.Raw, "expect")
	for key, want := range expected.All() {
		got := actual.Field(key)
		if key != "downstream" && key != "items" && key != "scalar" {
			got = testvec.AnyOrder(got)
		}
		if diff := testvec.Diff(c.Expect(want), got); diff != "" {
			c.Errorf("%s: %s", key, strings.TrimSpace(diff))
		}
	}
	for k := range actual.All() {
		if !expected.Has(k) {
			c.Errorf("unexpected field %q", k)
		}
	}
}
