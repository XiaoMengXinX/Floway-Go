package gwruntime

import (
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestBackgroundErrorText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err  error
		want string
	}{
		{errors.New("failed"), "Error: failed"},
		{jsonx.TypeErrorf("bad"), "TypeError: bad"},
		{errors.New(""), "Error"},
	} {
		if got := errorText(tc.err); got != tc.want {
			t.Errorf("errorText(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}
