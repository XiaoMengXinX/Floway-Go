package catalog

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	setup "github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func subjectOf(o obj) Subject { return Subject{number(o, "id"), o.Field("isAdmin") == true} }

func candidateVector(c *testvec.Case, r Reader) {
	o := testvec.Arg[obj](c, 0)
	random := array(c.Raw, "mathRandom").Items()
	in := CandidateInput{Subject: subjectOf(object(o, "subject")), UpstreamIDs: strs(o.Field("upstreamIds")), Model: field(o, "model"), Kind: shared.ModelKind(field(o, "kind")), RandomizeUpstreams: o.Field("randomizeUpstreams") == true, Random: func() float64 {
		if len(random) == 0 {
			c.Fatal("unexpected random draw")
		}
		v := random[0].(jsonx.Number).Float64()
		random = random[1:]
		return v
	}}
	result, err := r.EnumerateModelCandidates(c.Context(), in)
	check(c, err)
	if len(random) > 0 {
		c.Errorf("%d unused random draws", len(random))
	}
	snapshots := map[string]*shared.UpstreamSnapshot{}
	candidates := jsonx.NewArray()
	for _, v := range result.Candidates {
		u := v.Upstream
		if prev := snapshots[u.ID]; prev != nil && prev != u {
			c.Errorf("snapshot changed for %s", u.ID)
		}
		snapshots[u.ID] = u
		row := jsonx.NewObject(jsonx.M("upstream", u.ID), jsonx.M("model", modelID(v.Model)))
		if c.Raw.Field("full") == true {
			proxies := jsonx.NewArray()
			for _, p := range u.ProxyFallbackList {
				proxies.Append(p.Object())
			}
			row.Set("upstream", jsonx.NewObject(
				jsonx.M("id", u.ID),
				jsonx.M("kind", u.Kind),
				jsonx.M("version", u.Version),
				jsonx.M("config", u.Config),
				jsonx.M("proxyFallbackList", proxies)),
			)
			row.Set("model", v.Model)
		}
		if v.Rules != nil {
			row.Set("rules", v.Rules)
		}
		candidates.Append(row)
	}
	c.Check(testvec.AnyOrder(jsonx.NewObject(jsonx.M("sawModel", result.SawModel), jsonx.M("candidates", candidates))), nil)
}

type calls struct {
	mu    sync.Mutex
	items []arr
}

func (s *calls) add(args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = append(s.items, jsonx.NewArray(args...))
}
func sortedCalls(items []arr) []arr {
	out := slices.Clone(items)
	slices.SortStableFunc(out, func(a, b arr) int { return strings.Compare(a.At(0).(string), b.At(0).(string)) })
	return out
}
func (s *calls) compare(c *testvec.Case, key string) {
	var want []arr
	for _, item := range array(c.Raw, key).All() {
		want = append(want, item.(arr))
	}
	c.Diff(key, jsonx.NewArray(asValues(sortedCalls(want))...), sortedCalls(s.items))
}

func asValues[T any](values []T) []any {
	a := make([]any, len(values))
	for i, v := range values {
		a[i] = v
	}
	return a
}

type tracingReader struct {
	Reader
	calls
	faults obj
}

func (r *tracingReader) List(ctx context.Context) ([]*contracts.ModelAlias, error) {
	r.add("modelAliases.list")
	if msg, ok := r.faults.String("modelAliases.list"); ok {
		return nil, errors.New(msg)
	}
	return r.Aliases.List(ctx)
}
func (r *tracingReader) GetByName(ctx context.Context, name string) (*contracts.ModelAlias, error) {
	return r.Aliases.GetByName(ctx, name)
}
func (r *tracingReader) ListIDsByUserID(ctx context.Context, id int64) ([]int64, error) {
	r.add("groups.listIdsByUserId", id)
	return r.Groups.ListIDsByUserID(ctx, id)
}
func (r *tracingReader) ListByPrincipals(ctx context.Context, p []ac.AccessPrincipal) ([]*ac.AccessRecord, error) {
	principals := jsonx.NewArray()
	for _, v := range p {
		principals.Append(v.Object())
	}
	r.add("accessRecords.listByPrincipals", principals)
	return r.AccessRecords.ListByPrincipals(ctx, p)
}
func (r *tracingReader) ListCatalog(ctx context.Context, f repo.CatalogFilter) (*repo.UpstreamCatalog, error) {
	var filter obj
	if f.Include != nil {
		filter = jsonx.NewObject(jsonx.M("include", f.Include))
		if f.PreserveIncludeOrder {
			filter.Set("preserveIncludeOrder", true)
		}
	} else if len(f.Exclude) > 0 {
		filter = jsonx.NewObject(jsonx.M("exclude", f.Exclude))
	}
	r.add("upstreamModels.listCatalog", filter)
	return r.Models.ListCatalog(ctx, f)
}
func (r *tracingReader) Resolve(ctx context.Context, in repo.ModelResolution) ([]*repo.ResolvedModel, error) {
	var ids any
	if in.UpstreamIDs != nil {
		ids = in.UpstreamIDs
	}
	r.add("upstreamModels.resolve", jsonx.NewObject(jsonx.M("modelIds", in.ModelIDs), jsonx.M("upstreamIds", ids)))
	return r.Models.Resolve(ctx, in)
}

