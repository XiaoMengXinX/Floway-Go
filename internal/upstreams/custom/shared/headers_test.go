package shared

import "testing"

func TestIngressHeaderNameIssueCleanHeader(t *testing.T) {
	if got := IngressHeaderNameIssue("anthropic-version"); got != nil {
		t.Fatalf("clean header issue = %#v, want nil", got)
	}
	if got := IngressHeaderNameIssue("host"); got != "transport-owned" {
		t.Fatalf("host issue = %#v, want transport-owned", got)
	}
}
