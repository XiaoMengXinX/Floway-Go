package chatcommon

import (
	"bytes"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	tv "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func candidate(id, model, key string) catalog.ModelCandidate {
	return catalog.ModelCandidate{Upstream: &shared.UpstreamSnapshot{ID: id}, Model: j.NewObject(j.M("id", model), j.M("upstreamModelId", key))}
}

func identityValue(id AffinityIdentity) *j.Object {
	o := id.AffinityTarget.object()
	o.Set("opaqueBlobCompatibilityIdentity", id.Compatibility)
	return o
}

func projectionValue(p AffinityProjection, ranked bool) *j.Object {
	o := j.NewObject(j.M("kind", p.Kind))
	switch p.Kind {
	case "reject":
		o.Set("requiredTarget", identityValue(p.RequiredTarget))
	case "preserve":
		o.Set("value", p.Value)
	case "remove":
		o.Set("incompatible", p.Incompatible)
		if ranked {
			o.Set("degrades", p.Degrades)
		}
	}
	if ranked && p.Kind != "reject" {
		o.Set("preferred", p.Preferred)
	}
	return o
}

func testAffinity(c *tv.Case) {
	symbol, name := text(c.Raw, "symbol"), text(c.Raw, "name")
	cand := candidate("u1", "m1", "um1")
	rules := obj(c, `{"reasoning":{"effort":"high"}}`)
	compat := obj(c, `{"key":"um1"}`)
	d := DecodedAffinityBlob{Kind: "owned", Value: new("v"), Affinity: AffinityTarget{UpstreamID: "u1", ModelID: "m1"}, Compatibility: compat}
	switch symbol {
	case "affinityIdentity":
		if strings.Contains(name, "with rules") {
			cand.Rules = rules
		}
		if strings.Contains(name, "bound scope") {
			cand.Model.Set("opaqueBlobCompatibilityScope", obj(c, `{"bindToUpstream":true,"key":"shared"}`))
		}
		c.Check(identityValue(NewAffinityIdentity(cand.Upstream, cand.Model, cand.Rules)), nil)
	case "targetCompatibilityIdentity":
		cand.Model.Set("opaqueBlobCompatibilityScope", obj(c, `{"bindToUpstream":true}`))
		c.Check(TargetCompatibilityIdentity(cand.Upstream, cand.Model), nil)
	case "toOpaqueBlobAffinity":
		d.Value = new("v-orig")
		if strings.Contains(name, "synthetic") {
			d.Value = nil
			d.SyntheticItem = true
		}
		a := ToOpaqueBlobAffinity(d)
		o := j.NewObject()
		if a.OriginalValue != nil {
			o.Set("originalValue", *a.OriginalValue)
		}
		if a.SyntheticItem {
			o.Set("syntheticItem", true)
		}
		o.Set("compatibility", a.Compatibility)
		c.Check(o, nil)
	case "affinityIdentityOf":
		d.Affinity.Rules = rules
		c.Check(identityValue(AffinityIdentityOf(d)), nil)
	case "candidateSatisfiesAffinityIdentity":
		cand.Upstream.ID = "u2"
		if strings.HasSuffix(name, "mismatch") {
			cand.Model.Set("upstreamModelId", "um2")
		}
		if strings.HasSuffix(name, "bound") {
			compat.Set("upstreamId", "u1")
		}
		c.Check(CandidateSatisfiesAffinityIdentity(cand, AffinityIdentityOf(d)), nil)
	case "projectOpaqueBlobForTarget":
		a := &OpaqueBlobAffinity{OriginalValue: new("orig"), Compatibility: compat}
		target := compat.ShallowCopy()
		switch {
		case strings.HasSuffix(name, "no value"):
			a.OriginalValue = nil
		case strings.HasSuffix(name, "incompatible"):
			target.Set("key", "um2")
		case strings.HasSuffix(name, "upstream mismatch"):
			target.Set("upstreamId", "u2")
		}
		c.Check(projectionValue(ProjectOpaqueBlobForTarget(a, target), false), nil)
	case "projectOptionalAffinityBlob", "projectRequiredAffinityBlob":
		if strings.Contains(name, "no value") {
			d.Value = nil
		}
		switch {
		case strings.HasSuffix(name, "foreign"):
			d = DecodedAffinityBlob{Kind: "foreign", Value: new("f")}
		case strings.Contains(name, "other model"):
			cand.Model.Set("id", "m2")
		case strings.Contains(name, "incompatible"):
			cand.Model.Set("upstreamModelId", "um2")
		case strings.Contains(name, "non-empty"):
			cand.Rules = rules
		case strings.Contains(name, "alias empty"):
			cand.Rules = j.NewObject()
		}
		project := ProjectOptionalAffinityBlob
		if symbol == "projectRequiredAffinityBlob" {
			project = ProjectRequiredAffinityBlob
		}
		c.Check(projectionValue(project(d, cand), true), nil)
	case "isIncompatibleAffinityProjection":
		var got []bool
		for _, p := range []AffinityProjection{{Kind: "preserve"}, {Kind: "remove", Incompatible: true}, {Kind: "remove"}, {Kind: "reject"}} {
			got = append(got, IsIncompatibleAffinityProjection(p))
		}
		c.Check(got, nil)
	case "incompatibleReasoningParts":
		projections := map[int]AffinityProjection{1: {Kind: "preserve"}, 2: {Kind: "remove", Incompatible: strings.Contains(name, "drops")}}
		dropped := IncompatibleReasoningParts([]bool{true, true, true, false}, projections, func(reasoning bool) bool { return reasoning })
		c.Check(slices.Sorted(maps.Keys(dropped)), nil)
	case "ACCEPT_ALL_AFFINITY_ANALYSIS":
		a := AcceptAllAffinityAnalysis
		r, err := a.EvaluateCandidate(&cand)
		targets := j.NewArray()
		for _, target := range a.RequiredTargets {
			targets.Append(identityValue(target))
		}
		c.Check(j.NewObject(j.M("requiredTargets", targets), j.M("eval", j.NewObject(j.M("kind", r.Kind), j.M("degrades", r.Degrades), j.M("preferred", *r.Preferred)))), err)
	case "selectAffinityCandidates", "defineAffinityAnalysis":
		testRankVector(c, name, AffinityIdentityOf(d))
	case "AffinityCodec.wrap", "AffinityCodec.unwrap":
		testAffinityCodec(c, name, AffinityIdentityOf(d), rules)
	default:
		c.Fatal(symbol)
	}
}

