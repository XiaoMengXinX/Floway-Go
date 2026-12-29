package common_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func TestSubRequestClock(t *testing.T) {
	now := time.Unix(100, 0)
	parent := common.NewGatewayServices(common.GatewayServicesOptions{
		Auth:      &common.GatewayAuth{APIKey: &repo.APIKey{}},
		Bindings:  &gwruntime.Bindings{Repo: &repo.Repo{}},
		StartedAt: now,
		Now:       func() time.Time { return now },
	})
	now = now.Add(time.Second)
	child := parent.SubRequestServices()
	if !child.StartedAt.Equal(now) {
		t.Fatalf("child started at %v, want %v", child.StartedAt, now)
	}
	now = now.Add(time.Second)
	if got := common.RequestTime(child.Now); !got.Equal(now) {
		t.Fatalf("child clock returned %v, want %v", got, now)
	}
}

func TestSubRequestServices(t *testing.T) {
	t.Parallel()
	auth := &common.GatewayAuth{APIKey: &repo.APIKey{ID: "key", ServerSecret: strings.Repeat("af", 32)}}
	images := &struct{ platform.ImageProcessor }{}
	parent := common.NewGatewayServices(common.GatewayServicesOptions{
		Auth: auth, Bindings: &gwruntime.Bindings{Repo: &repo.Repo{}, ImageProcessor: images}, Dump: &dump.DumpAccumulator{},
		OutboundWebSocket: common.NewOutboundWebSocketSlot(nil, nil),
	})
	child := parent.SubRequestServices()
	if child.UpstreamServices.ImageProcessor != images || parent.UpstreamServices.ImageProcessor != images {
		t.Fatal("upstream lost image processor")
	}
	if child.Auth != auth || child.GatewayRepo != parent.GatewayRepo || child.LocalWebSearch != parent.LocalWebSearch || child.Capture == nil || child.StartedAt.IsZero() {
		t.Fatal("child lost shared services")
	}
	if child.Dump != nil || child.WebSocket != nil || child.EvictMismatchedOutboundWebSocket != nil || child.GracefulInterrupt != nil {
		t.Fatal("child inherited parent resources")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if parent.ResponsesSession.PrefixHasher() != child.ResponsesSession.PrefixHasher() {
				t.Error("different prefix hashers for the same auth")
			}
		})
	}
	wg.Wait()
	other, err := common.ResponsesContentHasherFor(&common.GatewayAuth{APIKey: auth.APIKey})
	if err != nil || other == child.ResponsesSession.PrefixHasher() {
		t.Fatal("different auth instances must have independent hashers", err)
	}
}

type testSocket struct {
	httpx.WebSocketConn
	done    chan struct{}
	reason  string
	aborted error
}

func (s *testSocket) IsOpen() bool {
	select {
	case <-s.done:
		return false
	default:
		return true
	}
}
func (s *testSocket) Closed() <-chan struct{} { return s.done }
func (s *testSocket) Close(code int, reason string) {
	s.reason = fmt.Sprintf("%d %s", code, reason)
	close(s.done)
}
func (s *testSocket) Abort(err error) { s.aborted = err; close(s.done) }

func TestSocketGeneration(t *testing.T) {
	t.Parallel()
	now := time.Unix(0, 0)
	slot := common.NewOutboundWebSocketSlot(func(*shared.UpstreamSnapshot) dial.WebSocketDialer {
		return func(_ context.Context, _ string, init dial.WebSocketInit) (httpx.WebSocketConn, error) {
			if init.Headers[0].Value != "token" {
				t.Fatal("incorrect wire header")
			}
			return &testSocket{done: make(chan struct{})}, nil
		}
	}, func() time.Time { return now })
	defer slot.CloseAll()
	req := core.WebSocketRequest{Upstream: &shared.UpstreamSnapshot{ID: "id", Version: 1}, Op: core.OpenAIResponses, ConnectionKey: "a", Headers: pipeline.Headers{pipeline.Hidden("authorization", pipeline.NewSecret("token"))}}
	first, err := slot.Acquire(t.Context(), req)
	if err != nil || first.Reused {
		t.Fatal(err)
	}
	g, ok := slot.ActiveGeneration("a")
	if !ok || g != 1 {
		t.Fatal(g, ok)
	}
	slot.SetState(g, "state")
	same, err := slot.Acquire(t.Context(), req)
	if err != nil || !same.Reused || same.Connection != first.Connection || slot.PeekState("a") != "state" {
		t.Fatal("state lost on reuse", err)
	}
	req.ConnectionKey = "b"
	next, err := slot.Acquire(t.Context(), req)
	if err != nil || first.Connection.(*testSocket).reason != "1000 switching outbound websocket" {
		t.Fatal("switch failed", err)
	}
	first.Discard(errors.New("stale"))
	slot.SetState(g, "stale")
	if slot.PeekState("b") != nil || !next.Connection.IsOpen() {
		t.Fatal("stale handle changed current generation")
	}
	if err := slot.EvictMismatched(common.OutboundWebSocketDispatchTarget{UpstreamID: "id", UpstreamVersion: 2, Op: req.Op}); err != nil || next.Connection.(*testSocket).reason != "1000 switching upstream" {
		t.Fatal("wrong version retained", err)
	}
	slot.MarkHTTPFallbackCooldown("b", time.Second)
	if !slot.IsHTTPFallbackCoolingDown("b") {
		t.Fatal("cooldown missing")
	}
	now = now.Add(time.Second)
	if slot.IsHTTPFallbackCoolingDown("b") {
		t.Fatal("expired cooldown")
	}
}

