package chatcommon

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

func host(t *testing.T, ctx context.Context) *p.Host {
	h := p.NewHost(ctx, p.HostOptions{})
	t.Cleanup(func() {
		if err := h.Close(); err != nil {
			t.Error(err)
		}
		h.DrainBackground()
	})
	return h
}

func source[S p.ProducerScope[S]](scope S, events []*j.Object, failure error) (EventStream, error) {
	return p.NewStream(scope, p.StreamOptions{}, func(_ context.Context, _ S, y p.Yield[*j.Object]) error {
		for _, e := range events {
			y.Ok(e)
		}
		if failure != nil {
			y.Err(failure)
		}
		return nil
	})
}

func collect(t *testing.T, h *p.Host, s EventStream) ([]*j.Object, error) {
	t.Helper()
	r, err := s.Open(h)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Discard()
	var out []*j.Object
	for item, err := range r.All() {
		if err != nil {
			return out, err
		}
		if item.Err != nil {
			return out, item.Err
		}
		out = append(out, item.Value)
	}
	return out, nil
}

func event(kind string, i int64) *j.Object {
	return j.NewObject(j.M("type", kind), j.M("index", j.Int(i)), j.M("output_index", j.Int(i)))
}

func TestSerializeStreams(t *testing.T) {
	t.Parallel()
	h := host(t, t.Context())
	start := func(i int64) *j.Object { return event("content_block_start", i) }
	end := func(i int64) *j.Object { return event("content_block_stop", i) }
	e := []*j.Object{start(0), start(1), start(2), event("ping", 0), end(1), end(2), end(0)}
	s, err := source(&h.Scope, e, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := SerializeAnthropicMessagesStream(&h.Scope, s)
	if err != nil {
		t.Fatal(err)
	}
	got, err := collect(t, h, out)
	if err != nil || !slices.Equal(got, []*j.Object{e[0], e[6], e[1], e[4], e[2], e[3], e[5]}) {
		t.Fatal(got, err)
	}

	s, err = source(&h.Scope, e[:2], nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err = SerializeAnthropicMessagesStream(&h.Scope, s)
	if err != nil {
		t.Fatal(err)
	}
	got, err = collect(t, h, out)
	if len(got) != 1 || err == nil || err.Error() != "Cannot serialize an interleaved stream whose active item never closed" {
		t.Fatal(got, err)
	}

	e = []*j.Object{event("response.output_item.added", 0), event("response.output_item.added", 1), event("response.failed", 0), event("response.output_item.done", 0)}
	e[0].Set("sequence_number", j.Int(0))
	e[2].Set("sequence_number", j.Int(5))
	drained := make(chan struct{})
	s, err = p.NewStream(&h.Scope, p.StreamOptions{}, func(_ context.Context, _ *p.Scope, y p.Yield[*j.Object]) error {
		for _, v := range e {
			y.Ok(v)
		}
		close(drained)
		y.Err(errors.New("late"))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err = SerializeOpenAIResponsesStream(&h.Scope, s)
	if err != nil {
		t.Fatal(err)
	}
	got, err = collect(t, h, out)
	if err != nil || len(got) != 2 || got[0] != e[0] || got[1] == e[2] || got[1].Field("sequence_number") != j.Int(1) || e[2].Field("sequence_number") != j.Int(5) {
		t.Fatal(got, err)
	}
	select {
	case <-drained:
	default:
		t.Error("source was not drained")
	}
}

func TestSerializationCancellation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		h := host(t, ctx)
		s, err := p.NewStream(&h.Scope, p.StreamOptions{}, func(ctx context.Context, _ *p.Scope, y p.Yield[*j.Object]) error {
			y.Ok(event("content_block_start", 0))
			y.Ok(event("content_block_start", 1))
			<-ctx.Done()
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		out, err := SerializeAnthropicMessagesStream(&h.Scope, s)
		if err != nil {
			t.Fatal(err)
		}
		r, err := out.Open(h)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Discard()
		if _, ok, err := r.Next(); !ok || err != nil {
			t.Fatal(ok, err)
		}
		pending := r.Start()
		synctest.Wait()
		cancel()
		if _, ok, err := pending.Wait(); ok || err != nil {
			t.Fatal(ok, err)
		}
	})
}

type restorer struct {
	last    *j.Object
	flushed bool
	fail    error
}

func (r *restorer) Push(e *j.Object) ([]*j.Object, error) {
	r.last = e.ShallowCopy()
	return []*j.Object{e, e.ShallowCopy()}, r.fail
}

func (r *restorer) Flush() []*j.Object { r.flushed = true; return []*j.Object{r.last} }
func TestLoweredStream(t *testing.T) {
	t.Parallel()
	h := host(t, t.Context())
	e := event("text", 0)
	failure := errors.New("failed")
	for _, mode := range []string{"success", "wire", "push"} {
		r := &restorer{}
		var wire error
		if mode == "wire" {
			wire = failure
		}
		if mode == "push" {
			r.fail = failure
		}
		s, err := source(&h.Scope, []*j.Object{e}, wire)
		if err != nil {
			t.Fatal(err)
		}
		out, err := RestoreLoweredStream(&h.Scope, s, r)
		if err != nil {
			t.Fatal(err)
		}
		got, err := collect(t, h, out)
		if mode == "success" {
			if err != nil || len(got) != 3 || got[0] != e || got[1] == e || got[2] != r.last || !r.flushed {
				t.Fatal(got, err)
			}
		} else if !errors.Is(err, failure) || r.flushed || mode == "wire" && len(got) != 2 || mode == "push" && len(got) != 0 {
			t.Fatal(mode, got, err)
		}
	}
}
