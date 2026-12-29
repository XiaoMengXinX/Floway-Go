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
