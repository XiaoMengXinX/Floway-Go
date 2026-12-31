package host

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	models "github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type refreshStore struct {
	hookStore
	failures  []string
	published [][]repo.UpstreamModelEntry
}

func (s *refreshStore) RecordModelsRefreshFailure(_ context.Context, f repo.UpstreamModelsRefreshFailure) (bool, error) {
	s.failures = append(s.failures, f.Error.Message)
	return true, nil
}
func (s *refreshStore) PublishModelsRefresh(_ context.Context, p repo.UpstreamModelsRefresh) (*int64, error) {
	s.published = append(s.published, p.Models)
	return &p.Version, nil
}

func TestPluginModelRefresh(t *testing.T) {
	ctx := t.Context()
	r := testRealm(t)
	v, err := r.run(ctx, "inspect", nil, `_=>({kind:"refresh-test",runtime:{pipelines:{},catalogMode:"remote",requiresNetworkForModels:()=>false,
	async getModels(u){
		switch(u.name){
			case "object":return {data:[]}
			case "null":return null
			case "null-entry":return [null]
			case "empty":return []
			case "set":return new Set([{id:"m1"},{id:"m2"}])
		}
	}
	}})`)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := Registration(v.(*jsonx.Object))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = core.Registry.SetPluginOverlay(reg.Kind, []*core.Registration{reg.Runtime}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { core.Registry.ClearPluginOverlay(reg.Kind) })
	for _, name := range []string{"undefined", "object", "null", "empty", "set", "null-entry"} {
		t.Run(name, func(t *testing.T) {
			u := &repo.StoredUpstream{UpstreamRecord: shared.UpstreamRecord{ID: "id", Kind: reg.Kind, Name: name}, Version: 7}
			store := &refreshStore{hookStore: hookStore{record: u}}
			ref := models.Refresher{Upstreams: store, Now: time.Now}
			_, err := ref.RefreshModelsExplicit(ctx, models.RefreshTarget{UpstreamID: u.ID, Version: u.Version}, nil)
			if name == "empty" || name == "set" || name == "null-entry" {
				if err != nil || len(store.failures) != 0 || len(store.published) != 1 {
					t.Fatalf("publish %v, failures %v, err %v", store.published, store.failures, err)
				}
				rows := store.published[0]
				if name == "null-entry" && (len(rows) != 1 || rows[0].Source != repo.AutoModel || rows[0].Model != nil) {
					t.Errorf("expected null auto entry, got %#v", rows)
				}
				if name == "empty" && (rows == nil || len(rows) != 0) {
					t.Errorf("expected empty publication, got %#v", rows)
				}
				if name == "set" && (len(rows) != 2 || rows[0].Model.Field("id") != "m1" || rows[1].Model.Field("id") != "m2") {
					t.Errorf("rows: %v", rows)
				}
				return
			}
			const want = "(intermediate value) is not iterable"
			e, ok := err.(interface{ ErrorName() string })
			if !ok || e.ErrorName() != "TypeError" || err.Error() != want || len(store.failures) != 1 || store.failures[0] != want || len(store.published) != 0 {
				t.Fatalf("publish %v, failures %v, err %v", store.published, store.failures, err)
			}
		})
	}
}

func TestGetModelsFetcherCause(t *testing.T) {
	ctx := t.Context()
	module, err := ServerImport("@floway-dev/upstream")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := testRealm(t).run(ctx, "inspect", module, `m=>({catalogMode:"remote",
		async getModels(u,{fetcher}){
			try {await fetcher("https://models.test/list")}
			catch(e){throw new m.UpstreamModelsUnavailableError(null,e)}
		}
	})`)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := Registration(object("kind", "fetch-test", "runtime", rt))
	if err != nil {
		t.Fatal(err)
	}
	fetch := func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		return nil, fmt.Errorf("fetch: %w", errors.New("offline"))
	}
	_, err = reg.Runtime.GetModels(ctx, &shared.UpstreamRecord{}, core.ModelsRequest{Fetcher: fetch})
	e, ok := err.(*core.ModelsUnavailableError)
	if !ok || e.Cause == nil || e.Cause.Error() != "fetch: offline" {
		t.Fatalf("expected model listing error with fetch cause, got %#v", err)
	}
	if cause := errors.Unwrap(e.Cause); cause == nil || cause.Error() != "offline" {
		t.Fatalf("fetch cause: %v", cause)
	}
}

