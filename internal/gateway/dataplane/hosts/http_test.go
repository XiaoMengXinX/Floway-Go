package hosts

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestRequestBytes(t *testing.T) {
	t.Parallel()
	data := []byte("--b\nContent-Disposition: form-data; name=f\nContent-Type: image/gif\n\na\n--bX\n--b--")
	body := ParseHTTPRequestBody(data, "MuLtIpArT/FoRm-Data; boundary=b")
	data[bytes.Index(data, []byte("a\n--bX"))] = 'z'
	if body.Kind != common.BodyMultipart || len(body.Parts) != 1 || string(body.Parts[0].File.Bytes) != "z\n--bX" {
		t.Fatal(body)
	}
	if b := ParseHTTPRequestBody([]byte("\ufeff\u00a0null\ufeff"), ""); b.Kind != common.BodyJSON || b.Value != nil {
		t.Fatal(b)
	}
	if b := ParseHTTPRequestBody([]byte("\ufeff\xe2\x82x"), ""); b.Kind != common.BodyInvalidJSON {
		t.Fatal(b)
	}
}

type archive struct {
	dump.DumpStore
	dump.DumpBroker
	mu       sync.Mutex
	discards int
	chunks   []int
	writes   []contracts.DumpWriteRecord
	work     sync.WaitGroup
}

type archiveSession struct {
	dump.SpillSession
	owner *archive
}

func (a *archive) CreateSession(string, string, int64) dump.SpillSession {
	return archiveSession{dump.NewMemorySpillSession(), a}
}
func (s archiveSession) Discard(context.Context) error {
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	s.owner.discards++
	return nil
}

func (a *archive) Put(_ context.Context, _ string, r contracts.DumpWriteRecord) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.writes = append(a.writes, r)
	return nil
}
func (*archive) Publish(context.Context, string, contracts.DumpMetadata) error { return nil }

func (a *archive) options() Options {
	b := &gwruntime.Bindings{Repo: &repo.Repo{}, DumpStore: a, DumpBroker: a}
	return Options{Resolvers: gwruntime.Resolvers{
		Bindings:   func(*http.Request) *gwruntime.Bindings { return b },
		Background: func(*http.Request) platform.BackgroundScheduler { return a.work.Go },
	}}
}

func mockRequest(ctx context.Context, method string) *http.Request {
	ctx = gwruntime.WithAuth(ctx, gwruntime.AuthVars{APIKey: &repo.APIKey{ID: "mock", DumpRetentionSeconds: new(int64)}, User: &repo.User{}, ClientSettings: &contracts.ClientSettings{}})
	r := httptest.NewRequestWithContext(ctx, method, "/v1/example?query=1", strings.NewReader("true"))
	r.Header.Set("Authorization", "synthetic")
	r.Header.Set("X-Test", "test")
	return r
}

func compile(t *testing.T, req, res pipeline.Spec, stage pipeline.Stage) *pipeline.Compiled {
	t.Helper()
	p, err := pipeline.Compile(pipeline.MustCompose(pipeline.PipelineDef{
		Name: "host-test", Spaces: []*pipeline.Space{common.GatewaySpace}, Request: req, Response: res, Stages: []pipeline.Stage{stage},
	}))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAuthMiddleware(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"denied", "resolver error", "panic"} {
		var a archive
		rs := a.options().Resolvers
		if mode == "resolver error" {
			rs.Bindings = nil
		} else if mode == "panic" {
			rs.Bindings = func(*http.Request) *gwruntime.Bindings { panic("broken") }
		}
		next := func(http.ResponseWriter, *http.Request) error { return errors.New("unexpected continuation") }
		resolve := func(*http.Request) common.HostErrorRenderer {
			return func(e common.HostError) pipeline.Record {
				if mode == "denied" && (e.Failure == nil || e.Failure.Reason != "session_not_allowed") || mode == "resolver error" && e.Error == nil || mode == "panic" && e.Error != "broken" {
					t.Fatal(e)
				}
				return common.JSONErrorHTTPResponse(401, "failure", nil)
			}
		}
		r := httptest.NewRequest("GET", "/", nil)
		if mode == "denied" {
			r.Header.Set("X-Floway-Session", "synthetic")
		} else {
			r.Header.Set("X-Api-Key", "synthetic")
		}
		w := httptest.NewRecorder()
		err := CreateDataPlaneAuthMiddleware(rs, resolve, next)(w, r)
		if err != nil || w.Code != 401 || w.Body.String() != `"failure"` {
			t.Fatal(err, w.Code, w.Body)
		}
	}
}

