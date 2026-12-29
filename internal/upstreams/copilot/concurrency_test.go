package copilot

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/copilot/fixture"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func newTokenRepo() *core.RuntimeRepo {
	m := &fixture.Mock{Row: j.NewObject(j.M("version", j.Int(1)), j.M("state", nil)), Trace: j.NewArray()}
	return m.Repo()
}

func TestDetachedTokenFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		defer ClearInProcessTokenCache()
		auth := Auth{"concurrent", 1, "github.com", "synthetic"}
		repo := newTokenRepo()
		var calls atomic.Int32
		release := make(chan struct{})
		fetch := func(ctx context.Context, _ string, _ httpx.FetchInit) (*httpx.Response, error) {
			calls.Add(1)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, context.Cause(ctx)
			}
			return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader(`{"token":"new","expires_at":4102444800,"endpoints":{"api":"https://test.example"}}`))}, nil
		}
		opts := TokenOptions{Detach: func(work func()) error { go work(); return nil }}
		ctx, cancel := context.WithCancelCause(t.Context())
		first := make(chan error, 1)
		second := make(chan error, 1)
		go func() { _, err := AcquireToken(ctx, auth, fetch, repo, opts); first <- err }()
		synctest.Wait()
		go func() {
			entry, err := AcquireToken(t.Context(), auth, fetch, repo, opts)
			if err == nil && (!entry.FreshlyMinted || text(entry.Token, "token") != "new") {
				err = errors.New("second caller did not receive the mint")
			}
			second <- err
		}()
		synctest.Wait()
		reason := errors.New("caller disconnected")
		cancel(reason)
		if err := <-first; err != reason {
			t.Errorf("caller cancellation = %v", err)
		}
		close(release)
		if err := <-second; err != nil {
			t.Fatal(err)
		}
		if calls.Load() != 1 {
			t.Fatalf("exchanges = %d", calls.Load())
		}
	})
}

func TestCancelBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		var calls atomic.Int32
		fetch := func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
			calls.Add(1)
			return nil, errors.New("transient")
		}
		done := make(chan error, 1)
		start := time.Now()
		go func() {
			_, err := AcquireToken(ctx, Auth{"cancel", 1, "github.com", "synthetic"}, fetch, newTokenRepo(), TokenOptions{})
			done <- err
		}()
		synctest.Wait()
		reason := errors.New("cancel refresh")
		cancel(reason)
		if err := <-done; err != reason {
			t.Fatalf("got %v", err)
		}
		synctest.Wait()
		if calls.Load() != 1 || time.Since(start) != 0 {
			t.Fatalf("attempts=%d elapsed=%v", calls.Load(), time.Since(start))
		}
	})
}

type blockedProcessor struct {
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
	err     error
}

func (p *blockedProcessor) CompressToWebP(_ context.Context, _ []byte, _ *platform.ImageSize) ([]byte, error) {
	p.calls.Add(1)
	p.started <- struct{}{}
	<-p.release
	return nil, p.err
}

func TestConcurrentSharedImageFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		processor := &blockedProcessor{started: make(chan struct{}, 3), release: make(chan struct{}), err: errors.New("transcode failed")}
		parts := j.NewArray()
		for _, s := range []string{"YQ==", "Yg==", "YQ=="} {
			parts.Append(j.NewObject(j.M("type", "input_image"), j.M("image_url", "data:image/png;base64,"+s)))
		}
		input := j.NewObject(j.M("input", j.NewArray(j.NewObject(j.M("type", "message"), j.M("content", parts)))))
		done := make(chan error, 1)
		go func() {
			_, err := CompressImages(t.Context(), input, "gpt", core.OpenAIResponses, processor, nil)
			done <- err
		}()
		<-processor.started
		<-processor.started
		close(processor.release)
		if err := <-done; err != processor.err {
			t.Fatal(err)
		}
		if n := processor.calls.Load(); n != 2 {
			t.Errorf("expected two simultaneous encodes, got %d", n)
		}
	})
}