func TestRegistrationModelHooks(t *testing.T) {
	ctx := t.Context()
	r := testRealm(t)
	raw, err := r.run(ctx, "inspect", nil, `_=>({
		kind:"hooks",stateSurvivesConfigChange:()=>1,validateManualModels(){},
		runtime:{pipelines:{},sameRemoteConnection:()=>1,
			runScheduledTask(){"use strict";if(this!==undefined)throw Error("receiver")}
		}
	})`)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := Registration(raw.(*jsonx.Object))
	if err != nil {
		t.Fatal(err)
	}
	if same, err := reg.Runtime.SameRemoteConnection(nil, nil); err != nil || !same {
		t.Errorf("same: %v %v", same, err)
	}
	if keep, err := reg.StateSurvivesConfigChange(nil, nil); err != nil || !keep {
		t.Errorf("keep: %v %v", keep, err)
	}
	if models, err := reg.ValidateManualModels(jsonx.NewArray()); err != nil || models != nil {
		t.Errorf("manual: %#v %v", models, err)
	}
	if err := reg.Runtime.RunScheduledTask(ctx, nil, core.ScheduledTask{}); err != nil {
		t.Error(err)
	}
}

func TestExplicitNullHooks(t *testing.T) {
	reg, err := Registration(object("kind", "hooks", "runtime", object("pipelines", object(), "runScheduledTask", nil),
		"mergeConfigPatch", nil, "validateCreateState", nil, "normalizeImportState", nil, "stateSurvivesConfigChange", nil, "validateManualModels", nil))
	if err != nil {
		t.Fatal(err)
	}
	check := func(name string, err error) {
		t.Helper()
		if e, ok := err.(*jsonx.TypeError); !ok || e.Error() != name+" is not a function" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if reg.MergeConfigPatch == nil || reg.ValidateCreateState == nil || reg.NormalizeImportState == nil ||
		reg.StateSurvivesConfigChange == nil || reg.ValidateManualModels == nil || reg.Runtime.RunScheduledTask == nil {
		t.Fatal("explicit null must be callable through the adapter")
	}
	_, err = reg.MergeConfigPatch(&shared.UpstreamRecord{}, object())
	check("registration.mergeConfigPatch", err)
	_, err = reg.ValidateCreateState(nil)
	check("registration.validateCreateState", err)
	_, err = reg.NormalizeImportState(nil)
	check("registration.normalizeImportState", err)
	_, err = reg.StateSurvivesConfigChange(nil, nil)
	check("stateSurvives", err)
	_, err = reg.ValidateManualModels(nil)
	check("registration.validateManualModels", err)
	check("runScheduledTask", reg.Runtime.RunScheduledTask(t.Context(), nil, core.ScheduledTask{}))
}

func TestGetModelsSignal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := testRealm(t)
		rt, err := r.run(t.Context(), "inspect", nil, `_=>({async getModels(u,{signal}){
   signal.throwIfAborted();
   await new Promise(resolve=>signal.addEventListener("abort",resolve));
   try{signal.throwIfAborted()}catch(e){globalThis.modelAbort=e===signal.reason&&e.message}
   return []
  }})`)
		if err != nil {
			t.Fatal(err)
		}
		reg, err := Registration(object("kind", "signal-test", "runtime", rt))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancelCause(t.Context())
		reason := errors.New("refresh canceled")
		time.AfterFunc(time.Second, func() { cancel(reason) })
		_, err = reg.Runtime.GetModels(ctx, &shared.UpstreamRecord{}, core.ModelsRequest{})
		if err != nil && err != reason {
			t.Fatal(err)
		}
		synctest.Wait()
		got, err := r.run(t.Context(), "inspect", nil, "_=>globalThis.modelAbort")
		if err != nil || got != reason.Error() {
			t.Fatalf("abort reason %v, err %v", got, err)
		}
	})
}
