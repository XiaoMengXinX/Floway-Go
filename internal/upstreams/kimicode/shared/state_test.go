package shared

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestReadUpstreamStateRawRoot(t *testing.T) {
	raw, err := j.RawNumber("1.0")
	if err != nil {
		t.Fatal(err)
	}
	want := "Kimi Code state has unexpected key rawJSON"
	if _, err := ReadUpstreamState(raw); err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}
