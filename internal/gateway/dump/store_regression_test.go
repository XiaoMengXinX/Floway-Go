package dump

import (
	"errors"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestHydrateUpstreamColumnTypes(t *testing.T) {
	t.Parallel()
	id, name := "u1", "Alpha"
	for _, tc := range []struct {
		name      string
		kind, hue any
		wantErr   string
		wantCause string
	}{
		{"text hue", "custom", "abc", "Invalid upstream hue for u1", "upstreamHue must be a number, got string"},
		{"null hue", "custom", nil, "Invalid upstream hue for u1", "upstreamHue must be a number, got object"},
		{"null kind", nil, int64(210), "Invalid upstream kind for u1", "Invalid upstream kind: "},
		{"valid", "custom", int64(210), "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := metadataRow{upstreamID: &id, name: &name, kind: tc.kind, hue: tc.hue}
			_, err := row.hydrateUpstream()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || err.Error() != tc.wantErr {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			cause := errors.Unwrap(err)
			if cause == nil || !strings.Contains(cause.Error(), tc.wantCause) {
				t.Fatalf("cause = %v, want %q", cause, tc.wantCause)
			}
		})
	}
}

func TestHydrateUpstreamPreservesDynamicKind(t *testing.T) {
	t.Parallel()
	id, name := "u1", "Alpha"
	for _, tc := range []struct {
		name string
		kind any
		want any
	}{
		{"integer", int64(5), jsonx.Int(5)},
		{"blob", []byte{0x35}, []byte{0x35}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := metadataRow{upstreamID: &id, name: &name, kind: tc.kind, hue: int64(210)}
			got, err := row.hydrateUpstream()
			if err != nil {
				t.Fatal(err)
			}
			ref := got.(*jsonx.Object)
			if !jsonx.Equal(ref.Field("kind"), tc.want) {
				t.Errorf("kind = %#v, want %#v", ref.Field("kind"), tc.want)
			}
		})
	}
}

func TestDisconnectedFailureFilter(t *testing.T) {
	s, _, rec := storeRecordFixture(t)
	ctx := t.Context()
	rec.Meta.Set("status", jsonx.Int(200))
	for _, id := range []string{"legacy", "ordinary", "retained"} {
		rec.Meta.Set("id", id)
		if id != "legacy" {
			rec.Meta.Set("clientDisconnected", id == "retained")
		}
		must(t, s.Put(ctx, "k", rec))
	}
	for _, tc := range []struct {
		q        string
		failures bool
		count    int
	}{
		{"", false, 3}, {"", true, 1}, {"RETAIN", true, 1}, {"clientDisconnected", true, 0}, {"ordinary", true, 0},
	} {
		rows, err := s.List(ctx, "k", DumpListOptions{Limit: 100, Failures: tc.failures, Q: tc.q})
		must(t, err)
		if len(rows) != tc.count || len(rows) == 1 && rows[0].Field("clientDisconnected") != true {
			t.Fatalf("%+v: %v", tc, rows)
		}
	}
}
