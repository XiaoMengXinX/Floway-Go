package hosts

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type inboundPackFiles struct {
	platform.FileStore
	mu               sync.Mutex
	uploads, deleted []string
	failed           bool
	data             map[string][]byte
}

func (f *inboundPackFiles) PutStream(_ context.Context, key string, r io.Reader) error {
	data, err := io.ReadAll(r)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploads = append(f.uploads, key)
	if err != nil {
		f.failed = true
		return err
	}
	f.data[key] = data
	return nil
}

func (f *inboundPackFiles) Get(_ context.Context, key string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.data[key], nil
}

func (f *inboundPackFiles) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	data, err := f.Get(ctx, key)
	if data == nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (f *inboundPackFiles) DeleteKeys(_ context.Context, keys []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, keys...)
	for _, key := range keys {
		delete(f.data, key)
	}
	return nil
}

type offloadRecorder struct {
	*httptest.ResponseRecorder
	afterFirst func()
}

func (w *offloadRecorder) Write(p []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(p)
	if w.afterFirst != nil {
		w.afterFirst()
		w.afterFirst = nil
	}
	return n, err
}

func checkInboundText(t *testing.T, ctx context.Context, store platform.FileStore, field string, value jsonx.Value, want string, lazy bool) {
	t.Helper()
	if !jsonx.IsText(value) || jsonx.IsLazyText(value) != lazy {
		t.Errorf("%s type = %T, want lazy=%t", field, value, lazy)
		return
	}
	if got, err := jsonx.UnspillText(ctx, value, store, nil); err != nil || got != want {
		t.Errorf("%s restored length = %d, error = %v", field, len(got), err)
	}
}

