package cpdump_test

import (
	"context"
	"errors"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

type logStore struct {
	dump.DumpStore
	list func() ([]contracts.DumpMetadata, error)
	body io.ReadCloser
}

func (s logStore) List(context.Context, string, dump.DumpListOptions) ([]contracts.DumpMetadata, error) {
	return s.list()
}
func (s logStore) OpenWireStream(context.Context, string, string) (io.ReadCloser, error) {
	return s.body, nil
}

type subscription struct {
	dump.DumpBroker
	subscribe func(context.Context) iter.Seq2[contracts.DumpMetadata, error]
}

func (s subscription) Subscribe(ctx context.Context, _ string) iter.Seq2[contracts.DumpMetadata, error] {
	return s.subscribe(ctx)
}

func routes(t *testing.T, store dump.DumpStore, broker dump.DumpBroker) http.Handler {
	t.Helper()
	s := cptest.New(&testvec.Case{TB: t, Raw: j.NewObject()})
	s.Bindings.DumpBroker = broker
	s.Bindings.DumpStore = store
	cpdump.Register(s.Mux, cpdump.Deps{Repo: s.Repo, Resolvers: s.Resolvers})
	return s.Mux
}

const streamPath = "/api/dump/keys/k_alice/stream?session=sess-alice"

func TestEventsDuringSnapshot(t *testing.T) {
	var queued chan contracts.DumpMetadata
	var subscribed context.Context
	broker := subscription{subscribe: func(ctx context.Context) iter.Seq2[contracts.DumpMetadata, error] {
		subscribed = ctx
		queued = make(chan contracts.DumpMetadata, 1)
		return func(yield func(contracts.DumpMetadata, error) bool) {
			for meta := range queued {
				if !yield(meta, nil) {
					return
				}
			}
		}
	}}
	store := logStore{list: func() ([]contracts.DumpMetadata, error) {
		if queued == nil {
			t.Fatal("snapshot started before subscription")
		}
		meta := j.NewObject(j.M("id", "Ä"))
		queued <- meta
		close(queued)
		return []contracts.DumpMetadata{meta}, nil
	}}
	w := httptest.NewRecorder()
	routes(t, store, broker).ServeHTTP(w, httptest.NewRequest("GET", streamPath+"&q=%C3%A4", nil))
	want := "event: snapshot\ndata: {\"records\":[{\"id\":\"Ä\"}]}\n\nevent: appended\ndata: {\"id\":\"Ä\"}\n\n"
	if w.Body.String() != want || !w.Flushed {
		t.Fatalf("stream = %q, flushed = %t", w.Body.String(), w.Flushed)
	}
	if subscribed.Err() == nil {
		t.Fatal("subscription still active")
	}
}

func TestSubscriptionFailure(t *testing.T) {
	for _, step := range []string{"subscribe", "iterate"} {
		t.Run(step, func(t *testing.T) {
			duringSubscribe := step == "subscribe"
			broker := subscription{subscribe: func(ctx context.Context) iter.Seq2[contracts.DumpMetadata, error] {
				if duringSubscribe {
					panic(errors.New("subscribe failed"))
				}
				return func(func(contracts.DumpMetadata, error) bool) { panic("iterator failed") }
			}}
			store := logStore{list: func() ([]contracts.DumpMetadata, error) { return nil, nil }}
			w := httptest.NewRecorder()
			routes(t, store, broker).ServeHTTP(w, httptest.NewRequest("GET", streamPath, nil))
			if duringSubscribe {
				if w.Code != 500 || !strings.Contains(w.Body.String(), `"message":"subscribe failed"`) {
					t.Errorf("subscribe: %d %s", w.Code, w.Body)
				}
			} else if w.Code != 200 || w.Body.String() != "event: snapshot\ndata: {\"records\":[]}\n\nevent: error\ndata: {\"message\":\"iterator failed\"}\n\n" {
				t.Errorf("iteration: %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestAbortWaitingForEvent(t *testing.T) {
	waiting := make(chan struct{})
	broker := subscription{subscribe: func(ctx context.Context) iter.Seq2[contracts.DumpMetadata, error] {
		return func(func(contracts.DumpMetadata, error) bool) {
			close(waiting)
			<-ctx.Done()
		}
	}}
	store := logStore{list: func() ([]contracts.DumpMetadata, error) { return nil, nil }}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := routes(t, store, broker)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", streamPath, nil))
	}()
	select {
	case <-waiting:
		cancel()
	case <-done:
		t.Fatal("subscription ended before the first read")
	}
	<-done
	if w.Body.String() != "event: snapshot\ndata: {\"records\":[]}\n\n" {
		t.Errorf("stream = %q", w.Body)
	}
}

type brokenRecord struct{ closed bool }

func (b *brokenRecord) Read(p []byte) (int, error) { return copy(p, "{"), io.ErrUnexpectedEOF }
func (b *brokenRecord) Close() error               { b.closed = true; return nil }

func TestReadFailureAfterHeaders(t *testing.T) {
	body := &brokenRecord{}
	h := routes(t, logStore{body: body}, nil)
	r := httptest.NewRequest("GET", "/api/dump/keys/k_alice/records/id", nil)
	r.Header.Set("X-Floway-Session", "sess-alice")
	w := httptest.NewRecorder()
	defer func() {
		if v := recover(); v != http.ErrAbortHandler || !body.closed || w.Code != 200 || w.Body.String() != "{" {
			t.Fatalf("panic %v, closed %t, status %d, body %q", v, body.closed, w.Code, w.Body)
		}
	}()
	h.ServeHTTP(w, r)
}

func TestHeadClosesDetailAndSubscription(t *testing.T) {
	body := &brokenRecord{}
	var subscribed context.Context
	broker := subscription{subscribe: func(ctx context.Context) iter.Seq2[contracts.DumpMetadata, error] {
		subscribed = ctx
		return func(func(contracts.DumpMetadata, error) bool) { t.Fatal("HEAD consumed events") }
	}}
	listed := false
	h := routes(t, logStore{body: body, list: func() ([]contracts.DumpMetadata, error) {
		if subscribed == nil || subscribed.Err() != nil {
			t.Fatal("snapshot requires live subscription")
		}
		listed = true
		return nil, nil
	}}, broker)
	for _, path := range []string{"records/id", "stream"} {
		r := httptest.NewRequest(http.MethodHead, "/api/dump/keys/k_alice/"+path, nil)
		r.Header.Set("X-Floway-Session", "sess-alice")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if r.Context().Err() != nil || w.Code != 200 || w.Body.Len() != 0 {
			t.Fatalf("%s: %d %q %v", path, w.Code, w.Body, r.Context().Err())
		}
		if path == "records/id" && !body.closed {
			t.Fatal("detail stream still open")
		}
	}
	if !listed || subscribed.Err() != context.Canceled {
		t.Fatal("HEAD did not cancel subscription after snapshot")
	}
}

func TestSnapshotFailureCancelsSubscription(t *testing.T) {
	var subscribed context.Context
	broker := subscription{subscribe: func(ctx context.Context) iter.Seq2[contracts.DumpMetadata, error] {
		subscribed = ctx
		return func(func(contracts.DumpMetadata, error) bool) { t.Fatal("consumed events after snapshot failure") }
	}}
	h := routes(t, logStore{list: func() ([]contracts.DumpMetadata, error) { return nil, errors.New("snapshot failed") }}, broker)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", streamPath, nil))
	if w.Code != 500 || subscribed == nil || subscribed.Err() != context.Canceled {
		t.Fatalf("status %d, subscription %v", w.Code, subscribed)
	}
}

func TestRetainedDisconnectStream(t *testing.T) {
	broker := subscription{subscribe: func(context.Context) iter.Seq2[contracts.DumpMetadata, error] {
		return func(yield func(contracts.DumpMetadata, error) bool) {
			if yield(j.NewObject(j.M("status", j.Int(200))), nil) {
				yield(j.NewObject(j.M("status", j.Int(200)), j.M("clientDisconnected", true)), nil)
			}
		}
	}}
	store := logStore{list: func() ([]contracts.DumpMetadata, error) { return nil, nil }}
	w := httptest.NewRecorder()
	routes(t, store, broker).ServeHTTP(w, httptest.NewRequest("GET", streamPath+"&failures=true", nil))
	want := "event: snapshot\ndata: {\"records\":[]}\n\nevent: appended\ndata: {\"status\":200,\"clientDisconnected\":true}\n\n"
	if w.Body.String() != want {
		t.Fatalf("stream = %q", w.Body.String())
	}
}
