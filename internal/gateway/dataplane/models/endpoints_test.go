package models

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

const catalogData = "../../catalog/testdata/"

func listingDB(t *testing.T) *sql.DB {
	db, err := sqldb.Open(":memory:")
	check(t, err)
	t.Cleanup(func() { db.Close() })
	check(t, migrations.Apply(t.Context(), db, migrations.Files))
	raw, err := os.ReadFile(catalogData + "catalog-setup.json")
	check(t, err)
	for _, v := range array(fixture(string(raw)), "rows").All() {
		table := v.(*jsonx.Array)
		for _, v := range table.At(1).(*jsonx.Array).All() {
			row := v.(*jsonx.Object)
			var args []any
			for _, value := range row.All() {
				if n, ok := value.(jsonx.Number); ok {
					value = n.Float64()
				}
				args = append(args, value)
			}
			_, err := db.Exec("INSERT INTO "+table.At(0).(string)+" ("+strings.Join(row.Keys(), ",")+") VALUES (?"+strings.Repeat(",?", len(args)-1)+")", args...)
			check(t, err)
		}
	}
	return db
}

type failingAliases struct {
	*repo.ModelAliasStore
	message string
}

func (f failingAliases) List(context.Context) ([]*contracts.ModelAlias, error) {
	return nil, errors.New(f.message)
}

func foldListing(v jsonx.Value) jsonx.Value {
	switch v := v.(type) {
	case *jsonx.Object:
		for k, value := range v.All() {
			if k == "stack" {
				v.Set(k, "<stack>")
			} else {
				v.Set(k, foldListing(value))
			}
		}
	case *jsonx.Array:
		for i, value := range v.All() {
			v.Set(i, foldListing(value))
		}
	case string:
		if n := jsonx.UTF16Len(v); n > 200 {
			digest := jsonx.NewObject(jsonx.M("length", jsonx.Int(int64(n))), jsonx.M("sha256", fmt.Sprintf("%x", sha256.Sum256([]byte(v)))), jsonx.M("head", jsonx.Slice(v, 0, 60)))
			return jsonx.NewObject(jsonx.M("$longText", digest))
		}
	}
	return v
}

func listingFetch(c *testvec.Case, trace *jsonx.Array) httpx.Fetcher {
	return func(ctx context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
		method := init.Method
		if method == "" {
			method = "GET"
		}
		headers := jsonx.NewArray()
		for _, v := range init.Headers {
			headers.Append(jsonx.NewArray(v.Name, v.Value))
		}
		trace.Append(jsonx.NewArray("http", jsonx.NewObject(jsonx.M("url", url), jsonx.M("method", method), jsonx.M("headers", headers))))
		for _, v := range array(c.Raw, "http").All() {
			mock := v.(*jsonx.Object)
			if text(mock, "url") != url {
				continue
			}
			if msg, ok := mock.String("error"); ok {
				return nil, errors.New(msg)
			}
			return &httpx.Response{Status: int(number(mock, "status", 200)), Headers: new(httpx.Headers), Body: io.NopCloser(strings.NewReader(text(mock, "body")))}, nil
		}
		return nil, errors.New("unexpected fetch")
	}
}

// These cases share a version cache. Call the handlers with synthetic auth
// and a recording fetcher, in the order of the catalog fixture.
func TestListingEndpoints(t *testing.T) {
	db := listingDB(t)
	storage := repo.New(db, repo.Options{})
	testvec.RunFile(t, catalogData+"vectors/scenario-modelListingEndpoints.json", testvec.Options{}, func(c *testvec.Case) {
		if statements := array(c.Raw, "sql"); statements != nil {
			_, err := db.Exec("SAVEPOINT fixture")
			check(c, err)
			defer func() { _, err := db.Exec("ROLLBACK TO fixture; RELEASE fixture"); check(c, err) }()
			for _, stmt := range statements.All() {
				_, err := db.Exec(stmt.(string))
				check(c, err)
			}
		}
		reader := catalog.NewReader(storage)
		if msg, ok := object(c.Raw, "faults").String("modelAliases.list"); ok {
			reader.Aliases = failingAliases{storage.ModelAliases, msg}
		}
		arg := testvec.Arg[*jsonx.Object](c, 0)
		settings := contracts.ResolveClientSettings(nil, nil, nil)
		auth := gwruntime.AuthVars{User: &repo.User{ID: 2}, APIKey: &repo.APIKey{}, ClientSettings: &settings}
		if text(arg, "key") == "raw-k3" {
			auth.User.ID = 3
			auth.APIKey.UpstreamIDs = []string{"b"}
		}
		req := httptest.NewRequestWithContext(gwruntime.WithAuth(c.Context(), auth), http.MethodGet, "http://gw.test"+text(arg, "path"), nil)
		req.Header.Set("User-Agent", text(arg, "userAgent"))
		w := httptest.NewRecorder()
		trace := jsonx.NewArray()
		platform.InitFetch(listingFetch(c, trace), platform.FetchOptions{})
		handler := ServeModels
		if text(c.Raw, "symbol") == "serveGeminiModelInfo" {
			handler = ServeGeminiModelInfo
		}
		check(c, handler(w, req, reader))
		if want, ok := c.Raw.Get("trace"); ok {
			c.Diff("fetch", want, trace)
		} else if trace.Len() != 0 {
			c.Error("unexpected fetch")
		}
		headers := jsonx.NewArray()
		var keys []string
		for k := range w.Header() {
			if k != "Content-Length" {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			headers.Append(jsonx.NewArray(strings.ToLower(k), w.Header().Get(k)))
		}
		body, err := jsonx.Parse(w.Body.String())
		check(c, err)
		c.Check(jsonx.NewObject(jsonx.M("status", w.Code), jsonx.M("headers", headers), jsonx.M("json", foldListing(body))), nil)
	})
}

func TestCatalogLoadErrorPrecedesInvalidQuery(t *testing.T) {
	for _, ua := range []string{"pi/1", "omp/1"} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://gw.test/v1/models?provider=&endpoint=nope", nil)
		r.Header.Set("User-Agent", ua)
		w := httptest.NewRecorder()
		check(t, ServeModelsWithProvider(w, r, func() (catalog.Reader, error) { return catalog.Reader{}, errors.New("catalog unavailable") }))
		if w.Code != 502 || !strings.Contains(w.Body.String(), "catalog unavailable") {
			t.Fatalf("%s: %d %s", ua, w.Code, w.Body)
		}
	}
}
