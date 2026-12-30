package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

type refreshScenario struct {
	*repo.UpstreamStore
	db          *sql.DB
	raw         obj
	trace, logs calls
	// The vector supplies random bytes in publication order.
	publish sync.Mutex
	overlap *sync.WaitGroup
}

func (s *refreshScenario) PublishModelsRefresh(ctx context.Context, p repo.UpstreamModelsRefresh) (*int64, error) {
	if msg, ok := object(s.raw, "faults").String("upstreams.publishModelsRefresh"); ok {
		s.trace.add("upstreams.publishModelsRefresh")
		return nil, errors.New(msg)
	}
	s.publish.Lock()
	defer s.publish.Unlock()
	return s.UpstreamStore.PublishModelsRefresh(ctx, p)
}

func (s *refreshScenario) RecordModelsRefreshFailure(ctx context.Context, p repo.UpstreamModelsRefreshFailure) (bool, error) {
	if msg, ok := object(s.raw, "faults").String("upstreams.recordModelsRefreshFailure"); ok {
		s.trace.add("upstreams.recordModelsRefreshFailure")
		return false, errors.New(msg)
	}
	return s.UpstreamStore.RecordModelsRefreshFailure(ctx, p)
}

func (s *refreshScenario) withKind(ctx context.Context, kind string, run func(context.Context) error) error {
	s.trace.add("enter", kind)
	defer s.trace.add("leave", kind)
	return run(ctx)
}

type scenarioKey struct{}

func mockFetch(ctx context.Context, raw string, init httpx.FetchInit) (*httpx.Response, error) {
	s := ctx.Value(scenarioKey{}).(*refreshScenario)
	u, err := weburl.Parse(raw)
	if err != nil {
		return nil, err
	}
	if u.Username() != "" || u.Password() != "" {
		return nil, jsonx.TypeErrorf("Request cannot be constructed from a URL that includes credentials: %s", raw)
	}
	method := init.Method
	if method == "" {
		method = "GET"
	}
	headers := jsonx.NewArray()
	for _, line := range httpx.NewHeaders(init.Headers).Lines() {
		headers.Append(jsonx.NewArray(line.Name, line.Value))
	}
	request := jsonx.NewObject(jsonx.M("url", raw), jsonx.M("method", method), jsonx.M("headers", headers))
	if init.Body != nil {
		body, err := init.Body.Open(ctx)
		if err != nil {
			return nil, err
		}
		defer body.Close()
		data, err := io.ReadAll(body)
		if err != nil {
			return nil, err
		}
		request.Set("body", string(data))
	}
	s.trace.add("http", request)
	if s.overlap != nil {
		s.overlap.Done()
		s.overlap.Wait()
	}
	for _, v := range objects(array(s.raw, "http")) {
		if field(v, "url") != raw {
			continue
		}
		if err := execSQL(ctx, s.db, array(v, "sql")); err != nil {
			return nil, err
		}
		if msg, ok := v.String("error"); ok {
			return nil, errors.New(msg)
		}
		res := &httpx.Response{Status: int(number(v, "status")), StatusText: field(v, "statusText"), Headers: new(httpx.Headers)}
		if res.Status == 0 {
			res.Status = 200
		}
		for _, pair := range array(v, "headers").All() {
			h := strs(pair)
			res.Headers.Append(h[0], h[1])
		}
		if body, ok := v.String("body"); ok {
			res.Body = io.NopCloser(strings.NewReader(body))
		}
		return res, nil
	}
	return nil, fmt.Errorf("unexpected mock URL %q", raw)
}

