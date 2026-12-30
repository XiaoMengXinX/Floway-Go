package scheduled

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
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

func TestNullPluginScheduledTask(t *testing.T) {
	rt := jsonx.NewObject(jsonx.M("runScheduledTask", nil))
	reg, err := host.Registration(jsonx.NewObject(jsonx.M("kind", "zz"), jsonx.M("runtime", rt)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.Registry.SetPluginOverlay(reg.Kind, []*core.Registration{reg.Runtime}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { core.Registry.ClearPluginOverlay(reg.Kind) })
	row := &repo.StoredUpstream{}
	row.ID, row.Kind, row.Enabled, row.UsageRefreshIntervalMinutes = "up_zz", reg.Kind, true, 60
	runner := Runner{refresh: &catalog.Refresher{}, list: func(context.Context) ([]*repo.StoredUpstream, error) { return []*repo.StoredUpstream{row}, nil }}
	err = runner.RunUpstreamScheduledTasks(t.Context(), nil, nil)
	group, ok := err.(*catalog.AggregateError)
	if !ok || group.ErrorName() != "AggregateError" || group.Error() != "Upstream scheduled tasks failed" || len(group.Errors) != 1 {
		t.Fatalf("scheduled errors: %#v", err)
	}
	task := group.Errors[0]
	cause, ok := errors.Unwrap(task).(*jsonx.TypeError)
	if task.Error() != "Scheduled upstream task failed for up_zz" || !ok || cause.Error() != "runScheduledTask is not a function" {
		t.Fatalf("task: %v, cause: %v", task, errors.Unwrap(task))
	}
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
