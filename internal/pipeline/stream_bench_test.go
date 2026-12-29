package pipeline

import (
	"context"
	"testing"
)

func BenchmarkStreamRead(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		h := NewHost(b.Context(), HostOptions{Assertions: AssertNever})
		reader := openOn(b, h, counting(b, &h.Scope, 128))
		n := 0
		for item, err := range reader.All() {
			n++
			if err != nil || item.Value != n {
				b.Fatalf("read %d: %v, %v", n, item, err)
			}
		}
		if n != 128 {
			b.Fatalf("got %d items", n)
		}
		if err := h.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestStreamReadInterleaved(t *testing.T) {
	h := NewHost(t.Context(), HostOptions{})
	r := openOn(t, h, counting(t, &h.Scope, 5))
	first := r.Start()
	for item, err := range r.All() {
		if err != nil || item.Value != 2 {
			t.Fatalf("first iteration: %v %v", item, err)
		}
		break
	}
	third := r.Start()
	want := 4
	for item, err := range r.All() {
		if err != nil || item.Value != want {
			t.Fatalf("second iteration: %v %v", item, err)
		}
		want++
	}
	if want != 6 {
		t.Fatal("incomplete stream")
	}
	for _, p := range []*PendingRead[int]{first, third, first} {
		item, ok, err := p.Wait()
		expected := 1
		if p == third {
			expected = 3
		}
		if err != nil || !ok || item.Value != expected {
			t.Fatalf("pending read: %v %v %v", item, ok, err)
		}
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestStreamCancelWhilePending(t *testing.T) {
	h := NewHost(t.Context(), HostOptions{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release := make(chan struct{})
	stream, err := NewStream(&h.Scope, StreamOptions{}, func(_ context.Context, _ *Scope, yield Yield[int]) error {
		yield.Ok(1)
		cancel()
		<-release
		yield.Ok(2)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	reader := openOn(t, h, stream)
	n := 0
	for item, err := range reader.AllContext(ctx) {
		n++
		if n == 1 && (err != nil || item.Value != 1) || n == 2 && err != context.Canceled {
			t.Errorf("read %d: %v, %v", n, item, err)
		}
	}
	close(release)
	if n != 2 {
		t.Errorf("got %d reads", n)
	}
	if err := reader.Discard(); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h.DrainBackground()
}
