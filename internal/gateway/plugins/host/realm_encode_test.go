package host

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestCallbackEncodingFailure(t *testing.T) {
	r := testRealm(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	fn, err := r.run(ctx, "evaluate", "(async f=>await f())")
	if err != nil {
		t.Fatal(err)
	}
	call := func(f any) (any, error) { return Call(ctx, &Function{fn.(*Reference)}, nil, f) }
	ready, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := call(asyncCallback(func(context.Context, []any) (any, error) { close(ready); <-release; return true, nil }))
		done <- err
	}()
	<-ready
	bad := callback(func(context.Context, []any) (any, error) { return []any{goHandle{1}, struct{}{}}, nil })
	for _, f := range []any{bad, asyncCallback(bad)} {
		if _, err := call(f); err == nil || !strings.Contains(err.Error(), "unsupported plugin bridge value") {
			t.Errorf("error = %v", err)
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got, err := call(asyncCallback(func(context.Context, []any) (any, error) { return "next", nil })); err != nil || got != "next" {
		t.Fatal(got, err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.pending) != 0 {
		t.Fatal("unsettled calls")
	}
}
