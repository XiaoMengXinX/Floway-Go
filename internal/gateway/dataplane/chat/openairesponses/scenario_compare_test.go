package openairesponses

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	tv "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

var placeholder = regexp.MustCompile(`«(?:blob)?[0-9]+»`)
var generatedID = regexp.MustCompile(`^(?:(?:resp|stored|cc_replay|msg|cmp|rs|ws|fc|ig)_)(«[0-9]+»)$`)
var hexSuffix = regexp.MustCompile(`^[a-f0-9]+$`)

type scenarioValues struct {
	t        *testing.T
	vectors  *tv.Case
	blobs    *j.Object
	resolved map[string]string
	codec    *chat.AffinityCodec
	sidecars *chat.SidecarCodecFactory
	schema   *j.Object
}

func newValues(t *testing.T, v *tv.Case, secret string) *scenarioValues {
	codec, err := chat.NewAffinityCodec(secret)
	mustOK(t, err)
	sidecars, err := chat.NewSidecarCodecFactory(secret)
	mustOK(t, err)
	raw, err := os.ReadFile("testdata/vectors/web-search-tool.json")
	mustOK(t, err)
	data, err := j.Parse(string(raw))
	mustOK(t, err)
	schema := obj(obj(obj(asObj(data.(*j.Array).At(0)), "result"), "tool"), "parameters")
	return &scenarioValues{t, v, obj(v.Raw, "blobs"), map[string]string{}, codec, sidecars, schema}
}
func (v *scenarioValues) expand(text string) string {
	return placeholder.ReplaceAllStringFunc(text, func(mark string) string {
		if value, ok := v.resolved[mark]; ok {
			return value
		}
		return mark
	})
}
func (v *scenarioValues) input(value any) any {
	switch x := value.(type) {
	case string:
		return v.expand(x)
	case *j.Array:
		a := j.NewArray()
		for _, child := range x.All() {
			a.Append(v.input(child))
		}
		return a
	case *j.Object:
		if x.Has("$utf8") || x.Has("$lazyText") || x.Has("$bytes") || x.Has("$undefined") {
			return v.vectors.Decode(x)
		}
		if x.Has("$schemaOf") {
			return v.schema
		}
		o := j.NewObject()
		for key, child := range x.All() {
			o.Define(key, v.input(child))
		}
		return o
	}
	return value
}
func (v *scenarioValues) bind(mark, actual string) {
	if old, ok := v.resolved[mark]; ok {
		if old != actual {
			v.t.Errorf("%s changed value", mark)
		}
		return
	}
	for k, val := range v.resolved {
		if val == actual && strings.HasPrefix(k, "«blob") == strings.HasPrefix(mark, "«blob") {
			v.t.Errorf("same value for %s and %s", k, mark)
		}
	}
	v.resolved[mark] = actual
	if !strings.HasPrefix(mark, "«blob") {
		return
	}
	spec := obj(v.blobs, mark)
	if a := obj(spec, "affinity"); a != nil {
		d, err := v.codec.Unwrap(actual, str(a, "domain"))
		mustOK(v.t, err)
		if d.Kind != "owned" {
			v.t.Fatalf("%s is not an owned affinity", mark)
		}
		affinity := j.NewObject(j.M("upstreamId", d.Affinity.UpstreamID), j.M("modelId", d.Affinity.ModelID))
		if d.Affinity.Rules != nil {
			affinity.Set("rules", d.Affinity.Rules)
		}
		got := j.NewObject(j.M("domain", str(a, "domain")), j.M("affinity", affinity), j.M("opaqueBlobCompatibilityIdentity", d.Compatibility))
		if d.SyntheticItem {
			got.Set("syntheticItem", true)
		}
		if d.Value != nil {
			got.Set("value", *d.Value)
			got.Set("origin", string(d.Origin))
		}
		v.compare(mark, a, got)
	} else if s := obj(spec, "sidecar"); s != nil {
		codec := v.sidecars.CodecFor(chat.SidecarDomain(integer(s.Field("domain"))))
		payload, ok, err := codec.Decode(actual)
		mustOK(v.t, err)
		if !ok {
			v.t.Fatalf("%s did not decode", mark)
		}
		v.compare(mark, s.Field("payload"), payload)
	} else {
		v.t.Fatalf("no blob description for %s", mark)
	}
}
func (v *scenarioValues) learn(want, got any) {
	switch w := want.(type) {
	case string:
		s, ok := got.(string)
		if !ok {
			return
		}
		if strings.HasPrefix(w, "{") && strings.HasPrefix(s, "{") {
			a, e1 := j.Parse(w)
			b, e2 := j.Parse(s)
			if e1 == nil && e2 == nil {
				v.learn(a, b)
				return
			}
		}
		if loc := placeholder.FindStringIndex(w); loc != nil && strings.HasPrefix(s, w[:loc[0]]) && strings.HasSuffix(s, w[loc[1]:]) && len(s) > len(w)-(loc[1]-loc[0]) {
			value := s[loc[0] : len(s)-(len(w)-loc[1])]
			if generatedID.MatchString(w) {
				length := 32
				if strings.HasPrefix(w, "cc_replay_") {
					length = 24
				}
				if len(value) != length || !hexSuffix.MatchString(value) {
					v.t.Errorf("invalid generated id for %s: %q", w, s)
				}
			}
			v.bind(w[loc[0]:loc[1]], value)
		}
	case *j.Array:
		a, _ := got.(*j.Array)
		for i, x := range w.All() {
			if i < a.Len() {
				v.learn(x, a.At(i))
			}
		}
	case *j.Object:
		a := asObj(got)
		for k, x := range w.All() {
			v.learn(x, a.Field(k))
		}
	}
}