func testRankVector(c *tv.Case, name string, id AffinityIdentity) {
	candidates := []catalog.ModelCandidate{candidate("u1", "m1", "um1"), candidate("u2", "m2", "um2"), candidate("u3", "m3", "um3"), candidate("u4", "m4", "um4")}
	var targets []AffinityIdentity
	switch {
	case strings.Contains(name, "single required"):
		targets = []AffinityIdentity{id}
		candidates = candidates[1:]
	case strings.Contains(name, "duplicate"):
		targets = []AffinityIdentity{id, id}
	case strings.Contains(name, "multiple"):
		targets = []AffinityIdentity{id, NewAffinityIdentity(candidates[1].Upstream, candidates[1].Model, nil)}
	}
	evaluate := func(cand catalog.ModelCandidate) CandidateAffinityRanking {
		switch {
		case strings.Contains(name, "ordering") && cand.Upstream.ID == "u4":
			return CandidateAffinityRanking{}
		case strings.Contains(name, "no preferred") || strings.Contains(name, "duplicate") || strings.Contains(name, "memoized"):
			return CandidateAffinityRanking{Kind: "rejected"}
		}
		return CandidateAffinityRanking{Kind: "accepted", Degrades: strings.Contains(name, "degrading")}
	}
	a := DefineAffinityAnalysis(targets, evaluate)
	// Evaluate individual candidates as well as the routing decision. A pair
	// of distinct requirements preempts evaluation in SelectAffinityCandidates.
	out, _, err := SelectAffinityCandidates(candidates, a)
	if len(targets) > 1 && len(a.RequiredTargets) > 1 && err == nil {
		_, err = a.EvaluateCandidate(&candidates[0])
	}
	var ids []string
	for _, v := range out {
		ids = append(ids, v.Upstream.ID)
	}
	c.Check(ids, err)
}

func decodedValue(d DecodedAffinityBlob) *j.Object {
	o := j.NewObject(j.M("kind", d.Kind))
	if d.Value != nil {
		o.Set("value", *d.Value)
	}
	if d.Kind == "owned" {
		o.Set("version", j.Int(int64(d.Version)))
		if d.Origin != "" {
			o.Set("origin", string(d.Origin))
		}
		if d.SyntheticItem {
			o.Set("syntheticItem", true)
		}
		o.Set("affinity", d.Affinity.object())
		o.Set("opaqueBlobCompatibilityIdentity", d.Compatibility)
	}
	return o
}