func (s *refreshScenario) registration(v obj) *core.Registration {
	reg := &core.Registration{Kind: field(v, "kind"), CatalogMode: shared.UpstreamCatalogMode(field(v, "catalogMode"))}
	if required, ok := v.Bool("requiresNetwork"); ok {
		reg.RequiresNetworkForModels = func(*shared.UpstreamRecord) bool { return required }
	}
	d := object(v, "discover")
	reg.GetModels = func(ctx context.Context, u *shared.UpstreamRecord, req core.ModelsRequest) ([]shared.Model, error) {
		var manual []string
		for _, m := range req.ManualModels {
			manual = append(manual, field(m, "upstreamModelId"))
		}
		s.trace.add("getModels", u.ID, jsonx.NewObject(jsonx.M("manualModels", manual)))
		if value, ok := d.Get("throw"); ok {
			return nil, vectorError(value)
		}
		if models, ok := d.Array("models"); ok {
			return objects(models), nil
		}
		fetch := object(d, "fetch")
		options := object(fetch, "init")
		init := httpx.FetchInit{Method: field(options, "method")}
		for k, v := range object(options, "headers").All() {
			init.Headers = append(init.Headers, httpx.HeaderLine{Name: k, Value: v.(string)})
		}
		if body, ok := options.String("body"); ok {
			init.Body = httpx.TextBody(body)
		}
		run := func() (*httpx.Response, error) { return req.Fetcher(ctx, field(fetch, "url"), init) }
		if d.Has("text") || d.Has("after") {
			response, err := run()
			if err != nil {
				return nil, err
			}
			defer response.Body.Close()
			data, err := io.ReadAll(response.Body)
			if err != nil {
				return nil, err
			}
			if after, ok := d.Get("after"); ok {
				return nil, vectorError(after)
			}
			return nil, fmt.Errorf("HTTP %d: %s", response.Status, data)
		}
		return core.FetchUpstreamModels(run, func(value any) ([]shared.Model, bool, error) {
			o, _ := value.(obj)
			data, ok := o.Array("data")
			return objects(data), ok, nil
		})
	}
	return reg
}

func responseValue(r *core.ModelsResponse) any {
	if r == nil {
		return nil
	}
	headers := jsonx.NewArray()
	for _, h := range r.Headers {
		headers.Append(jsonx.NewArray(h.Name, h.Reveal()))
	}
	return jsonx.NewObject(jsonx.M("status", r.Status), jsonx.M("headers", headers), jsonx.M("body", r.Body))
}

func errorValue(err error) obj {
	if v, ok := err.(thrown); ok {
		return jsonx.NewObject(jsonx.M("thrown", v.value))
	}
	out := jsonx.NewObject(jsonx.M("name", testvec.ErrorName(err)), jsonx.M("message", err.Error()))
	switch e := err.(type) {
	case *core.ModelsUnavailableError:
		out.Set("displayResponse", responseValue(e.DisplayResponse))
		out.Set("httpResponse", responseValue(e.HTTPResponse))
	case *AggregateError:
		items := jsonx.NewArray()
		for _, sub := range e.Errors {
			items.Append(errorValue(sub))
		}
		out.Set("errors", items)
	}
	if cause := errors.Unwrap(err); cause != nil {
		out.Set("cause", errorValue(cause))
	}
	return out
}

func refreshValue(r RefreshResult) obj {
	out := jsonx.NewObject(jsonx.M("kind", r.Kind))
	if r.Kind == "discovered" {
		entries := jsonx.NewArray()
		for _, e := range r.Entries {
			entries.Append(jsonx.NewObject(jsonx.M("source", string(e.Source)), jsonx.M("model", e.Model)))
		}
		out.Set("entries", entries)
		out.Set("publication", r.Publication)
		if r.Version != nil {
			out.Set("version", *r.Version)
		}
	}
	return out
}

func concurrentRefresh(ctx context.Context, r *Refresher, target RefreshTarget, location *string) []obj {
	var wg sync.WaitGroup
	results := make([]obj, 2)
	for i := range results {
		wg.Go(func() {
			result, err := r.RefreshModels(ctx, target, location)
			if err != nil {
				results[i] = jsonx.NewObject(jsonx.M("error", err.Error()))
				return
			}
			result.Version = nil
			results[i] = refreshValue(result)
		})
	}
	wg.Wait()
	if field(results[1], "publication") == "published" {
		slices.Reverse(results)
	}
	return results
}

