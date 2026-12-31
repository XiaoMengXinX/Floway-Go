package contracts

import (
	"strings"
	"testing"
)

func TestParseReturnTo(t *testing.T) {
	for _, c := range []struct{ raw, want string }{
		{"/dashboard", "/dashboard"},
		{"/dashboard/a/../search?q=a#item", "/dashboard/search?q=a#item"},
		{"/dashboard/search?q=a b#片", "/dashboard/search?q=a%20b#%E7%89%87"},
		{"/else/../dashboard/search", "/dashboard/search"},
		{"/dashboard/" + strings.Repeat("x", MaxReturnToBytes-len("/dashboard/")), "/dashboard/" + strings.Repeat("x", MaxReturnToBytes-len("/dashboard/"))},
		{"/dashboard/" + strings.Repeat("x", MaxReturnToBytes), ""},
		{"https://floway.invalid/dashboard/search", ""},
		{"//floway.invalid/dashboard", ""},
		{"/\\other.test/dashboard", ""},
		{"/dashboard/%2e%2e/api", ""},
		{"/dashboardx", ""},
		{"/dashboard\n/path", ""},
		{" /dashboard", ""},
		{"/dashboard?q=a\x7f", ""},
	} {
		if got := ParseReturnTo(c.raw); got != c.want {
			t.Errorf("%q: got %q; want %q", c.raw, got, c.want)
		}
	}
	if got := SignInPath("/dashboard/x?q=~#frag", "cancelled"); got != "/?sso_error=cancelled&return_to=%2Fdashboard%2Fx%3Fq%3D%7E%23frag" {
		t.Fatal(got)
	}
	if got := SignInPath("//elsewhere", ""); got != "/" {
		t.Fatal(got)
	}
}