func testAffinityCodec(c *tv.Case, name string, id AffinityIdentity, rules *j.Object) {
	codec, err := NewAffinityCodec(testSecret)
	if err != nil {
		c.Fatal(err)
	}
	other, err := NewAffinityCodec(strings.Repeat("22", 32))
	if err != nil {
		c.Fatal(err)
	}
	domain := "test"
	var v *string
	var options AffinityWrapOptions
	switch strings.TrimPrefix(name, "AffinityCodec ") {
	case "unwrap foreign strings":
		got := j.NewArray()
		for _, s := range []string{"plain", "", "eyJhIjoxfQ", strings.Repeat("a", 100)} {
			d, err := codec.Unwrap(s, domain)
			if err != nil {
				c.Fatal(err)
			}
			got.Append(decodedValue(d))
		}
		c.Check(got, nil)
		return
	case "wrap/unwrap raw value":
		v = new("opaque-raw")
	case "wrap/unwrap empty string":
		v = new("")
	case "wrap/unwrap undefined value":
	case "wrap/unwrap syntheticItem":
		options.SyntheticItem = true
	case "wrap/unwrap with rules":
		v = new("v")
		id.Rules = rules
	case "wrap synthetic with value throws":
		options.SyntheticItem = true
		v = new("v")
	case "wrap base64 opaque value":
		v = new("base64:AAEC")
	case "wrap base64url opaque value":
		v = new("base64url:AAEC")
	case "wrap oversized domain throws":
		domain = strings.Repeat("a", 65536)
	default:
		c.Fatal(name)
	}
	wrapped, err := codec.Wrap(v, id, domain, options)
	if strings.HasSuffix(name, "throws") {
		if err == nil {
			c.Fatal("expected wrap error")
		}
		c.Check(j.NewObject(j.M("name", tv.ErrorName(err)), j.M("message", err.Error())), nil)
		return
	}
	if err != nil {
		c.Fatal(err)
	}
	want := object(c.Raw, "result")
	golden := text(want, "wrapped")
	// The vectors supply the carrier but no domain or secret. Compare the
	// wire framing, then authenticate the roundtrip with the synthetic pair.
	original, trailer, ok := core.SplitOpaqueTrailer(golden, 28)
	raw, encrypted, valid := core.SplitOpaqueTrailer(wrapped, 28)
	if !ok || !valid || !bytes.Equal(original, raw) || len(trailer) != len(encrypted) {
		c.Fatal("carrier framing mismatch")
	}
	decoded, err := codec.Unwrap(wrapped, domain)
	if err != nil {
		c.Fatal(err)
	}
	c.Diff("unwrapped", want.Field("unwrapped"), decodedValue(decoded))
	for _, tc := range []struct {
		field, domain string
		codec         *AffinityCodec
	}{{"wrongDomain", "other", codec}, {"wrongSecret", domain, other}} {
		foreign, err := tc.codec.Unwrap(golden, tc.domain)
		if err != nil {
			c.Fatal(err)
		}
		c.Diff(tc.field, want.Field(tc.field), decodedValue(foreign))
		foreign, err = tc.codec.Unwrap(wrapped, tc.domain)
		if err != nil || foreign.Kind != "foreign" || *foreign.Value != wrapped {
			c.Error(tc.field, err)
		}
	}
}