func (s *refreshScenario) run(c *testvec.Case, r *Refresher) (any, error) {
	ctx := context.WithValue(c.Context(), scenarioKey{}, s)
	var with WithUpstreamKind
	if slices.Contains(c.Args(), any("withUpstreamKind")) {
		with = s.withKind
	}
	var location *string
	for _, v := range c.Args() {
		if v, ok := v.(string); ok && v != "withUpstreamKind" {
			location = &v
		}
	}
	switch field(c.Raw, "symbol") {
	case "listDueModelsRefresh":
		at := int64(testvec.IntArg(c, 0))
		rows, err := r.ListDueModelsRefresh(ctx, &at, with)
		out := jsonx.NewArray()
		for _, row := range rows {
			out.Append(jsonx.NewObject(jsonx.M("id", row.ID), jsonx.M("kind", row.Kind), jsonx.M("version", row.Version)))
		}
		return out, err
	case "refreshAllUpstreamModels":
		return jsonx.Undefined, r.RefreshAllUpstreamModels(ctx, location, with, nil)
	case "scheduleUpstreamModelsRefresh":
		o := testvec.Arg[obj](c, 0)
		u := &repo.StoredUpstream{UpstreamRecord: shared.UpstreamRecord{ID: field(o, "id"), Kind: field(o, "kind"), Config: o.Field("config"), Enabled: o.Field("enabled") == true}, Version: number(o, "version")}
		settled := jsonx.NewArray()
		err := r.ScheduleUpstreamModelsRefresh(ctx, u, location, func(wait func() *RefreshResult) {
			s.trace.add("scheduler")
			if result := wait(); result != nil {
				settled.Append(refreshValue(*result))
			} else {
				settled.Append(jsonx.Undefined)
			}
		}, with)
		return jsonx.NewObject(jsonx.M("scheduled", settled.Len()), jsonx.M("settled", settled)), err
	default:
		o := testvec.Arg[obj](c, 0)
		target := RefreshTarget{field(o, "upstreamId"), number(o, "version")}
		if len(c.Args()) == 3 {
			s.overlap = &sync.WaitGroup{}
			s.overlap.Add(2)
			return concurrentRefresh(ctx, r, target, location), nil
		}
		run := r.RefreshModels
		if field(c.Raw, "symbol") == "refreshModelsExplicit" {
			run = r.RefreshModelsExplicit
		}
		result, err := run(ctx, target, location)
		return refreshValue(result), err
	}
}

func readRows(c *testvec.Case, db *sql.DB, table string) arr {
	rows, err := db.Query("SELECT * FROM " + table + " ORDER BY 1, 2, 3")
	check(c, err)
	defer rows.Close()
	columns, err := rows.Columns()
	check(c, err)
	result := jsonx.NewArray()
	for rows.Next() {
		values := make([]any, len(columns))
		dest := make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		check(c, rows.Scan(dest...))
		row := jsonx.NewObject()
		for i, v := range values {
			row.Set(columns[i], testvec.Normalize(v))
		}
		result.Append(row)
	}
	check(c, rows.Err())
	return result
}

var registryMu sync.Mutex

func runRefresh(c *testvec.Case, db *sql.DB, storage *repo.Repo) {
	s := &refreshScenario{UpstreamStore: storage.Upstreams, db: db, raw: c.Raw}
	r := NewRefresher(storage)
	r.Upstreams = s
	r.Now = func() time.Time { return time.UnixMilli(number(c.Raw, "now")) }
	r.Log = func(msg string, err error) { s.logs.add(msg, err) }
	var regs []*core.Registration
	for _, v := range objects(array(c.Raw, "registrations")) {
		regs = append(regs, s.registration(v))
	}
	before := map[string]arr{}
	for _, table := range []string{"upstreams", "upstream_models"} {
		before[table] = readRows(c, db, table)
	}
	// Registry updates are process-wide, including during concurrent refresh.
	registryMu.Lock()
	defer registryMu.Unlock()
	prev, err := core.Registry.ReplaceAllBuiltinsForTesting(regs)
	check(c, err)
	defer func() { _, err := core.Registry.ReplaceAllBuiltinsForTesting(prev); check(c, err) }()
	result, err := s.run(c, r)
	if err != nil {
		if !c.Raw.Has("error") {
			c.Fatal(err)
		}
		c.Diff("error", c.Raw.Field("error"), errorValue(err))
	} else {
		c.Check(result, nil)
	}
	if s.overlap != nil || field(c.Raw, "symbol") == "scheduleUpstreamModelsRefresh" {
		s.trace.compare(c, "trace")
	} else {
		// Only discoveries in the same parallel batch can be reordered.
		for i := 0; i < len(s.trace.items); {
			if s.trace.items[i].At(0) != "getModels" {
				i++
				continue
			}
			j := i + 1
			for j < len(s.trace.items) && s.trace.items[j].At(0) == "getModels" {
				j++
			}
			slices.SortFunc(s.trace.items[i:j], func(a, b arr) int { return strings.Compare(a.At(1).(string), b.At(1).(string)) })
			i = j
		}
		c.Diff("trace", c.Raw.Field("trace"), s.trace.items)
	}
	s.logs.compare(c, "logs")
	for table, rows := range before {
		got := readRows(c, db, table)
		if want, ok := object(c.Raw, "after").Get(table); ok {
			c.Diff(table, want, got)
		} else if !jsonx.Equal(rows, got) {
			c.Errorf("%s changed", table)
		}
	}
}