var stackPattern = regexp.MustCompile(`"stack":"(?:[^"\\]|\\.)*"`)

func (v *scenarioValues) compare(label string, want, got any) {
	v.t.Helper()
	v.learn(want, got)
	expected := v.input(want)
	if diff := tv.Diff(expected, tv.AnyOrder(got)); diff != "" {
		v.t.Errorf("%s: %.500s", label, diff)
	}
}
func (v *scenarioValues) wire(label, want, got string) {
	v.t.Helper()
	got = stackPattern.ReplaceAllString(got, `"stack":"<stack>"`)
	v.learn(want, got)
	expected := v.expand(want)
	if got != expected {
		i := 0
		for i < min(len(got), len(expected)) && got[i] == expected[i] {
			i++
		}
		v.t.Errorf("%s at byte %d: got %.155s, want %.155s", label, i, got[i:], expected[i:])
	}
}
func (v *scenarioValues) messages(label string, want, got *j.Array) {
	v.t.Helper()
	if want.Len() != got.Len() {
		v.t.Errorf("%s count %d, want %d", label, got.Len(), want.Len())
	}
	for i := 0; i < min(want.Len(), got.Len()); i++ {
		a, b := want.At(i), got.At(i)
		key := fmt.Sprintf("%s[%d]", label, i)
		if label == "sent" {
			v.wire(key, asString(a), asString(b))
			continue
		}
		if w, ok := asObj(a).String("data"); ok {
			v.wire(key, w, str(asObj(b), "data"))
			v.compare(key, without(asObj(a), "data"), without(asObj(b), "data"))
		} else {
			v.compare(key, a, b)
		}
	}
}
func contractTrace(rows *j.Array, turns bool) *j.Array {
	a := j.NewArray()
	for _, row := range rows.All() {
		r := row.(*j.Array)
		switch r.At(0) {
		case "turn.persistDump", "turn.create":
			if turns {
				a.Append(r)
			}
		case "repo.items.refresh", "repo.items.insert", "repo.snapshots.insert", "upstream.request", "upstream.aborted", "upstream.interrupt", "upstream.eof", "search", "fetchPage", "fetch", "file.get", "file.getStream", "frame", "image.compressToWebp", "abort":
			if !turns {
				a.Append(r)
			}
		}
	}
	return a
}
func (v *scenarioValues) checkStep(want, got *j.Object, x *exchanges, db *scenarioDB) {
	v.t.Helper()
	x.mu.Lock()
	defer x.mu.Unlock()
	db.mu.Lock()
	defer db.mu.Unlock()
	for _, k := range []string{"status", "headers", "panic", "streamPanic"} {
		v.compare(k, want.Field(k), got.Field(k))
	}
	if w, ok := want.String("body"); ok {
		v.wire("body", w, str(got, "body"))
	} else {
		v.compare("body", want.Field("body"), got.Field("body"))
	}
	for _, k := range []string{"frames", "sent"} {
		v.messages(k, arr(want, k), arr(got, k))
	}
	if a := arr(want, "requests"); a != nil || x.requests.Len() > 0 {
		v.compare("requests", a, x.requests)
	}
	if a := arr(want, "usage"); a != nil || db.usage.Len() > 0 {
		v.compare("usage", a, db.usage)
	}
	v.compare("trace", contractTrace(arr(want, "trace"), false), contractTrace(x.trace, false))
	wantEvents, wantSuccess := splitDumpTrace(dumpTrace(arr(want, "trace")))
	gotEvents, gotSuccess := splitDumpTrace(dumpTrace(x.trace))
	v.compare("dump", wantEvents, gotEvents)
	v.compare("dump success", wantSuccess, gotSuccess)
	v.compare("turns", contractTrace(arr(want, "trace"), true), contractTrace(x.trace, true))
	x.trace = j.NewArray()
	x.requests = j.NewArray()
	db.usage = j.NewArray()
}
