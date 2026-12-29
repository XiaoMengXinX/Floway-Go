package server

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/text/encoding/charmap"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/app"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

const (
	wireModifiedMS = 1700000000000
	wireRobots     = "User-agent: *\nDisallow: /\n"
	// The SDK ETag hashes the file, including its indentation and final LF.
	wireSDKMeta = `{
  "version": "0.0.0-4ae8297f",
  "commit": "4ae8297f637f0e34cde7678f79f66a85b7f7b80b",
  "sha256": "e2cbc8ee9574d86cad8bd197cd767e15a490b96daab4ea5967d5bd70dad06be8",
  "filename": "floway-plugin-sdk-4ae8297f-e2cbc8ee.tgz",
  "hostContractEpoch": 1,
  "generatedAt": "2026-12-27T18:38:51.777Z",
  "sizeBytes": 284000
}
`
)

func routesWireServer(t *testing.T, index string) *HTTPServer {
	t.Helper()
	if _, set := os.LookupEnv("NO_COLOR"); set {
		t.Setenv("NO_COLOR", "")
		if err := os.Unsetenv("NO_COLOR"); err != nil {
			t.Fatal(err)
		}
	}
	platform.InitEnv(nodeObj("ADMIN_KEY", "test-admin").String)
	t.Cleanup(func() { platform.InitEnv(nodeObj().String) })
	platform.InitRuntimeKind(platform.RuntimeNode)

	root := t.TempDir()
	sdkDir := filepath.Join(root, "api/plugins/sdk")
	writeStaticAsset(t, filepath.Join(root, "index.html"), []byte(index), wireModifiedMS)
	writeStaticAsset(t, filepath.Join(root, "robots.txt"), []byte(wireRobots), wireModifiedMS)
	writeStaticAsset(t, filepath.Join(sdkDir, "meta.json"), []byte(wireSDKMeta), wireModifiedMS)
	sdk, err := NewNodePluginSDKAssetStore(sdkDir)
	if err != nil {
		t.Fatal(err)
	}

	conn, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := migrations.Apply(t.Context(), conn, migrations.Files); err != nil {
		t.Fatal(err)
	}
	db := repo.New(conn, repo.Options{})
	bindings := &gwruntime.Bindings{Repo: db, PluginSDKAssets: sdk}
	rs := gwruntime.Resolvers{
		Bindings:   func(*http.Request) *gwruntime.Bindings { return bindings },
		Background: func(*http.Request) platform.BackgroundScheduler { return func(work func()) { go work() } },
		Upgrade:    UpgradeNodeWebSocket,
	}
	a, err := app.CreateApp(app.Options{Repo: db, Resolvers: rs})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	handler, err := NewNodeFetchHandler(a, root)
	if err != nil {
		t.Fatal(err)
	}
	return NewHTTPServer(func(w http.ResponseWriter, r *http.Request) error {
		handler.ServeHTTP(w, r)
		return nil
	}, "127.0.0.1")
}

var wireElapsed = regexp.MustCompile(` [0-9,]+m?s\n`)

// CreateApp uses the process stdout for request logs. Capture one serial
// request at a time and restore stdout before reporting any differences.
func routesWireExchange(t *testing.T, server *HTTPServer, request string) (httpTrace, string) {
	t.Helper()
	logs, dst, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer logs.Close()
	var trace httpTrace
	synctest.Test(t, func(t *testing.T) {
		previous := os.Stdout
		os.Stdout = dst
		defer func() {
			os.Stdout = previous
			if err := dst.Close(); err != nil {
				t.Error(err)
			}
		}()

		a, in := net.Pipe()
		b, out := net.Pipe()
		defer out.Close()
		var raw bytes.Buffer
		done := make(chan struct{})
		go func() {
			defer close(done)
			server.ServeConn(halfPipe{a, b})
		}()
		go io.Copy(&raw, out)
		sendFrame(in, out, request)
		select {
		case <-done:
			trace.closed = true
		case <-time.After(150 * time.Millisecond):
		}
		in.Close()
		<-done
		synctest.Wait()
		response, err := charmap.ISO8859_1.NewDecoder().String(raw.String())
		if err != nil {
			t.Fatal(err)
		}
		trace.response = responseDate.ReplaceAllString(response, "Date: <date>")
	})
	data, err := io.ReadAll(logs)
	if err != nil {
		t.Fatal(err)
	}
	return trace, wireElapsed.ReplaceAllString(string(data), " <elapsed>\n")
}

func TestRoutesWire(t *testing.T) {
	index := "<!doctype html><title>Dashboard</title>" + strings.Repeat(" ", minCompressBytes)
	server := routesWireServer(t, index)
	modified := time.UnixMilli(wireModifiedMS).UTC().Format(http.TimeFormat)
	nodeVectors(t, "routesWire", func(c *testvec.Case) {
		request := nodeStr(c.Raw, "request")
		trace, stdout := routesWireExchange(c.TB.(*testing.T), server, request)
		asset := index
		if strings.HasPrefix(request, "GET /robots.txt ") {
			asset = wireRobots
		}
		want := strings.NewReplacer(
			"<index.html>", index,
			"<length>", strconv.Itoa(len(index)),
			"<etag>", etagFor(int64(len(asset)), wireModifiedMS, ""),
			"last-modified: <date>", "last-modified: "+modified,
		).Replace(nodeStr(c.Raw, "response"))
		c.Diff("response", want, trace.response)
		c.Diff("closed", c.Field("closed"), trace.closed)
		c.Diff("stdout", c.Field("stdout"), stdout)
	})
}
