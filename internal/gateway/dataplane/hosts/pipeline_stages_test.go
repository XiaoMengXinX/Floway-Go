package hosts

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestPipelineStagesLease(t *testing.T) {
	var a archive
	options := a.options()
	writer := httptest.NewRecorder()
	leased := false
	options.WithPipelineStages = func(_ context.Context, key string, b *gwruntime.Bindings, run func() error) error {
		if key != "openaiResponses" || b.Repo == nil {
			t.Fatal(key, b)
		}
		leased = true
		err := run()
		if writer.Flushed || writer.Body.Len() != 0 {
			t.Error("stream written inside lease")
		}
		leased = false
		return err
	}
	reply := pipeline.MustTerminal(pipeline.TerminalDef{Name: "reply", Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse,
		Execute: func(_ context.Context, _ pipeline.Record, s *pipeline.StageScope) (pipeline.Record, error) {
			if !leased {
				t.Error("execution outside lease")
			}
			stream, err := pipeline.NewStream(s, pipeline.StreamOptions{}, func(_ context.Context, _ *pipeline.StageScope, y pipeline.Yield[protocol.SSEFrame]) error {
				y.Ok(protocol.NewSSEFrame("ok"))
				return nil
			})
			if err != nil {
				return pipeline.Record{}, err
			}
			return pipeline.NewRecord(common.InboundHTTPResponseKey.Of(common.HTTPResponseValue{Head: core.ResponseHead{Status: 200, Headers: common.SSEResponseHeaders(core.ResponseHead{})}, Stream: &stream})), nil
		}})
	pass := pipeline.MustStep(pipeline.StepDef{Name: "parse", Execute: func(_ context.Context, r pipeline.Record, s *pipeline.StepScope) (pipeline.Record, error) {
		return s.Next(r).Wait()
	}})
	observe := pipeline.MustStep(pipeline.StepDef{Name: "observe", Response: pipeline.Edge{Needs: common.InboundHTTPResponse}, Execute: func(_ context.Context, r pipeline.Record, s *pipeline.StepScope) (pipeline.Record, error) {
		out, err := s.Next(r).Wait()
		if err == nil && common.InboundHTTPResponseKey.Get(out).Bytes == nil {
			t.Error("expected encoded bytes")
		}
		return out, err
	}})
	anchors := common.RoutePluginAnchors{AfterParse: []pipeline.Stage{observe}}
	graph := pipeline.MustCompose(pipeline.PipelineDef{Name: "sse", Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse, Spaces: []*pipeline.Space{common.GatewaySpace}, Stages: anchors.HTTP([]pipeline.Stage{pass, reply})})
	entry := compile(t, common.InboundHTTPRequest, common.InboundHTTPResponse, graph)
	err := ServePipelineRoute(writer, mockRequest(t.Context(), "POST"), "openaiResponses", func() (common.CompiledGatewayHTTPRoute, error) {
		if !leased {
			t.Error("route resolved before activation")
		}
		return common.CompiledGatewayHTTPRoute{Entry: entry}, nil
	}, options)
	a.work.Wait()
	if err != nil || leased || writer.Body.String() != "data: ok\n\n" {
		t.Fatalf("lease=%v body=%q err=%v", leased, writer.Body, err)
	}
}

type countingBody struct {
	io.Reader
	reads  int
	closed bool
}

func (b *countingBody) Read(dst []byte) (int, error) { b.reads++; return b.Reader.Read(dst) }
func (b *countingBody) Close() error                 { b.closed = true; return nil }

