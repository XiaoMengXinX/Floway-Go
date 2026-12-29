package search

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type heldSearch struct {
	websearch.Backend
	release chan struct{}
	entered chan string
}

func (b heldSearch) Search(ctx context.Context, req *j.Object) (*j.Object, error) {
	query, _ := req.String("query")
	b.entered <- query
	if query == "slow" {
		select {
		case <-b.release:
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		}
	}
	return j.NewObject(j.M("type", "ok"), j.M("results", j.NewArray())), nil
}

func TestConcurrentOperations(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "preserve output order"
		if fail {
			name = "first failure returns while sibling finishes"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				backend := heldSearch{release: make(chan struct{}), entered: make(chan string, 2)}
				store := &localMock{usage: j.NewArray()}
				service := websearch.CreateLocalWebSearchService(websearch.ServiceOptions{Store: store})
				session := service.CreateSession(websearch.SessionOptions{Filters: filtersFromSettings(nil)})
				session.GetBackend = func(context.Context) (*websearch.ConfiguredBackend, error) {
					return &websearch.ConfiguredBackend{Type: "enabled", Backend: "tavily", Impl: backend}, nil
				}
				ops := []websearch.Operation{{Kind: "search", Query: "slow"}, {Kind: "search", Query: "fast"}}
				if fail {
					ops = append(ops, websearch.Operation{Kind: "unsupported", SubProperty: "click"})
				}
				finished := make(chan struct{})
				var output string
				var err error
				go func() {
					defer close(finished)
					output, err = executeOperations(t.Context(), ops, session, j.NewObject())
				}()
				synctest.Wait()
				if len(backend.entered) != 2 || store.usage.Len() != 1 {
					t.Error("the fast search should finish before releasing the slow one")
				}
				select {
				case <-finished:
					if !fail {
						t.Error("returned before all successes")
					}
				default:
					if fail {
						t.Error("waiting on another search after failure")
					}
				}
				close(backend.release)
				<-finished
				synctest.Wait()
				if store.usage.Len() != 2 {
					t.Errorf("usage entries: %d", store.usage.Len())
				}
				if fail {
					var unsupported *websearch.UnsupportedLocalWebSearchFeatureError
					if !errors.As(err, &unsupported) {
						t.Errorf("failure: %v", err)
					}
				} else if err != nil || !strings.HasPrefix(output, "Search results for \"slow\"") || !strings.Contains(output, "Search results for \"fast\"") {
					t.Errorf("got %q, %v", output, err)
				}
			})
		})
	}
}
