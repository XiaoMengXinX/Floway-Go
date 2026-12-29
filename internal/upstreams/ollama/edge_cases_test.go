package ollama

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestRemoteConnectionRejectsWrongKind(t *testing.T) {
	_, err := sameRemoteConnection(&s.UpstreamRecord{Kind: "azure"}, &s.UpstreamRecord{})
	if err == nil || err.Error() != "Expected ollama upstream record, got azure" {
		t.Fatal(err)
	}
}

func TestUndefinedOutputCap(t *testing.T) {
	body := j.NewObject(j.M("max_completion_tokens", j.Int(128)))
	body.Define("max_tokens", j.Undefined)
	renameOutputCap(body)
	if body.Has("max_completion_tokens") || body.Field("max_tokens") != j.Int(128) {
		t.Fatal(body)
	}
}
