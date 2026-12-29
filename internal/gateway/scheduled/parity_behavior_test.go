package scheduled

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
)

type oldestStore struct {
	responseStore
	find func() (*int64, error)
}

func (s oldestStore) FindOldestRefreshedAt(context.Context, string) (*int64, error) { return s.find() }

func TestOldestResponseConcurrentFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, release := make(chan struct{}), make(chan struct{})
		defer close(release)
		failure := errors.New("items failed")
		items := oldestStore{find: func() (*int64, error) { <-started; return nil, failure }}
		snapshots := oldestStore{find: func() (*int64, error) { close(started); <-release; return nil, nil }}
		if _, err := oldestResponse(t.Context(), "key", items, snapshots); err != failure {
			t.Fatal(err)
		}
	})
}

func TestNegativeRefreshInterval(t *testing.T) {
	row := &repo.StoredUpstream{}
	row.Enabled = true
	row.UsageRefreshIntervalMinutes = -1
	row.Kind = "test"
	runner := Runner{refresh: &catalog.Refresher{}, list: func(context.Context) ([]*repo.StoredUpstream, error) { return []*repo.StoredUpstream{row}, nil }}
	var called bool
	err := runner.RunUpstreamScheduledTasks(t.Context(), nil, func(_ context.Context, kind string, _ func(context.Context) error) error {
		called = kind == "test"
		return nil
	})
	if err != nil || !called {
		t.Fatal(called, err)
	}
}