func TestSocketClosedDuringDial(t *testing.T) {
	t.Parallel()
	started, release := make(chan struct{}), make(chan struct{})
	conn := &testSocket{done: make(chan struct{})}
	slot := common.NewOutboundWebSocketSlot(func(*shared.UpstreamSnapshot) dial.WebSocketDialer {
		return func(context.Context, string, dial.WebSocketInit) (httpx.WebSocketConn, error) {
			close(started)
			<-release
			return conn, nil
		}
	}, nil)
	done := make(chan error)
	go func() {
		_, err := slot.Acquire(t.Context(), core.WebSocketRequest{Upstream: &shared.UpstreamSnapshot{}})
		done <- err
	}()
	<-started
	slot.CloseAll()
	close(release)
	if err := <-done; err == nil || err.Error() != "Inbound WebSocket connection is closed" || conn.reason != "1000 inbound websocket closed during dial" {
		t.Fatal(err, conn.reason)
	}
}

func TestExternalImageSharedCancellation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		fetch := common.NewExternalImageFetcher(func(ctx context.Context, _ *weburl.URL) (*httpx.Response, error) {
			calls++
			if calls == 1 {
				<-ctx.Done()
				return nil, context.Cause(ctx)
			}
			return &httpx.Response{Status: 404}, nil
		}, common.ExternalImageFetcherOptions{})
		first, stop := context.WithCancelCause(t.Context())
		second, cancel := context.WithCancel(t.Context())
		const url = "https://example.test/"
		done := make(chan error, 2)
		run := func(ctx context.Context) { _, err := fetch(ctx, url); done <- err }
		go run(first)
		synctest.Wait()
		go run(second)
		synctest.Wait()
		cancel()
		synctest.Wait()
		if len(done) != 0 {
			t.Fatal("later signal interrupted the shared request")
		}
		reason := errors.New("client left")
		stop(reason)
		if <-done != reason || <-done != reason {
			t.Fatal("lost cancellation cause")
		}
		for range 2 {
			r, err := fetch(t.Context(), url)
			if err != nil || r.Type != "http-error" || r.Status != 404 {
				t.Fatal(r, err)
			}
		}
		if calls != 2 {
			t.Fatal("expected a retry after rejection and a cached HTTP error", calls)
		}
	})
}

type blobStore struct {
	data   []byte
	reader *bytes.Reader
	closed bool
}

func (b *blobStore) Get(context.Context, string) ([]byte, error) { return b.data, nil }
func (b *blobStore) GetStream(context.Context, string) (io.ReadCloser, error) {
	if b.data == nil {
		return nil, nil
	}
	b.reader = bytes.NewReader(b.data)
	return b, nil
}
func (b *blobStore) Read(p []byte) (int, error) { return b.reader.Read(p) }
func (b *blobStore) Close() error               { b.closed = true; return nil }

func TestLazyImageReads(t *testing.T) {
	t.Parallel()
	data := []byte("image-data")
	store := &blobStore{data: data}
	ref := j.BlobRef{FileKey: "k", Encoding: j.BlobBase64Binary, RawByteLength: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	lazy := j.NewText(j.BlobChunk(ref)).(j.LazyText)
	prefix, err := common.ReadLazyImageHeaderPrefix(t.Context(), lazy, 3, store)
	if err != nil || string(prefix) != "ima" || store.reader.Len() != len(data)-3 || !store.closed {
		t.Fatal(prefix, err)
	}
	mixed := j.NewText(j.InlineChunk("YWJj"), j.BlobChunk(ref)).(j.LazyText)
	prefix, err = common.ReadLazyImageHeaderPrefix(t.Context(), mixed, 5, store)
	if err != nil || string(prefix) != "abcim" {
		t.Fatal(prefix, err)
	}
	full, err := common.UnspillLazyImageBytes(t.Context(), lazy, store)
	if err != nil || !bytes.Equal(full, data) {
		t.Fatal(full, err)
	}
	store.data = []byte("short")
	if _, err := common.ReadLazyImageHeaderPrefix(t.Context(), lazy, 8, store); err == nil || err.Error() != "External lazy-text blob size mismatch for k: expected 10, got 5" {
		t.Fatal(err)
	}
	store.data = []byte("IMAGE-DATA")
	if _, err := common.UnspillLazyImageBytes(t.Context(), lazy, store); err == nil || err.Error() != "External lazy-text blob hash mismatch for k" {
		t.Fatal(err)
	}
	store.data = nil
	if _, err := common.ReadVerifiedBinaryBlobBytes(t.Context(), &ref, store); err == nil || err.Error() != "External lazy-text blob missing: k" {
		t.Fatal(err)
	}
}

type failedImageClose struct {
	io.Reader
	err error
}

func (r failedImageClose) Close() error { return r.err }

func TestImageCancellationError(t *testing.T) {
	failure := errors.New("close")
	for _, status := range []int{404, 302, 200} {
		fetch := common.NewExternalImageFetcher(func(context.Context, *weburl.URL) (*httpx.Response, error) {
			return &httpx.Response{Status: status, Headers: new(httpx.Headers), Body: failedImageClose{strings.NewReader("ab"), failure}}, nil
		}, common.ExternalImageFetcherOptions{MaxBytes: new(int64(1))})
		got, err := fetch(t.Context(), "https://example.test/image")
		if err != nil || got.Type != "transport-error" || got.Err != failure {
			t.Fatalf("%d: %+v %v", status, got, err)
		}
	}
}

func TestImageInitializationFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fetch := common.NewExternalImageFetcher(nil, common.ExternalImageFetcherOptions{})
		for range 2 {
			func() {
				defer func() {
					if e := recover(); e == nil || !strings.Contains(fmt.Sprint(e), "External resource fetcher not initialized") {
						t.Fatal(e)
					}
				}()
				fetch(t.Context(), "https://example.test/image")
			}()
		}
	})
}