func TestPipelineStagesBodyLimit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		length  int64
		limit   jsonx.Number
		status  int
		read    bool
		replace bool
	}{
		{"declared", 4, jsonx.Int(3), 413, false, false},
		{"chunked", -1, jsonx.Int(3), 413, true, false},
		{"exact", 4, jsonx.Int(4), 200, true, false},
		{"fractional", 4, jsonx.Float(3.5), 500, false, false},
		{"replace and delete length", 200, jsonx.Int(4), 200, false, true},
		{"null with declared length", 200, jsonx.Int(3), 413, false, true},
		{"duplicate length", 200, jsonx.Int(3), 413, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var a archive
			o := a.options()
			o.Assertions = pipeline.AssertAlways
			r := mockRequest(t.Context(), "POST")
			body := &countingBody{Reader: strings.NewReader("true")}
			r.Body = body
			r.ContentLength = tc.length
			w := httptest.NewRecorder()
			before := pipeline.MustStep(pipeline.StepDef{Name: "limit", Request: pipeline.Edge{Needs: pipeline.Spec{common.InboundHTTPRaw.Required(), core.InboundHTTPHeaders.Required()}, Provides: pipeline.Spec{common.MaxBodyBytes.Required(), common.InboundHTTPRaw.Required(), core.InboundHTTPHeaders.Required()}}, Execute: func(_ context.Context, r pipeline.Record, s *pipeline.StepScope) (pipeline.Record, error) {
				if tc.replace {
					if err := s.Discard(common.InboundHTTPRaw.Get(r)); err != nil {
						return pipeline.Record{}, err
					}
					if tc.name == "duplicate length" {
						r = r.With(core.InboundHTTPHeaders.Of(pipeline.Headers{pipeline.Plain("Content-Length", "200"), pipeline.Plain("content-length", "1")}))
					}
					var raw *pipeline.Stream[[]byte]
					if tc.status == 200 {
						replacement, err := pipeline.NewStream(s, pipeline.StreamOptions{}, func(_ context.Context, _ *pipeline.StepScope, y pipeline.Yield[[]byte]) error {
							y.Ok([]byte("true"))
							return nil
						})
						if err != nil {
							return pipeline.Record{}, err
						}
						raw = &replacement
						r = r.With(core.InboundHTTPHeaders.Of(core.InboundHTTPHeaders.Get(r).Without("Content-Length")))
					}
					r = r.With(common.InboundHTTPRaw.Of(raw))
				}
				return s.Next(r.With(common.MaxBodyBytes.Of(tc.limit))).Wait()
			}})
			tail := pipeline.PipelineDef{Name: "parsed", Spaces: []*pipeline.Space{common.GatewaySpace}, Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse, Stages: []pipeline.Stage{pipeline.MustTerminal(pipeline.TerminalDef{Name: "reply", Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse, Execute: func(_ context.Context, r pipeline.Record, _ *pipeline.StageScope) (pipeline.Record, error) {
				if common.InboundHTTPBody.Get(r).Value != true {
					t.Error("missing body")
				}
				return common.JSONErrorHTTPResponse(200, "ok", nil), nil
			}})}}
			anchors := common.RoutePluginAnchors{ReadBody: true, BeforeReadBody: []pipeline.Stage{before}}
			entry, err := pipeline.Compile(anchors.ComposeHTTP(tail))
			if err != nil {
				t.Fatal(err)
			}
			err = ServePipelineHTTP(w, r, common.CompiledGatewayHTTPRoute{Entry: entry, RawBody: true, RenderHostError: common.RenderOpenAIHostError}, o)
			a.work.Wait()
			if err != nil || w.Code != tc.status || !body.closed || (body.reads > 0) != tc.read {
				t.Fatalf("reads=%d closed=%t status=%d err=%v body=%s", body.reads, body.closed, w.Code, err, w.Body.String())
			}
			if tc.status == 413 && !strings.Contains(w.Body.String(), "Request body exceeds the maximum allowed size of 3 bytes.") {
				t.Fatal(w.Body.String())
			}
			if tc.status == 413 {
				failure, ok := a.writes[0].Meta.Object("error")
				if !ok || failure.Field("kind") != "gateway" {
					t.Fatal(a.writes[0].Meta)
				}
			}
		})
	}
}

func TestInboundStreamFailure(t *testing.T) {
	for _, thrown := range []bool{true, false} {
		host := pipeline.NewHost(t.Context(), pipeline.HostOptions{})
		cause := errors.New("decode failed")
		stream, err := pipeline.NewStream(&host.Scope, pipeline.StreamOptions{}, func(_ context.Context, _ *pipeline.Scope, y pipeline.Yield[[]byte]) error {
			y.Ok([]byte("true"))
			if thrown {
				return cause
			}
			y.Err(cause)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		reader, err := stream.Open(&host.Scope)
		if err != nil {
			t.Fatal(err)
		}
		var o inboundOffload
		r := mockRequest(t.Context(), "POST")
		r.Body = &inboundReader{reader: reader, stop: o.stopUpload}
		body, err := o.readRequestBody(r, nil)
		if thrown && err != cause || !thrown && (err != nil || body.Kind != common.BodyNone) {
			t.Fatalf("thrown=%t body=%v err=%v", thrown, body, err)
		}
		host.Close()
		host.DrainBackground()
	}
}

func TestUploadStopsBeforeDelayedChunk(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		host := pipeline.NewHost(t.Context(), pipeline.HostOptions{})
		var o inboundOffload
		r := mockRequest(t.Context(), "POST")
		delayed, writer := io.Pipe()
		defer delayed.Close()
		defer writer.Close()
		// The transport retains the reader for its own drain after the response.
		r.Body = io.NopCloser(io.MultiReader(strings.NewReader(strings.Repeat("x", 65)), delayed))
		raw, err := o.rawBody(host, r)
		if err != nil {
			t.Fatal(err)
		}
		reader, err := raw.Open(&host.Scope)
		if err != nil {
			t.Fatal(err)
		}
		r.Body = &inboundReader{reader: reader, stop: o.stopUpload}
		limit := int64(64)
		if _, err = o.readLimitedBody(r, nil, &limit); err != errBodyLimit {
			t.Fatal(err)
		}
		host.Close()
		host.DrainBackground()
		go writer.Write([]byte("x"))
		if _, err := io.ReadFull(delayed, make([]byte, 1)); err != nil {
			t.Fatal(err)
		}
	})
}

func TestUploadCancellationDuringRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		host := pipeline.NewHost(t.Context(), pipeline.HostOptions{})
		var o inboundOffload
		r := mockRequest(t.Context(), "POST")
		delayed, writer := io.Pipe()
		defer delayed.Close()
		defer writer.Close()
		r.Body = io.NopCloser(delayed)
		raw, err := o.rawBody(host, r)
		if err != nil {
			t.Fatal(err)
		}
		reader, err := raw.Open(&host.Scope)
		if err != nil {
			t.Fatal(err)
		}
		pending := reader.Start()
		synctest.Wait()
		o.stopUpload()
		if _, err := writer.Write([]byte("late")); err != nil {
			t.Fatal(err)
		}
		if item, ok, err := pending.Wait(); ok || err != nil {
			t.Fatalf("item=%v ok=%v err=%v", item, ok, err)
		}
		host.Close()
		host.DrainBackground()
	})
}