func TestAffinityRanking(t *testing.T) {
	t.Parallel()
	cs := []catalog.ModelCandidate{candidate("d", "m1", "k"), candidate("c", "m2", "k"), candidate("p", "m3", "k")}
	id := NewAffinityIdentity(cs[0].Upstream, cs[0].Model, nil)
	same := NewAffinityIdentity(cs[1].Upstream, cs[1].Model, nil)
	var calls atomic.Int32
	a := DefineAffinityAnalysis([]AffinityIdentity{id, same}, func(c catalog.ModelCandidate) CandidateAffinityRanking {
		calls.Add(1)
		return CandidateAffinityRanking{Kind: "accepted", Preferred: new(c.Upstream.ID == "p"), Degrades: c.Upstream.ID == "d"}
	})
	if len(a.RequiredTargets) != 1 || a.RequiredTargets[0].UpstreamID != "d" {
		t.Fatal(a.RequiredTargets)
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			out, msg, err := SelectAffinityCandidates(cs, a)
			if err != nil || msg != "" || len(out) != 3 || out[0].Upstream.ID != "p" || out[1].Upstream.ID != "c" || out[2].Upstream.ID != "d" {
				t.Error(out, msg, err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
	changed := candidate("u", "m4", "different")
	other := NewAffinityIdentity(changed.Upstream, changed.Model, nil)
	_, msg, err := SelectAffinityCandidates(cs, DefineAffinityAnalysis([]AffinityIdentity{id, other}, nil))
	if err != nil || msg != "Client-carried state requires multiple incompatible targets: 'd/m1', 'u/m4'." {
		t.Fatal(msg, err)
	}
	_, msg, err = SelectAffinityCandidates(cs, DefineAffinityAnalysis([]AffinityIdentity{other}, func(catalog.ModelCandidate) CandidateAffinityRanking {
		return CandidateAffinityRanking{Kind: "rejected"}
	}))
	if err != nil || msg != "Client-carried state requires unavailable target 'u/m4'." {
		t.Fatal(msg, err)
	}
}

func TestAffinityCarrier(t *testing.T) {
	t.Parallel()
	if _, err := NewAffinityCodec(strings.Repeat("A", 64)); err == nil || err.Error() != "serverSecret must be exactly 64 lowercase hexadecimal characters" {
		t.Fatal(err)
	}
	codec, err := NewAffinityCodec(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	cand := candidate("u", "m", "bound")
	id := NewAffinityIdentity(cand.Upstream, cand.Model, nil)
	for _, s := range []string{"AAEC", "-_8", "😀", "AA=="} {
		wrapped, err := codec.Wrap(&s, id, "域", AffinityWrapOptions{})
		if err != nil {
			t.Fatal(err)
		}
		d, err := codec.Unwrap(wrapped, "域")
		if err != nil || d.Kind != "owned" || *d.Value != s || !j.Equal(d.Compatibility, id.Compatibility) {
			t.Fatal(s, d, err)
		}
	}
	id.Rules = j.NewObject(j.M("x", strings.Repeat("a", 65536)))
	if _, err := codec.Wrap(nil, id, "domain", AffinityWrapOptions{}); err == nil || err.Error() != "Encrypted affinity data exceeds the 2-byte length marker" {
		t.Fatal(err)
	}
}

func TestAffinityDataValidation(t *testing.T) {
	t.Parallel()
	valid := obj(t, `{"version":2,"affinity":{"upstreamId":"u","modelId":"m"},"opaqueBlobCompatibilityIdentity":{"key":"k"}}`)
	for _, change := range []string{
		`{"extra":true}`, `{"version":1}`, `{"syntheticItem":false}`, `{"origin":"other"}`, `{"origin":"raw","syntheticItem":true}`,
		`{"affinity":{"upstreamId":"u","modelId":"m","rules":[]}}`, `{"affinity":{"upstreamId":"u","modelId":"m","value":1}}`,
		`{"opaqueBlobCompatibilityIdentity":{"key":""}}`, `{"opaqueBlobCompatibilityIdentity":{"key":"k","upstreamId":null}}`,
	} {
		v := valid.ShallowCopy()
		v.Assign(obj(t, change))
		if _, ok := parseAffinityData(v); ok {
			t.Errorf("accepted %s", change)
		}
	}
}

func TestOpaqueAffinitySurvivesObjectSpread(t *testing.T) {
	slots := OpaqueBlobAffinitySlots{"signature": {SyntheticItem: true}}
	marked := WithOpaqueBlobAffinity(j.NewObject(j.M("text", "a")), slots)
	assigned := j.NewObject()
	assigned.Assign(marked)
	for _, copy := range []*j.Object{marked.ShallowCopy(), assigned} {
		if ReadOpaqueBlobAffinitySlots(copy)["signature"] != slots["signature"] {
			t.Fatal("lost affinity during copy")
		}
		encoded, err := j.Encode(copy)
		if err != nil || string(encoded) != "{\"text\":\"a\"}" {
			t.Fatalf("JSON = %s, err = %v", encoded, err)
		}
		if HasOpaqueBlobAffinity(StripOpaqueBlobAffinity(copy)) || !HasOpaqueBlobAffinity(copy) {
			t.Fatal("strip must only affect the new object")
		}
	}
}
