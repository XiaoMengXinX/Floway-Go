package catalog

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type obj = *jsonx.Object
type arr = *jsonx.Array

func array(o obj, k string) arr    { a, _ := o.Array(k); return a }
func number(o obj, k string) int64 { n, _ := o.Number(k); return int64(n.Float64()) }
func integer(o obj, k string) *int64 {
	if _, ok := o.Number(k); !ok {
		return nil
	}
	v := number(o, k)
	return &v
}
func strs(v any) []string {
	a, ok := v.(arr)
	if !ok {
		return nil
	}
	out := make([]string, a.Len())
	for i, x := range a.All() {
		out[i] = x.(string)
	}
	return out
}
func objects(a arr) []obj {
	out := make([]obj, a.Len())
	for i, x := range a.All() {
		out[i] = x.(obj)
	}
	return out
}
func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func readFile(t testing.TB, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	check(t, err)
	return data
}

func TestVectors(t *testing.T) {
	platform.InitFetch(mockFetch, platform.FetchOptions{})
	// Apply migrations once, then give each case a private copy.
	path := filepath.Join(t.TempDir(), "schema.db")
	db, err := sqldb.Open(path)
	check(t, err)
	check(t, migrations.Apply(t.Context(), db, migrations.Files))
	check(t, db.Close())
	schema := readFile(t, path)
	setup, err := jsonx.Parse(string(readFile(t, "testdata/catalog-setup.json")))
	check(t, err)
	listing := func(run func(*testvec.Case, Reader)) func(*testvec.Case) {
		return func(c *testvec.Case) {
			db, r := vectorDB(c, schema, setup.(obj))
			check(c, execSQL(c.Context(), db, array(c.Raw, "sql")))
			run(c, NewReader(r))
		}
	}
	refresh := func(c *testvec.Case) {
		db, r := vectorDB(c, schema, object(c.Raw, "setup"))
		runRefresh(c, db, r)
	}
	testvec.RunWith(t, testvec.Options{Parallel: true, Markers: testvec.Markers{"$digest": decodeTextDigest}}, testvec.Handlers{
		"constants": func(c *testvec.Case) {
			c.Check(map[string]int{"MODEL_CATALOG_REVISION": ModelCatalogRevision, "AUTOMATIC_REFRESH_INTERVAL_MS": AutomaticRefreshIntervalMS, "MAX_STORED_MODEL_ERROR_LENGTH": MaxStoredModelErrorLength}[field(c.Raw, "symbol")], nil)
		},
		"isModelsCacheDue": func(c *testvec.Case) {
			m := testvec.Arg[obj](c, 0)
			c.Check(IsModelsCacheDue(repo.UpstreamModelsCacheState{Revision: integer(m, "revision"), FetchedAt: integer(m, "fetchedAt")}, int64(testvec.IntArg(c, 1)), testvec.Arg[bool](c, 2)), nil)
		},
		"storedModelErrorMessage": func(c *testvec.Case) {
			msg := StoredModelErrorMessage(testvec.Arg[string](c, 0))
			n := jsonx.UTF16Len(msg)
			c.Check(jsonx.NewObject(jsonx.M("length", n), jsonx.M("tail", jsonx.Slice(msg, max(0, n-3), n))), nil)
		},
		"modelsRefreshErrorMessage": func(c *testvec.Case) {
			if field(c.Raw, "symbol") == "isModelsRefreshConfigurationError" {
				var err error = errors.New("error")
				if c.Arg(0) == "InvalidProxyConfigurationError" {
					err = dial.NewInvalidProxyConfigurationError("proxy", nil)
				}
				c.Check(IsModelsRefreshConfigurationError(err), nil)
			} else if o, ok := c.Arg(0).(obj); ok && !o.Has("unavailable") {
				c.Check(ModelsRefreshErrorMessage(o.Field("value")))
			} else {
				c.Check(ModelsRefreshErrorMessage(vectorError(c.Arg(0))))
			}
		},
		"sortByModelId":                  func(c *testvec.Case) { c.Check(SortByModelID(strs(c.Arg(0)), func(s string) string { return s }), nil) },
		"toPublicModel":                  func(c *testvec.Case) { c.Check(ToPublicModel(testvec.Arg[obj](c, 0))) },
		"mergeIntoCatalog":               mergeVector,
		"mergeAliasesIntoModels":         aliasVector,
		"enumerateModelCandidates":       listing(candidateVector),
		"loadAddressableSurfaces":        listing(listVector),
		"loadModels":                     listing(listVector),
		"scenario-modelListingEndpoints": listing(endpointVector),
		"concurrentRefresh":              refresh,
		"refreshModels":                  refresh,
		"listDueModelsRefresh":           refresh,
		"refreshAllUpstreamModels":       refresh,
		"scheduleUpstreamModelsRefresh":  refresh,
	})
}

func execSQL(ctx context.Context, db *sql.DB, statements arr) error {
	for _, v := range statements.All() {
		if _, err := db.ExecContext(ctx, v.(string)); err != nil {
			return err
		}
	}
	return nil
}

