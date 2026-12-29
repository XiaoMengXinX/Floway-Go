package server

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"

	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestListenOptions(t *testing.T) {
	for _, tc := range []struct{ port, host, location, address, wantLocation string }{
		{"8788", "127.0.0.1", "LOCAL", "127.0.0.1:8788", "LOCAL"},
		{"0x10", "", " straße ", ":16", " STRASSE "},
		{"", "::1", "", "[::1]:0", "LOCAL"},
		{"1e3", "0.0.0.0", "us", "0.0.0.0:1000", "US"},
	} {
		env := map[string]string{"PORT": tc.port, "HOST": tc.host, "RUNTIME_LOCATION": tc.location}
		platform.InitEnv(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
		opts, err := readListenOptions()
		if err != nil {
			t.Fatal(err)
		}
		addr, err := opts.address()
		if err != nil || addr != tc.address || opts.location != tc.wantLocation {
			t.Errorf("%q: %s, %s, %v", tc.port, addr, opts.location, err)
		}
	}
}

func TestStartupDiagnostics(t *testing.T) {
	testvec.RunFile(t, "testdata/vectors/startup.json", testvec.Options{}, func(c *testvec.Case) {
		env, _ := c.Raw.Object("env")
		platform.InitEnv(func(key string) (string, bool) {
			if v, ok := env.String(key); ok {
				return v, true
			}
			if key == "ADMIN_KEY" && !env.Has(key) {
				return "test-admin", true
			}
			return "", false
		})
		opts, err := readListenOptions()
		name, _ := c.Raw.String("name")
		if err == nil {
			switch name {
			case "PORT in use":
				opts.port = 8123
				err = listenError(opts, syscall.EADDRINUSE)
			case "HOST not local":
				err = listenError(opts, syscall.EADDRNOTAVAIL)
			case "HOST unresolvable":
				err = listenError(opts, &net.DNSError{IsNotFound: true})
			default:
				_, err = opts.address()
			}
		}
		lines, _ := c.Raw.Array("stderrFirstLines")
		if strings.HasPrefix(name, "database ") || strings.HasPrefix(name, "files ") {
			root := c.TempDir()
			junk := filepath.Join(root, "junk.db")
			if err := os.WriteFile(junk, []byte("invalid database fixture"), 0600); err != nil {
				c.Fatal(err)
			}
			repl := strings.NewReplacer("$DIR", root, "$JUNK", junk, "<scripts>/lib.mjs", junk)
			if path, ok := env.String("FLOWAY_FILES_DIR"); ok {
				_, err = NewFsFileStore(repl.Replace(path))
			} else {
				path, _ := env.String("FLOWAY_DB_PATH")
				db, openErr := sqldb.Open(repl.Replace(path))
				err = openErr
				if err == nil {
					defer db.Close()
					err = migrations.Apply(c.Context(), db, fstest.MapFS{})
				}
			}
			if lines.Len() != 0 {
				want := repl.Replace(lines.At(0).(string))
				if err == nil {
					c.Errorf("got nil error, want %s", want)
					return
				}
				first, _, _ := strings.Cut(startupError(err).Error(), "\n")
				if first != want {
					c.Errorf("got %v, want %s", startupError(err), want)
				}
				return
			}
		}
		if lines.Len() == 0 {
			if err != nil {
				c.Fatal(err)
			}
			return
		}
		want := strings.ReplaceAll(lines.At(0).(string), "<busy port>", "8123")
		if err == nil || err.Error() != want {
			c.Errorf("got %v, want %s", err, want)
		}
	})
}

func TestNodeTempDir(t *testing.T) {
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"TMPDIR": "/x/t/", "TMP": "/y"}, "/x/t"},
		{map[string]string{"TMPDIR": "", "TMP": "/x/alt"}, "/x/alt"},
		{map[string]string{"TEMP": "/x/temp/"}, "/x/temp"},
		{map[string]string{"TEMPDIR": "/x/tempdir"}, "/tmp"},
		{map[string]string{}, "/tmp"},
	} {
		platform.InitEnv(func(key string) (string, bool) { v, ok := tc.env[key]; return v, ok })
		if got := nodeTempDir(); got != tc.want {
			t.Errorf("%v: got %q, want %q", tc.env, got, tc.want)
		}
	}
}

func TestStartupSQLiteError(t *testing.T) {
	err := startupError(&sqldb.Error{Code: 14, Message: "unable to open database file"})
	want := "Error: unable to open database file\n  code: 'ERR_SQLITE_ERROR',\n  errcode: 14,"
	if err.Error() != want {
		t.Fatalf("got %q, want %q", err.Error(), want)
	}
}

func TestCleanupPluginCache(t *testing.T) {
	root := filepath.Join(t.TempDir(), "floway-plugins-fixture")
	if err := os.MkdirAll(filepath.Join(root, "p"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "p", "index.mjs"), []byte("export default {}"), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := cleanupPluginCache(root); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(root); !os.IsNotExist(err) {
			t.Fatalf("cache stat: %v", err)
		}
	}
}