func TestServePipelineHTTPOffload(t *testing.T) {
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(t.Context(), db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`CREATE TEMP TABLE staged(key TEXT);
 CREATE TEMP TRIGGER track_stage AFTER INSERT ON spilled_files
 BEGIN INSERT INTO staged VALUES(NEW.file_key); END`); err != nil {
		t.Fatal(err)
	}
	defer platform.InitRuntimeKind(platform.RuntimeNode)
	const cloud platform.RuntimeKind = "cloudflare"
	png := bytes.Repeat([]byte{1, 2, 3, 4}, 800000)
	copy(png, "\x89PNG\r\n\x1a\n")
	image := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	text := strings.Repeat("quoted \"\n中文😀", 12000)
	encrypted := strings.Repeat("x", 140000)
	boundary := strings.Repeat("界", (128<<10)/3) + "ab"
	quoted, err := json.Marshal(text)
	if err != nil {
		t.Fatal(err)
	}
	small := `{"instructions":` + string(quoted) + `}`
	large := `{"instructions":` + string(quoted) + `,"input":[{"content":[{"image_url":"` + image + `"},{"text":"` + boundary + `"},{"text":"` + boundary[:len(boundary)-1] + `"}],"encrypted_content":"` + encrypted + `"}]}`
	pad := func(size int) string { return small + strings.Repeat(" ", size-len(small)) }
	for _, tc := range []struct {
		name                            string
		runtime                         platform.RuntimeKind
		enabled                         *bool
		raw                             string
		skipSettings, noSchema, chunked bool
		spill, stream, invalid, dump    bool
	}{
		{name: "known length below threshold", runtime: cloud, raw: small, skipSettings: true},
		{name: "below threshold", runtime: cloud, raw: pad(4<<20 - 1), skipSettings: true, chunked: true},
		{name: "exact threshold", runtime: cloud, raw: pad(4 << 20), chunked: true, spill: true},
		{name: "node default", runtime: platform.RuntimeNode, raw: large},
		{name: "cloudflare default", runtime: cloud, raw: large, spill: true, dump: true},
		{name: "disabled", runtime: cloud, enabled: new(false), raw: large},
		{name: "enabled chunked SSE", runtime: platform.RuntimeNode, enabled: new(true), raw: large, chunked: true, spill: true, stream: true},
		{name: "no schema", runtime: cloud, raw: large, noSchema: true, skipSettings: true},
		{name: "malformed tail", runtime: cloud, raw: large[:len(large)-1] + "]", invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			platform.InitRuntimeKind(tc.runtime)
			ctx := t.Context()
			files := &inboundPackFiles{data: make(map[string][]byte)}
			storage := repo.New(db, repo.Options{FileStore: files})
			if _, err := db.Exec("DELETE FROM staged"); err != nil {
				t.Fatal(err)
			}
			if err := storage.SiteSettings.Save(ctx, repo.SiteSettings{OffloadLargeRequestFields: tc.enabled}); err != nil {
				t.Fatal(err)
			}
			if tc.skipSettings {
				// Shadow the singleton so an unexpected lookup fails.
				if _, err := db.Exec("CREATE TEMP VIEW site_settings AS SELECT * FROM main.site_settings WHERE 0"); err != nil {
					t.Fatal(err)
				}
				defer db.Exec("DROP VIEW temp.site_settings")
			}
			var a archive
			options := a.options()
			r := mockRequest(ctx, http.MethodPost)
			key, err := gwruntime.APIKeyFromContext(r.Context())
			if err != nil {
				t.Fatal(err)
			}
			key.ServerSecret = strings.Repeat("ab", 32)
			if !tc.dump {
				key.DumpRetentionSeconds = nil
			}
			b := options.Resolvers.Bindings(r)
			b.Repo, b.FileStore = storage, files
			r.Body = io.NopCloser(strings.NewReader(tc.raw))
			if tc.chunked {
				r.ContentLength = -1
				r.TransferEncoding = []string{"chunked"}
			} else {
				r.ContentLength = int64(len(tc.raw))
				r.Header.Set("Content-Length", strconv.Itoa(len(tc.raw)))
			}
			w := &offloadRecorder{ResponseRecorder: httptest.NewRecorder()}
			release := make(chan struct{})
			checked := make(chan struct{})
			stage := pipeline.MustTerminal(pipeline.TerminalDef{
				Name: "inspect", Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse,
				Execute: func(ctx context.Context, req pipeline.Record, s *pipeline.StageScope) (pipeline.Record, error) {
					body := common.InboundHTTPBody.Get(req)
					if body.Kind != common.BodyJSON {
						return pipeline.NewRecord(common.InboundHTTPResponseKey.Of(common.HTTPResponseValue{Head: core.ResponseHead{Status: 400}, Body: protocol.BufferedHTTPBody{Kind: protocol.BodyText, Text: string(body.Kind)}})), nil
					}
					store := pipeline.ServicesOf[*common.GatewayServices](s).FileStore
					if (store != files) != tc.spill || b.FileStore != files {
						t.Error("unexpected request or shared file store")
					}
					obj := body.Value.(*jsonx.Object)
					checkInboundText(t, ctx, store, "instructions", obj.Field("instructions"), text, tc.spill)
					var imageURL jsonx.Value
					if inputs, ok := obj.Array("input"); ok {
						item := inputs.At(0).(*jsonx.Object)
						if item.Field("encrypted_content") != encrypted {
							t.Error("encrypted_content changed")
						}
						parts := item.Field("content").(*jsonx.Array)
						imageURL = parts.At(0).(*jsonx.Object).Field("image_url")
						checkInboundText(t, ctx, store, "128 KiB", parts.At(1).(*jsonx.Object).Field("text"), boundary, tc.spill)
						checkInboundText(t, ctx, store, "below 128 KiB", parts.At(2).(*jsonx.Object).Field("text"), boundary[:len(boundary)-1], false)
						checkInboundText(t, ctx, store, "image_url", imageURL, image, tc.spill)
					} else if len(tc.raw) > 4<<20 {
						t.Error("missing input")
					}
					v := common.HTTPResponseValue{Head: core.ResponseHead{Status: 200}, Body: protocol.BufferedHTTPBody{Kind: protocol.BodyText, Text: "ok"}}
					if tc.stream {
						w.afterFirst = func() { checkInboundText(t, r.Context(), store, "first frame", imageURL, image, true) }
						if err := s.Detach(func(ctx context.Context, services any, _ *pipeline.Logger) error {
							<-release
							checkInboundText(t, ctx, services.(*common.GatewayServices).FileStore, "background", imageURL, image, true)
							close(checked)
							return nil
						}); err != nil {
							return pipeline.Record{}, err
						}
						stream, err := pipeline.NewStream(s, pipeline.StreamOptions{}, func(_ context.Context, _ *pipeline.StageScope, y pipeline.Yield[protocol.SSEFrame]) error {
							y.Ok(protocol.NewSSEFrame("first"))
							y.Ok(protocol.NewSSEFrame("second"))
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
			route := common.CompiledGatewayHTTPRoute{
				Entry: compile(t, common.InboundHTTPRequest, common.InboundHTTPResponse, stage),
				RenderHostError: func(e common.HostError) pipeline.Record {
					t.Errorf("unexpected host error: %v", e.Error)
					return common.JSONErrorHTTPResponse(500, "host error", nil)
				},
			}
			if !tc.noSchema {
				route.SpillSchema = openairesponses.PayloadSpillSchema
			}
			err = ServePipelineHTTP(w, r, route, options)
			close(release)
			a.work.Wait()
			if err != nil {
				t.Fatal(err)
			}
			status, answer := 200, "ok"
			if tc.invalid {
				status, answer = 400, "invalid-json"
			}
			if tc.stream {
				status, answer = 200, "data: first\n\ndata: second\n\n"
				select {
				case <-checked:
				default:
					t.Error("background read did not run")
				}
				if w.afterFirst != nil {
					t.Error("first frame not written")
				}
			}
			if w.Code != status || w.Body.String() != answer {
				t.Errorf("response = %d %q", w.Code, w.Body.String())
			}
			if tc.dump && (len(a.writes) != 1 || a.writes[0].Meta.Field("requestBytes") != jsonx.Int(int64(len(tc.raw)))) {
				t.Error("unexpected dump count or requestBytes")
			}
			var count int
			var staged string
			if err := db.QueryRow("SELECT count(*), coalesce(min(key),'') FROM staged").Scan(&count, &staged); err != nil {
				t.Fatal(err)
			}
			want := 0
			if tc.spill || tc.invalid {
				want = 1
			}
			if count != want || len(files.uploads) != want {
				t.Fatalf("staged=%d, uploads=%v, want %d", count, files.uploads, want)
			}
			if want == 1 && (files.uploads[0] != staged || !strings.HasSuffix(staged, ".pack")) {
				t.Errorf("staged %q but uploaded %q", staged, files.uploads[0])
			}
			if len(files.data) != 0 || !slices.Equal(files.uploads, files.deleted) || files.failed != tc.invalid {
				t.Errorf("staged=%d %q uploads=%v failed=%v deleted=%v remaining=%d", count, staged, files.uploads, files.failed, files.deleted, len(files.data))
			}
			now := time.Now().Add(time.Hour).UnixMilli()
			if keys, err := storage.SpilledFiles.ClaimCollectible(ctx, "probe", now, now, 10); err != nil || len(keys) != 0 {
				t.Errorf("remaining claims %v: %v", keys, err)
			}
		})
	}
}

func TestDeclaredContentLength(t *testing.T) {
	const maxSafe = 1<<53 - 1
	for _, tc := range []struct {
		header       string
		length, want int64
	}{
		{"", maxSafe, maxSafe}, {"", maxSafe + 1, -1},
		{" 004194304 ", -1, offloadBodyThreshold},
		{"9007199254740992", 16, -1}, {"4e6", 16, -1},
	} {
		r := httptest.NewRequest("POST", "/", nil)
		r.ContentLength = tc.length
		if tc.header != "" {
			r.Header.Set("Content-Length", tc.header)
		}
		if got := declaredContentLength(r); got != tc.want {
			t.Errorf("header %q, length %d: got %d, want %d", tc.header, tc.length, got, tc.want)
		}
	}
}
