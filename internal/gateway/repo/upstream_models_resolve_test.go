package repo

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestResolveModelFormsAndRestrictions(t *testing.T) {
	db := openMigrated(t)
	r := New(db, Options{})
	for _, id := range []string{"a", "b", "c", "d"} {
		reviewUpstream(t, r, id)
	}
	for _, query := range []string{
		`UPDATE upstreams SET model_prefix='p/', model_prefix_addressable=CASE id WHEN 'c' THEN 'prefixed' ELSE 'both' END,
			model_prefix_listed='prefixed' WHERE id IN ('a','c')`,
		`UPDATE upstreams SET enabled=0 WHERE id='d'`,
		`INSERT INTO upstream_models(upstream_id,model_id,upstream_model_id,kind,source,disabled,model_json)
			SELECT id,'m','m','generation','auto',0,'{"id":"m"}' FROM upstreams`,
		`INSERT INTO upstream_models(upstream_id,model_id,upstream_model_id,kind,source,disabled,model_json)
			SELECT id,'p/m','p/m','generation','auto',id='b','{"id":"p/m"}' FROM upstreams`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		models, upstreams, want []string
	}{
		{[]string{"m"}, nil, []string{"a:m", "b:m"}},
		{[]string{"m", "missing"}, nil, []string{"a:m", "b:m"}},
		{[]string{"m"}, []string{"b"}, []string{"b:m"}},
		{[]string{"p/m", "m"}, []string{"a"}, []string{"a:m", "a:p/m", "a:+p/m"}},
		{[]string{"m"}, []string{"c"}, nil},
		{[]string{"m"}, []string{"d"}, nil},
		{[]string{"m"}, []string{"a", "b", "a"}, []string{"b:m", "a:m"}},
		{[]string{"m"}, []string{}, nil},
		{[]string{"p/m"}, nil, []string{"a:p/m", "a:+p/m", "c:+p/m"}},
		{[]string{"", "p/m", "m", "m"}, []string{"c", "a"}, []string{"c:+p/m", "a:m", "a:p/m", "a:+p/m"}},
	} {
		matches, err := r.UpstreamModels.Resolve(t.Context(), ModelResolution{ModelIDs: tc.models, UpstreamIDs: tc.upstreams})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for i, m := range matches {
			if i > 0 && matches[i-1].Upstream.ID == m.Upstream.ID && matches[i-1].Upstream != m.Upstream {
				t.Fatal("matches must share the upstream record")
			}
			id := m.MatchedInputID
			if m.MatchedForm == shared.Prefixed {
				id = "+" + id
			}
			got = append(got, m.Upstream.ID+":"+id)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("models %v upstreams %v: got %v, want %v", tc.models, tc.upstreams, got, tc.want)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.UpstreamModels.Resolve(ctx, ModelResolution{ModelIDs: []string{"m"}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled resolve: %v", err)
	}
}

func TestResolveModelKindOrderAndErrors(t *testing.T) {
	db := openMigrated(t)
	r := New(db, Options{})
	for _, id := range []string{"a", "b"} {
		reviewUpstream(t, r, id)
	}
	if _, err := db.Exec(`INSERT INTO upstream_models(upstream_id,model_id,upstream_model_id,kind,source,disabled,model_json) VALUES
		('a','m','m','generation','auto',0,'{"kind":"generation"}'),
		('a','m','m','embedding','auto',0,'{"kind":"embedding"}'),
		('b','m','m','generation','auto',0,'{"kind":"generation"}')`); err != nil {
		t.Fatal(err)
	}
	in := ModelResolution{ModelIDs: []string{"m"}, UpstreamIDs: []string{"a"}}
	matches, err := r.UpstreamModels.Resolve(t.Context(), in)
	if err != nil || len(matches) != 2 {
		t.Fatalf("matches = %v, err = %v", matches, err)
	}
	for i, kind := range []string{"embedding", "generation"} {
		if got := matches[i].Model.(shared.Model).Field("kind"); got != kind {
			t.Errorf("match %d: got %v, want %s", i, got, kind)
		}
	}
	if _, err := db.Exec(`UPDATE upstream_models SET model_json='{' WHERE upstream_id='a';
		UPDATE upstreams SET version=9007199254740992 WHERE id='b'`); err != nil {
		t.Fatal(err)
	}
	// Preference sorting happens after decoding in upstream order.
	for _, ids := range [][]string{nil, {"b", "a"}} {
		in.UpstreamIDs = ids
		if _, err := r.UpstreamModels.Resolve(t.Context(), in); err == nil || err.Error() != "Malformed upstream model JSON for a" {
			t.Errorf("filter %v: %v", in.UpstreamIDs, err)
		}
	}
}
