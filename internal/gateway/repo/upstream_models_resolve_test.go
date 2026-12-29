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
