package hosts

import (
	"context"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type interruptedSSEWriter struct {
	*httptest.ResponseRecorder
	err error
}

func (w interruptedSSEWriter) Write(p []byte) (int, error) {
	if w.Body.Len() == 0 {
		return w.ResponseRecorder.Write(p)
	}
	return 0, w.err
}

func TestSSEWriteBeforeDisconnectSignal(t *testing.T) {
	const first = "ping\n\n"
	second := strings.Repeat("x", 1<<20)
	stage := pipeline.MustTerminal(pipeline.TerminalDef{
		Name: "reply", Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse,
		Execute: func(_ context.Context, _ pipeline.Record, s *pipeline.StageScope) (pipeline.Record, error) {
			rec := core.ServicesOf(s).Capture(core.CaptureRequest{})
			head := core.ResponseHead{Status: 200}
			rec.RecordResponse(head)
			stream, err := pipeline.NewStream(s, pipeline.StreamOptions{}, func(ctx context.Context, _ *pipeline.StageScope, y pipeline.Yield[protocol.SSEFrame]) error {
				y.Ok(protocol.NewSSERawFrame(first))
				y.Ok(protocol.NewSSERawFrame(second))
				rec.Cancel(context.Cause(ctx))
				return nil
			})
			v := common.HTTPResponseValue{Head: head, Stream: &stream}
			return pipeline.NewRecord(common.InboundHTTPResponseKey.Of(v)), err
		},
	})
	entry := compile(t, common.InboundHTTPRequest, common.InboundHTTPResponse, stage)
	for _, tc := range []struct {
		method string
		err    error
		reason string
	}{
		{"POST", io.ErrClosedPipe, "Client connection prematurely closed."},
		{"GET", net.ErrClosed, "Error: aborted"},
		{"GET", &net.OpError{Op: "write", Net: "tcp", Err: syscall.ECONNRESET}, "Error: aborted"},
		{"POST", syscall.EPIPE, "Client connection prematurely closed."},
		{"POST", io.ErrShortWrite, ""},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			var a archive
			w := interruptedSSEWriter{httptest.NewRecorder(), tc.err}
			err := ServePipelineHTTP(w, mockRequest(t.Context(), tc.method), common.CompiledGatewayHTTPRoute{Entry: entry}, a.options())
			a.work.Wait()
			if err != tc.err || w.Body.String() != first || len(a.writes) != 1 {
				t.Fatal(err, w.Body.Len(), len(a.writes))
			}
			record := a.writes[0]
			res := record.Capture.Response
			if record.Meta.Field("responseBytes") != jsonx.Int(1048582) || string(res.Body.Bytes) != first+second {
				t.Errorf("responseBytes = %v, captured %d bytes", record.Meta.Field("responseBytes"), len(res.Body.Bytes))
			}
			want := "Stream aborted"
			if tc.reason == "" {
				want = tc.err.Error()
			}
			failure, _ := record.Meta.Object("error")
			if res.Complete || res.Error == nil || *res.Error != want || failure == nil || failure.Field("reason") != want {
				t.Errorf("stream failure = %v, want %q", failure, want)
			}
			got := record.Capture.Exchanges[0].Response.Error
			if got == nil {
				t.Fatal("missing exchange error")
			}
			if tc.reason == "" {
				if !strings.HasPrefix(*got, "Error: "+tc.err.Error()+"\n") {
					t.Errorf("exchange error = %q", *got)
				}
			} else if *got != tc.reason {
				t.Errorf("exchange error = %.80q, want %q", *got, tc.reason)
			}
		})
	}
}