func vectorDB(c *testvec.Case, schema []byte, setup obj) (*sql.DB, *repo.Repo) {
	path := filepath.Join(c.TempDir(), "catalog.db")
	check(c, os.WriteFile(path, schema, 0600))
	db, err := sqldb.Open(path)
	check(c, err)
	c.Cleanup(func() { db.Close() })
	tx, err := db.Begin()
	check(c, err)
	defer tx.Rollback()
	for _, pair := range array(setup, "rows").All() {
		table := pair.(arr)
		for _, row := range objects(table.At(1).(arr)) {
			var values []any
			for _, v := range row.All() {
				if n, ok := v.(jsonx.Number); ok {
					v = n.Float64()
				}
				values = append(values, v)
			}
			_, err = tx.Exec("INSERT INTO "+table.At(0).(string)+" ("+strings.Join(row.Keys(), ",")+") VALUES (?"+strings.Repeat(",?", len(values)-1)+")", values...)
			check(c, err)
		}
	}
	check(c, tx.Commit())
	check(c, execSQL(c.Context(), db, array(setup, "sql")))
	random := strings.Join(strs(array(c.Raw, "random")), "")
	now := time.UnixMilli(number(c.Raw, "now"))
	return db, repo.New(db, repo.Options{Random: hex.NewDecoder(strings.NewReader(random)), Now: func() time.Time { return now }})
}

type thrown struct{ value any }

func (t thrown) Error() string {
	msg, err := errorMessage(t.value)
	if err != nil {
		return err.Error()
	}
	return msg
}

func vectorError(v any) error {
	if s, ok := v.(string); ok {
		return errors.New(s)
	}
	o := v.(obj)
	if u, ok := o.Object("unavailable"); ok {
		var cause error
		if value, ok := u.Get("cause"); ok {
			cause = vectorError(value)
		}
		var res *core.ModelsResponse
		if r, ok := u.Object("response"); ok {
			res = &core.ModelsResponse{Status: int(number(r, "status")), Body: field(r, "body")}
			for _, pair := range array(r, "headers").All() {
				h := strs(pair)
				res.Headers = append(res.Headers, pipeline.Plain(h[0], h[1]))
			}
		}
		return core.NewModelsUnavailableError(res, cause)
	}
	if msg, ok := o.String("message"); ok {
		err := errors.New(msg)
		if cause, ok := o.Get("cause"); ok {
			return jsonx.WithCause(err, vectorError(cause))
		}
		return err
	}
	return thrown{o.Field("value")}
}

func upstreamIDs(items []CatalogUpstreamMeta) []string {
	var ids []string
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}

func mergeVector(c *testvec.Case) {
	a := CreateCatalogAccumulator()
	input := testvec.Arg[arr](c, 0)
	before := jsonx.Clone(input)
	for _, v := range input.All() {
		row := v.(arr)
		m := row.At(1).(obj)
		id := modelID(m)
		if row.Len() > 2 {
			id = row.At(2).(string)
		}
		MergeIntoCatalog(a, CatalogUpstreamMeta{ID: row.At(0).(string)}, m, id)
	}
	out := jsonx.NewArray()
	for _, id := range a.IDs {
		items := a.ContributionsByID[id]
		out.Append(jsonx.NewObject(
			jsonx.M("id", id),
			jsonx.M("model", a.ByID[id]),
			jsonx.M("upstreams", upstreamIDs(DistinctUpstreamsFromContributions(items))),
			jsonx.M("contributions", len(items))),
		)
	}
	c.Check(out, nil)
	c.Diff("sources", before, input)
}

func aliasVector(c *testvec.Case) {
	o := testvec.Arg[obj](c, 0)
	input := AliasInput{GatewayAddressableModelIDs: map[string]InternalModel{}, CallerAddressableModelIDs: map[string]InternalModel{}, NarrowTargets: o.Field("narrowTargets") == true}
	for _, m := range objects(array(o, "gatewayModels")) {
		input.GatewayAddressableModelIDs[modelID(m)] = m
	}
	for _, id := range strs(o.Field("realModelIds")) {
		input.RealModels = append(input.RealModels, input.GatewayAddressableModelIDs[id])
	}
	for _, id := range strs(o.Field("callerIds")) {
		input.CallerAddressableModelIDs[id] = input.GatewayAddressableModelIDs[id]
	}
	for _, v := range objects(array(o, "aliases")) {
		a := &contracts.ModelAlias{Name: field(v, "name"), Kind: shared.ModelKind(field(v, "kind")), Selection: contracts.AliasSelection(field(v, "selection")), VisibleInModelsList: v.Field("visibleInModelsList") == true, SortOrder: float64(number(v, "sortOrder")), AnnouncedMetadata: object(v, "announcedMetadata")}
		if d, ok := v.String("displayName"); ok {
			a.DisplayName = &d
		}
		for _, t := range objects(array(v, "targets")) {
			a.Targets = append(a.Targets, contracts.AliasTarget{TargetModelID: field(t, "target_model_id"), Rules: object(t, "rules")})
		}
		input.Aliases = append(input.Aliases, a)
	}
	c.Check(MergeAliasesIntoModels(input), nil)
}

type textDigest struct{ want obj }

func decodeTextDigest(_ *testvec.Decoder, marker obj) (any, error) {
	return textDigest{object(marker, "$digest")}, nil
}

func (d textDigest) Match(got any) string {
	text, ok := got.(string)
	if !ok || int64(jsonx.UTF16Len(text)) != number(d.want, "utf16Length") || !strings.HasPrefix(text, field(d.want, "head")) {
		return "text length or head mismatch"
	}
	digest := testvec.Digest{Length: number(d.want, "byteLength"), SHA256: field(d.want, "sha256")}
	return digest.Match([]byte(text))
}
