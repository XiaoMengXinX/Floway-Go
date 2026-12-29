package upstreams_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routes"
	up "github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/upstreams"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	vt "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/vendortest"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func responseValue(r *core.ModelsResponse) j.Value {
	if r == nil {
		return nil
	}
	headers := j.NewArray()
	for _, h := range r.Headers {
		headers.Append(j.NewArray(h.Name, h.Reveal()))
	}
	return j.NewObject(j.M("status", j.Int(int64(r.Status))), j.M("headers", headers), j.M("body", r.Body))
}

func dependencies(s *cptest.Scenario) up.Deps {
	return up.Deps{Repo: s.Repo, Registry: s.Registry, Resolvers: s.Resolvers, Now: s.Now, UUID: s.UUID, Log: func(msg string, err error) {
		if e, ok := err.(*core.ModelsUnavailableError); ok {
			err = testvec.WithErrorFields(e, j.M("displayResponse", responseValue(e.DisplayResponse)), j.M("httpResponse", responseValue(e.HTTPResponse)))
		}
		s.Log(msg, err)
	}}
}

func route(c *testvec.Case) {
	s := cptest.New(c)
	d := dependencies(s)
	up.Register(s.Mux, d)
	c.Cleanup(routes.RegisterUpstreams(s.Mux, routes.UpstreamDeps{Registry: s.Registry, Routes: d.RouteDeps()}, d.CreateUpstream))
	s.Run(c)
}

func TestVectors(t *testing.T) {
	handlers := testvec.Handlers{
		"createUpstreamBlueprintBase": func(c *testvec.Case) { c.Check(up.CreateUpstreamBlueprintBase(vt.Arg(c, 0)), nil) },
		"reshapeModelForDashboard":    func(c *testvec.Case) { c.Check(up.ReshapeModelForDashboard(vt.Arg(c, 0)), nil) },
		"serialization":               serialization,
		"saveUpstreams":               save,
	}
	for _, file := range []string{"controlPlaneModels", "createUpstream", "deleteUpstream", "fetchSavedModels", "getUpstream", "getUpstreamBlueprint", "listUpstreamOptions", "listUpstreams", "reorderUpstreams", "updateUpstream", "writeFailures"} {
		handlers[file] = route
	}
	testvec.RunWith(t, testvec.Options{Markers: cptest.Markers}, handlers)
}

func number(v j.Value) *int64 {
	n, ok := j.ReadSafeInteger(v)
	if !ok {
		return nil
	}
	return &n
}

func stored(c *testvec.Case, o *j.Object) *repo.StoredUpstream {
	if o == nil {
		return nil
	}
	u := &repo.StoredUpstream{UpstreamRecord: *vt.Record(o), Version: int64(vt.Float(o, "version"))}
	u.Hue = vt.Float(o, "hue")
	u.SortOrder = vt.Float(o, "sortOrder")
	u.CreatedAt = vt.Text(o, "createdAt")
	u.UpdatedAt = vt.Text(o, "updatedAt")
	var err error
	u.ModelPrefix, err = shared.NormalizeModelPrefix(o.Field("modelPrefix"))
	if err != nil {
		c.Fatal(err)
	}
	for _, id := range vt.Array(o, "disabledPublicModelIds").All() {
		u.DisabledPublicModelIDs = append(u.DisabledPublicModelIDs, id.(string))
	}
	for _, entry := range vt.Array(o, "proxyFallbackList").All() {
		v := entry.(*j.Object)
		e := shared.ProxyFallbackEntry{ID: vt.Text(v, "id")}
		for _, colo := range vt.Array(v, "colos").All() {
			e.Colos = append(e.Colos, colo.(string))
		}
		u.ProxyFallbackList = append(u.ProxyFallbackList, e)
	}
	cache := vt.Obj(o, "modelsCache")
	u.ModelsCache.Revision = number(cache.Field("revision"))
	u.ModelsCache.FetchedAt = number(cache.Field("fetchedAt"))
	if last, ok := cache.Object("lastError"); ok {
		u.ModelsCache.LastError = &repo.UpstreamModelsCacheError{Message: vt.Text(last, "message"), At: int64(vt.Float(last, "at")), FailureCount: int64(vt.Float(last, "failureCount"))}
	}
	return u
}

func serialization(c *testvec.Case) {
	reg := cptest.New(c).Registry
	symbol := c.Raw.Field("symbol")
	if symbol == "serializeUpstreamBlueprint" {
		c.Check(up.SerializeUpstreamBlueprint(reg, testvec.Arg[string](c, 0)))
		return
	}
	u := stored(c, vt.Arg(c, 0))
	if symbol == "modelsCacheStatus" {
		c.Check(up.ModelsCacheStatus(reg, u, number(c.Arg(1))), nil)
		return
	}
	a, _ := c.Arg(1).(*j.Array)
	manual := a.Items()
	switch symbol {
	case "serializeUpstreamFull":
		c.Check(up.SerializeUpstreamFull(reg, &u.UpstreamRecord, manual))
	case "serializeUpstreamRedacted":
		c.Check(up.SerializeUpstreamRedacted(reg, &u.UpstreamRecord, manual))
	case "serializeUpstreamForExport":
		c.Check(up.SerializeUpstreamForExport(reg, &u.UpstreamRecord, manual))
	default:
		c.Fatalf("unknown symbol %s", symbol)
	}
}

func save(c *testvec.Case) {
	// These fixtures capture the generated 48-bit versions only. Supply their
	// little-endian entropy and a distinct version for each rejected write.
	random := map[string]*j.Array{
		"insertion followed by replacement": j.NewArray("ff5f00004aac9d5a", "e51e00009d4e1966"),
		"stale second write":                j.NewArray("dfff00007c84b069", "0100000000000000"),
		"duplicate insert":                  j.NewArray("0200000000000000"),
	}
	if bytes, ok := random[vt.Text(c.Raw, "name")]; ok && !c.Raw.Has("random") {
		c.Raw.Set("random", bytes)
	}
	s := cptest.New(c)
	defer s.CheckAfter()()
	var changes []up.Change
	location := "LOCAL"
	for _, raw := range testvec.Arg[*j.Array](c, 0).All() {
		obj := raw.(*j.Object)
		change := up.Change{Previous: stored(c, vt.Obj(obj, "previous")), Next: &stored(c, vt.Obj(obj, "next")).UpstreamRecord, RuntimeLocation: &location, Scheduler: s.Schedule}
		if v, ok := obj.Get("manualModels"); ok {
			change.ManualModels = vt.Manual(v)
		}
		changes = append(changes, change)
	}
	err := dependencies(s).SaveUpstreams(c.Context(), changes)
	if e, ok := err.(*zodx.RequestError); ok {
		err = testvec.WithErrorFields(e, j.M("status", j.Int(int64(e.Status))))
	}
	c.Check(j.Undefined, err)
}
