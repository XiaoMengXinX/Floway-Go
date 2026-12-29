package routetest

import (
	"regexp"
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func literal(_ *testvec.Decoder, o *j.Object) (any, error) { return o, nil }

var Options = testvec.Options{Markers: testvec.Markers{"$error": literal, "$err": literal}}

var (
	idPattern    = regexp.MustCompile("cmpl-[a-f0-9]{32}")
	stackPattern = regexp.MustCompile(`"stack":"(?:[^"\\]|\\.)*"`)
	stackEntries = regexp.MustCompile(`"stackEntries":\[(?:"(?:[^"\\]|\\.)*",?)*\]`)
)

func (r *run) normalize(v any) any {
	switch x := v.(type) {
	case *j.Object:
		for k, value := range x.All() {
			switch k {
			case "stack":
				x.Set(k, "<stack>")
			case "stackEntries":
				x.Set(k, j.NewArray("<stack>"))
			default:
				x.Set(k, r.normalize(value))
			}
		}
	case *j.Array:
		for i, value := range x.All() {
			x.Set(i, r.normalize(value))
		}
	case string:
		x = stackPattern.ReplaceAllString(x, `"stack":"<stack>"`)
		x = stackEntries.ReplaceAllString(x, `"stackEntries":["<stack>"]`)
		return idPattern.ReplaceAllStringFunc(x, func(id string) string {
			if r.id == "" {
				r.id = id
			} else if id != r.id {
				r.t.Errorf("response ID changed from %s to %s", r.id, id)
			}
			return "cmpl-<hex32>"
		})
	}
	return v
}

func orderedTrace(a *j.Array) (*j.Array, map[int]string) {
	out := j.NewArray()
	closed := map[int]string{}
	for _, v := range a.All() {
		event := v.(*j.Array)
		switch event.At(0) {
		case "eof", "cancelBody":
			closed[int(event.At(1).(j.Number).Float64())] = event.At(0).(string)
		default:
			out.Append(v)
		}
	}
	return out, closed
}

func compare(c *testvec.Case, actual *j.Object) {
	want := obj(c.Raw, "expect").ShallowCopy()
	if trace := list(want, "trace"); trace != nil {
		expected, required := orderedTrace(trace)
		got, closed := orderedTrace(list(actual, "trace"))
		// The upstream reader can consume the tail after a terminal SSE
		// event. Client abort and early consumer stop require cancellation.
		strict := c.Raw.Has("consume") || c.Raw.Has("abortAfterItem")
		for _, event := range expected.All() {
			if event.(*j.Array).At(0) == "abort" {
				strict = true
			}
		}
		for i, end := range required {
			if closed[i] == "" || strict && end == "cancelBody" && closed[i] != end {
				c.Errorf("body %d ended with %q, expected %q", i, closed[i], end)
			}
		}
		want.Set("trace", expected)
		actual.Set("trace", got)
	}
	for i, v := range list(want, "dispatches").All() {
		got := list(actual, "dispatches")
		if i >= got.Len() {
			break
		}
		c.Diff("ordered payload", v.(*j.Object).Field("payload"), got.At(i).(*j.Object).Field("payload"))
	}
	for key, expected := range want.All() {
		if diff := testvec.Diff(c.Expect(expected), testvec.AnyOrder(actual.Field(key))); diff != "" {
			c.Errorf("%s: %s", key, strings.TrimSpace(diff))
		}
	}
	for key := range actual.All() {
		if !want.Has(key) {
			c.Errorf("unexpected %s: %v", key, actual.Field(key))
		}
	}
}
