package hosts

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestServeRawAudio(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fault error
	}{
		{"complete", nil},
		{"truncated", io.ErrUnexpectedEOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chunk := []byte{0xac, 0x00, 0x39, 0xfe}
			var a archive
			stage := pipeline.MustTerminal(pipeline.TerminalDef{
				Name: "audio reply", Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse,
				Execute: func(_ context.Context, _ pipeline.Record, s *pipeline.StageScope) (pipeline.Record, error) {
					stream, err := pipeline.NewStream(s, pipeline.StreamOptions{}, func(_ context.Context, _ *pipeline.StageScope, y pipeline.Yield[[]byte]) error {
						y.Ok(chunk)
						return tc.fault
					})
					if err != nil {
						return pipeline.Record{}, err
					}
					v := common.HTTPResponseValue{
						Head:  core.ResponseHead{Status: http.StatusAccepted, Headers: pipeline.Headers{pipeline.Plain("Content-Type", "audio/mpeg")}},
						Bytes: &stream,
					}
					return pipeline.NewRecord(common.InboundHTTPResponseKey.Of(v)), nil
				},
			})
			entry := compile(t, common.InboundHTTPRequest, common.InboundHTTPResponse, stage)
			mux := routing.New(routing.Options{Output: func(string) {}})
			mux.Public("POST", "/v1/audio/speech", func(w http.ResponseWriter, r *http.Request) error {
				auth := mockRequest(r.Context(), http.MethodPost).Context()
				return ServePipelineHTTP(w, r.WithContext(auth), common.CompiledGatewayHTTPRoute{Entry: entry}, a.options())
			})
			server := httptest.NewServer(mux)
			defer server.Close()
			req, err := http.NewRequestWithContext(t.Context(), "POST", server.URL+"/v1/audio/speech", strings.NewReader("true"))
			if err != nil {
				t.Fatal(err)
			}
			res, err := server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			audio, readErr := io.ReadAll(res.Body)
			res.Body.Close()
			a.work.Wait()
			if !errors.Is(readErr, tc.fault) {
				t.Fatalf("actual HTTP body read error = %v, want %v", readErr, tc.fault)
			}
			if res.StatusCode != http.StatusAccepted || res.Header.Get("Content-Type") != "audio/mpeg" || !bytes.Equal(audio, chunk) {
				t.Fatalf("unexpected response: status=%d header=%v bytes=%x", res.StatusCode, res.Header, audio)
			}
		})
	}
}
