package copilot

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestByPreferenceUsesDefaultCollation(t *testing.T) {
	t.Parallel()
	ascii := j.NewObject(j.M("id", "$"))
	replacement := j.NewObject(j.M("id", "\uFFFD"))
	if byPreference(ascii, replacement) >= 0 || byPreference(replacement, ascii) <= 0 {
		t.Fatalf("unexpected order between %q and %q", "$", "\uFFFD")
	}
}