func TestAuthMiddlewareMissingCredentialsBeforeBindings(t *testing.T) {
	t.Parallel()
	next := func(http.ResponseWriter, *http.Request) error { return errors.New("unexpected continuation") }
	resolve := func(*http.Request) common.HostErrorRenderer { return common.RenderOpenAIHostError }
	r := httptest.NewRequest("POST", "/v1/responses", nil)
	w := httptest.NewRecorder()
	err := CreateDataPlaneAuthMiddleware(gwruntime.Resolvers{}, resolve, next)(w, r)
	if err != nil || w.Code != 401 {
		t.Fatal(err, w.Code, w.Body)
	}
	value, err := jsonx.Parse(w.Body.String())
	if err != nil {
		t.Fatal(err)
	}
	detail, _ := value.(*jsonx.Object).Object("error")
	if detail == nil || detail.Field("code") != "missing_credentials" || detail.Field("message") != "Missing API key." {
		t.Fatalf("body %s", w.Body.String())
	}
}

type failedSSEWriter struct {
	*httptest.ResponseRecorder
	accepted   int
	disconnect context.CancelCauseFunc
}

func (w failedSSEWriter) Write(p []byte) (int, error) {
	n, _ := w.ResponseRecorder.Write(p[:w.accepted])
	if w.disconnect != nil {
		w.disconnect(errors.New("custom"))
	}
	return n, errors.New("write failed")
}

