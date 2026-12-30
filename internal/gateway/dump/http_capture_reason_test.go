package dump

import (
	"errors"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestHTTPCaptureCancelReason(t *testing.T) {
	const message = "Error: aborted"
	s := CreateHTTPCapture()
	s.Capture(core.CaptureRequest{}).Cancel(httpx.StringReason(message))
	r := s.Capture(core.CaptureRequest{})
	r.RecordResponse(core.ResponseHead{Status: 200})
	r.Cancel(errors.New(message))
	must(t, s.Finalize(t.Context()))
	x := s.Exchanges()
	if got := x[0].Error; got == nil || *got != message {
		t.Error("string reason was not preserved verbatim")
	}
	if got := x[1].Response.Error; got == nil || !strings.HasPrefix(*got, "Error: "+message+"\n") {
		t.Error("ordinary error lost its name or stack")
	}
}