func entriesValue(entries []AddressableIDEntry) arr {
	out := jsonx.NewArray()
	for _, e := range entries {
		item := jsonx.NewObject(jsonx.M("id", e.ID))
		if e.Unlisted {
			item.Set("unlisted", true)
		}
		item.Set("model", e.Model)
		item.Set("upstreams", upstreamIDs(e.Upstreams))
		contributions := jsonx.NewArray()
		for _, v := range e.Contributions {
			contributions.Append(jsonx.NewArray(v.Upstream.ID, modelID(v.Model)))
		}
		item.Set("contributions", contributions)
		out.Append(item)
	}
	return out
}

func listVector(c *testvec.Case, source Reader) {
	trace := &tracingReader{Reader: source}
	r := Reader{trace, trace, trace, trace}
	subject, ids := subjectOf(testvec.Arg[obj](c, 0)), strs(c.Arg(1))
	if field(c.Raw, "symbol") == "loadModels" {
		c.Check(r.LoadModels(c.Context(), subject, ids))
	} else {
		surfaces, err := r.LoadAddressableSurfaces(c.Context(), subject, ids)
		check(c, err)
		var names, listed []string
		for _, alias := range surfaces.Aliases {
			names = append(names, alias.Name)
		}
		for _, model := range ListedRealModels(surfaces.CallerAddressable) {
			listed = append(listed, modelID(model))
		}
		c.Check(jsonx.NewObject(
			jsonx.M("callerAddressable", entriesValue(surfaces.CallerAddressable)),
			jsonx.M("gatewayAddressable", entriesValue(surfaces.GatewayAddressable)),
			jsonx.M("aliases", names),
			jsonx.M("listedRealModels", listed),
		), nil)
	}
	trace.compare(c, "calls")
}

// The endpoint vectors span several packages. Compare the catalog returned
// to each client, projecting client-specific responses back to model IDs.
func endpointVector(c *testvec.Case, r Reader) {
	request := testvec.Arg[obj](c, 0)
	path, err := url.Parse(field(request, "path"))
	check(c, err)
	subject := Subject{ID: 2}
	var ids []string
	if field(request, "key") == "raw-k3" {
		subject.ID = 3
		ids = []string{"b"}
	}
	result := object(c.Raw, "result")
	expected, err := jsonx.Parse(field(object(result, "json"), "$json"))
	check(c, err)
	want := expected.(obj)
	query := path.Query()
	if query.Has("endpoint") {
		if _, err := setup.NormalizeAgentSetupEndpoint(query.Get("endpoint")); err != nil {
			c.Diff("invalid endpoint", result.Field("status"), 400)
			c.Diff("query validation", object(want, "error").Field("message"), err.Error())
			return
		}
	}
	if query.Has("provider") {
		if _, err := zodx.Parse(c.Context(), setup.AgentSetupProviderSchema, query.Get("provider")); err != nil {
			c.Diff("invalid provider", result.Field("status"), 400)
			c.Diff("query validation", object(want, "error").Field("message"), "Invalid provider identifier")
			return
		}
	}
	r.Aliases = &tracingReader{Reader: r, faults: object(c.Raw, "faults")}
	list, err := r.LoadModels(c.Context(), subject, ids)
	if err != nil {
		c.Diff("storage failure", result.Field("status"), 502)
		c.Diff("storage error", object(want, "error").Field("message"), err.Error())
		return
	}
	if want.Has("object") {
		c.Diff("public catalog", result.Field("json"), list)
		return
	}
	models := objects(array(list, "data"))
	if field(c.Raw, "symbol") == "serveGeminiModelInfo" {
		id := strings.TrimPrefix(strings.TrimPrefix(path.Path, "/v1beta/models/"), "models/")
		i := slices.IndexFunc(models, func(m obj) bool { return modelID(m) == id && m.Field("kind") == "generation" })
		if i < 0 {
			c.Diff("missing generation model", result.Field("status"), 404)
			return
		}
		c.Diff("model id", want.Field("baseModelId"), modelID(models[i]))
		c.Diff("display name", want.Field("displayName"), models[i].Field("display_name"))
		return
	}
	ua := field(request, "userAgent")
	var actual, wanted []string
	for _, m := range models {
		if (strings.HasPrefix(ua, "pi/") || strings.HasPrefix(ua, "google-genai-sdk/") || strings.HasPrefix(ua, "codex_cli_rs/")) && m.Field("kind") != "generation" {
			continue
		}
		id := modelID(m)
		if strings.HasPrefix(ua, "claude-code/") && number(object(m, "limits"), "max_context_window_tokens") >= 1000000 {
			id += "[1m]"
		}
		actual = append(actual, id)
	}
	rows := array(want, "models")
	if rows == nil {
		rows = array(want, "data")
	}
	for _, m := range objects(rows) {
		id := modelID(m)
		if id == "" {
			id = field(m, "slug")
		}
		if id == "" {
			id = strings.TrimPrefix(field(m, "name"), "models/")
		}
		wanted = append(wanted, id)
	}
	if !slices.Equal(wanted, actual) {
		c.Errorf("catalog ids %v, want %v", actual, wanted)
	}
}