func TestServePipelineHTTP(t *testing.T) {
	for _, tc := range []struct {
		mode              string
		status            int
		body, streamError string
	}{
		{"buffered", 200, "answer", ""},
		{"invalid status", 101, "", ""},
		{"panic", 502, `"problem"`, ""},
		{"cancelled", 499, "", ""},
		{"cancelled panic", 499, "", ""},
		{"no body", 205, "", ""},
		{"sse", 200, "data: a\n\nb", ""},
		{"stream error", 200, "data: a\n\nb", "Stream aborted"},
		{"producer failure", 200, "data: a\n\nb", "broken"},
		{"cancel stream", 200, "data: a\n\nb", "Stream aborted"},
		{"write failed", 200, "", "write failed"},
		{"partial write", 200, "data", "write failed"},
		{"disconnect during write", 200, "", "Stream aborted"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			r := mockRequest(ctx, "POST")
			var a archive
			options := a.options()
			w := httptest.NewRecorder()
			contract := &core.ContractError{Message: "bad upstream", Headers: pipeline.Headers{pipeline.Plain("X-Test", "two"), pipeline.Plain("Content-Type", "invalid"), pipeline.Plain("Set-Cookie", "drop")}}
			render := func(e common.HostError) pipeline.Record {
				if tc.mode != "panic" || e.Error != contract {
					t.Error("unexpected renderer", e)
				}
				return common.JSONErrorHTTPResponse(502, "problem", pipeline.Headers{pipeline.Plain("X-Test", "one")})
			}
			release := make(chan struct{})
			stage := pipeline.MustTerminal(pipeline.TerminalDef{
				Name: "reply", Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse,
				Execute: func(_ context.Context, req pipeline.Record, s *pipeline.StageScope) (pipeline.Record, error) {
					headers := core.InboundHTTPHeaders.Get(req)
					if common.InboundHTTPURL.Get(req) != "http://example.com/v1/example?query=1" || common.InboundHTTPMethod.Get(req) != "POST" || headers.Has("Authorization") || !headers.Has("x-test") || common.InboundHTTPBody.Get(req).Value != true {
						t.Error("request", req)
					}
					d := pipeline.ServicesOf[*common.GatewayServices](s).Dump
					if err := s.Detach(func(context.Context, any, *pipeline.Logger) error {
						<-release
						d.RequestedModel("after response")
						return nil
					}); err != nil {
						return pipeline.Record{}, err
					}
					if strings.HasPrefix(tc.mode, "cancelled") {
						cancel(errors.New("gone"))
					}
					if strings.Contains(tc.mode, "panic") {
						return pipeline.Record{}, contract
					}
					v := common.HTTPResponseValue{Head: core.ResponseHead{Status: tc.status}, Body: protocol.BufferedHTTPBody{Kind: protocol.BodyText, Text: "answer"}}
					if tc.mode != "buffered" && tc.mode != "cancelled" && tc.mode != "invalid status" {
						stream, err := pipeline.NewStream(s, pipeline.StreamOptions{}, func(ctx context.Context, _ *pipeline.StageScope, y pipeline.Yield[protocol.SSEFrame]) error {
							if tc.mode == "no body" {
								t.Error("read forbidden stream")
							}
							y.Ok(protocol.NewSSERawFrame(""))
							y.Ok(protocol.NewSSEFrame("a"))
							y.Ok(protocol.NewSSERawFrame("b"))
							switch tc.mode {
							case "stream error":
								y.Err(errors.New("stop"))
								<-ctx.Done()
							case "producer failure":
								return errors.New("broken")
							case "cancel stream":
								cancel(errors.New("disconnected"))
								<-ctx.Done()
							}
							return nil
						})
						if err != nil {
							return pipeline.Record{}, err
						}
						v.Stream = &stream
					}
					return pipeline.NewRecord(common.InboundHTTPResponseKey.Of(v)), nil
				},
			})
			entry := compile(t, common.InboundHTTPRequest, common.InboundHTTPResponse, stage)
			var writer http.ResponseWriter = w
			failedWrite := tc.mode == "write failed" || tc.mode == "partial write" || tc.mode == "disconnect during write"
			if failedWrite {
				fw := failedSSEWriter{ResponseRecorder: w, accepted: len(tc.body)}
				if tc.mode == "disconnect during write" {
					fw.disconnect = cancel
				}
				writer = fw
			}
			err := ServePipelineHTTP(writer, r, common.CompiledGatewayHTTPRoute{Entry: entry, RenderHostError: render}, options)
			close(release)
			a.work.Wait()
			if tc.mode == "invalid status" {
				var statusErr *jsonx.RangeError
				if !errors.As(err, &statusErr) || len(a.writes) != 1 || *a.writes[0].Response.Status != 101 {
					t.Fatal(err, a.writes)
				}
				return
			}
			if failedWrite {
				if err == nil || err.Error() != "write failed" {
					t.Fatal(err)
				}
			} else if tc.mode == "producer failure" {
				if err == nil || err.Error() != tc.streamError {
					t.Fatal(err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if w.Code != tc.status || w.Body.String() != tc.body {
				t.Fatal(w.Code, w.Body.String())
			}
			if a.discards != 1 {
				t.Fatal("discard count", a.discards)
			}
			if tc.status == 499 {
				if len(a.writes) != 0 {
					t.Fatal("unexpected dump")
				}
				return
			}
			if len(a.writes) != 1 {
				t.Fatal("dump count", len(a.writes))
			}
			record := a.writes[0]
			capture := record.Capture.Response
			captured := tc.body
			if failedWrite {
				captured = "data: a\n\n"
			}
			if record.Meta.Field("model") != "after response" || record.Request.Path != "/v1/example" || string(record.Request.Body.Bytes) != "true" || string(capture.Body.Bytes) != captured || record.Meta.Field("responseBytes") != jsonx.Int(int64(len(captured))) {
				t.Fatal(record)
			}
			if tc.streamError == "" && !capture.Complete || tc.streamError != "" && (capture.Complete || capture.Error == nil || *capture.Error != tc.streamError) {
				t.Fatal(capture)
			}
			if tc.mode == "panic" && (w.Header().Get("X-Test") != "one, two" || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Set-Cookie") != "" || len(record.Response.Headers) != 3) {
				t.Fatal(w.Header(), record.Response.Headers)
			}
		})
	}
}

func TestMain(m *testing.M) {
	platform.InitEnv(func(string) (string, bool) { return "", false })
	m.Run()
}

func TestWebHeaderConstruction(t *testing.T) {
	pairs := WebHeaderPairs(http.Header{"Z": {"1"}, "Set-Cookie": {"a", "b"}, "A": {"2"}})
	if len(pairs) != 4 || pairs[0].Name != "a" || pairs[1].Name != "set-cookie" || pairs[1].Value != "a" || pairs[2].Value != "b" || pairs[3].Name != "z" {
		t.Fatal(pairs)
	}
	_, err := responseInit(200, [][2]string{{"bad name", "1"}})
	if err == nil || err.Error() != "Headers.append: \"bad name\" is an invalid header name." {
		t.Fatal(err)
	}
}

func TestMultipartExtendedFilename(t *testing.T) {
	raw := "--x\r\nContent-Disposition: form-data; name=\"a\"; filename*=UTF-8''hello.txt\r\n\r\nx\r\n--x--\r\n"
	body := ParseHTTPRequestBody([]byte(raw), "multipart/form-data; boundary=x")
	if body.Kind != common.BodyMultipart || len(body.Parts) != 1 || body.Parts[0].File == nil || body.Parts[0].File.Name != "hello.txt" || string(body.Parts[0].File.Bytes) != "x" {
		t.Fatalf("%+v", body)
	}
}

func TestExtendedFileEncoding(t *testing.T) {
	raw := "--x\r\nContent-Disposition: form-data; name=\"a\"; filename*=ISO-8859-1''caf%E9.txt\r\n\r\ny\r\n--x--\r\n"
	if b := ParseHTTPRequestBody([]byte(raw), "multipart/form-data; boundary=x"); b.Kind != common.BodyInvalidMultipart {
		t.Fatal(b)
	}
	raw = "--BOUND\r\nContent-Disposition: form-data; name=\"file\"; filename*=UTF-8''a.txt\r\nContent-Transfer-Encoding: base64\r\n\r\nYQ==\r\n--BOUND--\r\n"
	b := ParseHTTPRequestBody([]byte(raw), "multipart/form-data; boundary=BOUND")
	if len(b.Parts) != 1 || b.Parts[0].File == nil || b.Parts[0].File.Name != "a.txt" || string(b.Parts[0].File.Bytes) != "YQ==" {
		t.Fatal(b)
	}
}
func TestResponseHeaderNewline(t *testing.T) {
	_, err := responseInit(200, [][2]string{{"X-Test", "a\nb"}})
	if err == nil || err.Error() != "Headers.append: \"a\nb\" is an invalid header value." {
		t.Fatal(err)
	}
}

type inboundTrace struct {
	dump.SpillWriter
	owner *archive
}

func (s archiveSession) NewRequestWriter(ct string) dump.SpillWriter {
	return inboundTrace{s.SpillSession.NewRequestWriter(ct), s.owner}
}
func (w inboundTrace) Write(ctx context.Context, p []byte) error {
	w.owner.chunks = append(w.owner.chunks, len(p))
	return w.SpillWriter.Write(ctx, p)
}
func TestInboundDump(t *testing.T) {
	for _, fail := range []bool{false, true} {
		var store archive
		ctx := t.Context()
		d, err := dump.NewDumpAccumulator(ctx, "key", dump.RequestSnapshot{}, nil, 10, dump.AccumulatorOptions{Store: &store, Broker: &store})
		if err != nil {
			t.Fatal(err)
		}
		raw := []byte(`"😀"`)
		src := io.MultiReader(bytes.NewReader(raw[:2]), bytes.NewReader(raw[2:]))
		if fail {
			src = io.MultiReader(src, iotest.ErrReader(errors.New(" bad\n read ")))
		}
		r := httptest.NewRequestWithContext(ctx, "POST", "/", src)
		r.Header.Set("Content-Type", "application/json")
		parsed := readRequestBody(r, d)
		if err := d.WriteCaptured(ctx, dump.ResponseSnapshot{}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(store.chunks, []int{2, 4}) || len(store.writes) != 1 {
			t.Fatal(store.chunks, store.writes)
		}
		record := store.writes[0]
		if fail {
			if parsed.Kind != common.BodyNone || record.Request.Body.Length() != 0 || record.Meta.Field("requestBytes") != jsonx.Int(0) || record.Meta.Field("error").(*jsonx.Object).Field("reason") != "bad read" || store.discards != 2 {
				t.Fatal(record, store.discards)
			}
		} else if parsed.Value != "😀" || !bytes.Equal(record.Request.Body.Bytes, raw) || record.Request.Body.Encoding != "utf8" || store.discards != 1 {
			t.Fatal(parsed, record, store.discards)
		}
	}
}
