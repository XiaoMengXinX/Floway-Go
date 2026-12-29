package custom

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestRemoteConnectionRejectsWrongKind(t *testing.T) {
	_, err := sameRemoteConnection(&s.UpstreamRecord{Kind: "azure"}, &s.UpstreamRecord{})
	if err == nil || err.Error() != "Expected custom upstream record, got azure" {
		t.Fatal(err)
	}
}

func TestRawRetention(t *testing.T) {
	n, _ := j.RawNumber("60")
	if _, err := retentionSecondsField(n); err == nil {
		t.Fatal("accepted raw retention")
	}
}

func TestClaudeCodeSecretHeader(t *testing.T) {
	rules := j.NewArray()
	c := j.NewObject(j.M("clientProfile", "claude-code"), j.M("ingressHeadersRules", rules))
	headers := pipeline.Headers{pipeline.Hidden("accept-language", pipeline.NewSecret("en"))}
	got, err := filterInboundHeaders(c, headers, true)
	if err != nil || len(got) != 1 || !got[0].IsSecret() || got[0].Reveal() != "en" {
		t.Fatal(got, err)
	}
	rules.Append(j.NewObject(j.M("key", "accept-language"), j.M("value", nil)))
	if _, err := filterInboundHeaders(c, headers, true); err == nil {
		t.Fatal("explicit passthrough accepted a Secret")
	}
}
