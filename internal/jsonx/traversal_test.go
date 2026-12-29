package jsonx

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
)

func TestCircularTraversal(t *testing.T) {
	a := NewArray()
	a.Append(a)
	for name, f := range map[string]func(){"clone": func() { Clone(a) }, "contains": func() { ContainsLazyText(a) }} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if _, ok := recover().(*RangeError); !ok {
					t.Fatal("expected RangeError")
				}
			}()
			f()
		})
	}
}

func TestLiveArrayEncoding(t *testing.T) {
	a := NewArray(strings.Repeat("a", 32768))
	var out strings.Builder
	for chunk, err := range EncodeChunks(a) {
		if err != nil {
			t.Fatal(err)
		}
		out.Write(chunk)
		if a.Len() == 1 {
			a.Append(true)
		}
	}
	if !strings.HasSuffix(out.String(), "a\",true]") {
		t.Fatal("missing appended value")
	}
}

func TestRecursiveJSONDepth(t *testing.T) {
	nested := func(v string) string { return strings.Repeat("[", 20000) + v + strings.Repeat("]", 20000) }
	if _, err := Parse(nested("1.0")); !errors.As(err, new(*RangeError)) {
		t.Fatal(err)
	}
	v, err := Parse(nested("null"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewReplayableBody(v, nil); !errors.As(err, new(*RangeError)) {
		t.Fatal(err)
	}
}

type eventStore struct {
	BlobStore
	mu     sync.Mutex
	events []string
}

func (s *eventStore) record(e string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
}

func (s *eventStore) Get(_ context.Context, k string) ([]byte, error) {
	s.record("get:" + k)
	return []byte{}, nil
}

func emptyChunk(k string) LazyChunk {
	return BlobChunk(BlobRef{FileKey: k, Encoding: BlobUTF8, SHA256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"})
}

func TestRepeatedBlobReads(t *testing.T) {
	s := new(eventStore)
	chunks := slices.Repeat([]LazyChunk{emptyChunk("a")}, 65537)
	got, err := UnspillText(t.Context(), NewText(chunks...), s, nil)
	if err != nil || got != "" || !slices.Equal(s.events, []string{"get:a"}) {
		t.Fatal(got, err, len(s.events))
	}
}

func TestStartMatchedReads(t *testing.T) {
	s := new(eventStore)
	v := NewObject(M("a", NewText(emptyChunk("a"))), M("b", NewText(emptyChunk("b"))))
	_, err := UnspillFields(t.Context(), v, s, func(_ *Object, k string) bool { s.record("match:" + k); return true })
	if err != nil || !slices.Equal(s.events, []string{"match:a", "get:a", "match:b", "get:b"}) {
		t.Fatal(err, s.events)
	}
}

type dependentStream struct {
	io.Reader
	closed, other chan struct{}
}

func (s dependentStream) Close() error { close(s.closed); <-s.other; return nil }

func TestClosePrefetchedTogether(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := make(chan struct{}), make(chan struct{})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s := bodyStream{ctx: ctx, cancel: cancel, opened: []*blobOpen{{stream: dependentStream{nil, a, b}}, {stream: dependentStream{nil, b, a}}}}
		s.Close()
		<-a
		<-b
	})
}

type failingStore struct {
	BlobStore
	unblock chan struct{}
}

func (s failingStore) Get(_ context.Context, key string) ([]byte, error) {
	if key == "a" {
		<-s.unblock
	}
	return nil, errors.New(key)
}

func TestFirstBlobFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := failingStore{unblock: make(chan struct{})}
		defer close(s.unblock)
		_, err := UnspillText(t.Context(), NewText(emptyChunk("a"), emptyChunk("b")), s, nil)
		if err == nil || err.Error() != "b" {
			t.Fatal(err)
		}
	})
}

func TestReleaseFinishedBlob(t *testing.T) {
	stream := io.NopCloser(strings.NewReader(""))
	s := bodyStream{plan: &bodyPlan{}, opened: []*blobOpen{{stream: stream}}, blob: &blobReader{source: stream}}
	s.finishBlob()
	if s.blob != nil || s.opened[0] != nil {
		t.Fatal("finished stream retained")
	}
}
