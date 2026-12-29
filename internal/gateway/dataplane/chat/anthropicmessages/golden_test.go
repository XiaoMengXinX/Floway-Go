package anthropicmessages

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

var (
	responseID     = regexp.MustCompile("(?:msg|req)_[0-9a-f]{24}")
	carrierPattern = regexp.MustCompile("[A-Za-z0-9+/_=-]{40,}")
	stackPattern   = regexp.MustCompile(`"stack":"(?:[^"\\]|\\.)*"`)
	entriesPattern = regexp.MustCompile(`"stackEntries":\[(?:"(?:[^"\\]|\\.)*",?)*\]`)
)

func errorValue(err error) *j.Object { return child(object(coretest.Value(err)), "$error") }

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
	normalize := func(s string) string {
		s = stackPattern.ReplaceAllString(s, `"stack":"<stack>"`)
		s = entriesPattern.ReplaceAllString(s, `"stackEntries":["<stack>"]`)
		s = responseID.ReplaceAllStringFunc(s, func(v string) string {
			if id != "" && v != id {
				c.Error("response id changed")
			}
			id = v
			return v[:4] + "{{hex24#1}}"
		})
		return carrierPattern.ReplaceAllStringFunc(s, func(value string) string {
			if name, ok := tokens[value]; ok {
				return name
			}
			for _, domain := range []string{signatureDomain, redactedDomain} {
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
	return actual
}

func compareGolden(c *testvec.Case, actual *j.Object, inputs map[string]string) {
	actual = normalizeGolden(c, actual, inputs)
	expected := child(c.Raw, "expect")
	for key, want := range expected.All() {
		// Detached metering workers run concurrently across failover attempts.
		if key == "performance" {
			if diff := diffUnordered(c.Expect(want), actual.Field(key)); diff != "" {
				c.Errorf("%s: %s", key, strings.TrimSpace(diff))
			}
			continue
		}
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

func diffUnordered(want, got any) string {
	wantArray, wantOK := want.(*j.Array)
	gotArray, gotOK := got.(*j.Array)
	if !wantOK || !gotOK {
		return testvec.Diff(want, got)
	}
	if wantArray.Len() != gotArray.Len() {
		return fmt.Sprintf("got %d items, want %d", gotArray.Len(), wantArray.Len())
	}
	remaining := slices.Clone(gotArray.Items())
	for i, w := range wantArray.Items() {
		match := slices.IndexFunc(remaining, func(g any) bool {
			return testvec.Diff(w, testvec.AnyOrder(g)) == ""
		})
		if match < 0 {
			return fmt.Sprintf("[%d]: %s", i, testvec.Diff(w, testvec.AnyOrder(remaining[0])))
		}
		remaining = slices.Delete(remaining, match, match+1)
	}
	return ""
}

func TestDiffUnordered(t *testing.T) {
	a := j.NewArray(fields("name", "a"), fields("name", "b"))
	b := j.NewArray(fields("name", "b"), fields("name", "a"))
	if diff := diffUnordered(a, b); diff != "" {
		t.Fatalf("order should not matter: %s", diff)
	}
	if diff := diffUnordered(a, j.NewArray(fields("name", "b"), fields("name", "c"))); diff == "" {
		t.Fatal("different item accepted")
	}
	duplicate := j.NewArray(fields("name", "a"), fields("name", "a"))
	if diff := diffUnordered(duplicate, j.NewArray(fields("name", "a"), fields("name", "b"))); diff == "" {
		t.Fatal("missing duplicate accepted")
	}
}
