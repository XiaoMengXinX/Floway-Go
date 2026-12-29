package core_test

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestInterruptTrigger(t *testing.T) {
	t.Parallel()
	var controller core.GracefulInterruptController
	var triggered, handled atomic.Int32
	controller.Register(func(cb core.InterruptCallbacks) { handled.Add(1); cb.OnRejected() })
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if controller.Trigger(core.InterruptCallbacks{OnRejected: func() {
				if controller.Trigger(core.InterruptCallbacks{}) {
					t.Error("handler still installed on callback")
				}
			}}) {
				triggered.Add(1)
			}
		})
	}
	wg.Wait()
	if triggered.Load() != 1 || handled.Load() != 1 {
		t.Fatalf("triggered %d, handled %d", triggered.Load(), handled.Load())
	}
}

func TestLateOAuthCompletion(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		registry := core.NewOAuthFlightRegistry(time.Second)
		release := make(chan struct{})
		f := core.OAuthFlight[any]{Key: "key", Detach: func(work func()) error { go work(); return nil }, Execute: func(context.Context) (any, error) { <-release; return "late", nil }}
		_, err := core.RunSingleFlight(t.Context(), registry, f)
		var timeout *core.OAuthRefreshTimeoutError
		if !errors.As(err, &timeout) || registry.InFlight() != 0 {
			t.Fatalf("timeout: %v, pending %d", err, registry.InFlight())
		}
		f.Execute = func(context.Context) (any, error) { close(release); return nil, nil }
		result, err := core.RunSingleFlight(t.Context(), registry, f)
		if err != nil || result != nil {
			t.Errorf("result of next refresh: %v, %v", result, err)
		}
	})
}

func TestUnsharedFlightCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := core.RunSingleFlight(ctx, core.NewOAuthFlightRegistry(0), core.OAuthFlight[string]{Key: "key", Execute: func(context.Context) (string, error) { t.Error("refresh started"); return "", nil }})
	if err == nil || err.Error() != "This operation was aborted" {
		t.Errorf("abort: %v", err)
	}
}

type lastChunk struct{ io.ReadCloser }

func (lastChunk) ContentLength() int64                          { return 4 }
func (b lastChunk) Open(context.Context) (io.ReadCloser, error) { return b.ReadCloser, nil }

type lastReader struct{ closed int }

func (r *lastReader) Read(p []byte) (int, error) { return copy(p, "last"), io.EOF }
func (r *lastReader) Close() error               { r.closed++; return nil }

func TestCaptureFinalChunkWithEOF(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		source := &lastReader{}
		var capture io.ReadCloser
		request := core.BeginCaptureForTest(t.Context(), func(req core.CaptureRequest) core.CaptureRecorder {
			capture = req.Stream.Open()
			return recorder{&eventLog{}}
		}, core.CaptureRequest{}, lastChunk{source})
		wire, err := core.WireForTest(request).Open(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			data, err := io.ReadAll(wire)
			if err != nil || string(data) != "last" {
				t.Errorf("wire: %q %v", data, err)
			}
			wire.Close()
		}()
		p := make([]byte, 1)
		if n, err := capture.Read(p); n != 1 || err != nil || string(p) != "l" {
			t.Fatalf("first byte: %q, %v", p, err)
		}
		synctest.Wait()
		core.FailSourceForTest(request, errors.New("after upload"))
		rest, err := io.ReadAll(capture)
		capture.Close()
		if err != nil || string(rest) != "ast" || source.closed != 1 {
			t.Errorf("capture: %q, %v, closed %d times", rest, err, source.closed)
		}
	})
}

type asyncMetrics struct {
	metricSink
	pending []func(error)
}

func (m *asyncMetrics) RecordAsync(ctx context.Context, id string, sample shared.MetricSample, done func(error)) {
	m.Record(ctx, id, sample)
	m.pending = append(m.pending, done)
}

func TestMetricWriteOrder(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		sink := &asyncMetrics{metricSink: metricSink{rows: jsonx.NewArray()}}
		repo := &core.RuntimeRepo{Metrics: sink}
		metrics := []shared.MetricObservation{
			{MetricIdentity: shared.MetricIdentity{Name: "first", Labels: jsonx.NewObject()}},
			{MetricIdentity: shared.MetricIdentity{Name: "second", Labels: jsonx.NewObject()}},
		}
		result := make(chan error, 1)
		go func() { result <- core.RecordUpstreamMetrics(t.Context(), repo, "u", metrics, 0) }()
		synctest.Wait()
		if len(sink.pending) != 2 || raw(sink.rows.At(0)).Field("name") != "first" || raw(sink.rows.At(1)).Field("name") != "second" {
			t.Fatal("writes did not start in order")
		}
		failure := errors.New("second failed first")
		sink.pending[1](failure)
		if err := <-result; err != failure {
			t.Errorf("got %v, want %v", err, failure)
		}
		sink.pending[0](errors.New("late"))
	})
}

func TestResponseWhileWireWaitsForCapture(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var capture io.ReadCloser
		source := &replaySource{chunks: jsonx.NewArray("x"), events: &eventLog{}}
		request := core.BeginCaptureForTest(t.Context(), func(req core.CaptureRequest) core.CaptureRecorder {
			capture = req.Stream.Open()
			return recorder{&eventLog{}}
		}, core.CaptureRequest{}, source)
		defer capture.Close()
		wire, err := core.WireForTest(request).Open(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer wire.Close()
		done := make(chan struct{})
		go func() {
			defer close(done)
			data, err := io.ReadAll(wire)
			if err != nil || string(data) != "x" {
				t.Errorf("wire %q: %v", data, err)
			}
		}()
		synctest.Wait()
		rec := core.RespondForTest(request, core.ResponseHead{Status: 200})
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("wire waiting for capture after response")
		}
		rec.Finish()
		data, err := io.ReadAll(capture)
		if err != nil || string(data) != "x" {
			t.Errorf("capture %q: %v", data, err)
		}
	})
}

func TestOAuthInterfaceWaiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		registry := core.NewOAuthFlightRegistry(time.Second)
		release := make(chan struct{})
		go func() {
			_, err := core.RunSingleFlight(t.Context(), registry, core.OAuthFlight[string]{Key: "k", Detach: func(work func()) error { go work(); return nil }, Execute: func(context.Context) (string, error) { <-release; return "ok", nil }})
			if err != nil {
				t.Error(err)
			}
		}()
		synctest.Wait()
		go func() {
			got, err := core.RunSingleFlight(t.Context(), registry, core.OAuthFlight[any]{Key: "k"})
			if got != "ok" || err != nil {
				t.Errorf("waiter: %v %v", got, err)
			}
		}()
		synctest.Wait()
		close(release)
		synctest.Wait()
	})
}

func TestAsyncCaptureOpen(t *testing.T) {
	opened := make(chan io.ReadCloser)
	request := core.BeginCaptureForTest(t.Context(), func(req core.CaptureRequest) core.CaptureRecorder {
		go func() { opened <- req.Stream.Open() }()
		return recorder{&eventLog{}}
	}, core.CaptureRequest{}, &replaySource{chunks: jsonx.NewArray("x"), events: &eventLog{}})
	capture := <-opened
	defer capture.Close()
	core.RespondForTest(request, core.ResponseHead{Status: 200}).Finish()
	data, err := io.ReadAll(capture)
	if err != nil || string(data) != "x" {
		t.Errorf("capture %q: %v", data, err)
	}
}
