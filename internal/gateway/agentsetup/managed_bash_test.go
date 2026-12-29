//go:build integration

package agentsetup

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runManagedBash(t *testing.T, agent, body string, status int, commands ...string) (string, string) {
	t.Helper()
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	must(t, os.Mkdir(bin, 0700))
	for _, name := range commands {
		path, err := exec.LookPath(name)
		must(t, err)
		must(t, os.Symlink(path, filepath.Join(bin, name)))
	}
	definitions, _, ok := strings.Cut(agent, "\nmain '")
	if !ok {
		t.Fatal("missing agent entry point")
	}
	cmd := exec.CommandContext(t.Context(), "bash", "--noprofile", "--norc", "-s")
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "PATH=" + bin, "LC_ALL=C", "AGENT_SETUP_TEST_NO_JQ_DOWNLOAD=1"}
	cmd.Stdin = strings.NewReader(SetupBashCommon + "\n" + definitions + "\n" + body)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != status {
		t.Fatalf("want status %d, got %v\nstdout %s\nstderr %s", status, err, &stdout, &stderr)
	}
	for _, secret := range []string{"synthetic-new-secret", "synthetic-old-secret"} {
		if strings.Contains(stdout.String()+stderr.String(), secret) {
			t.Error("credential in installer output")
		}
	}
	return filepath.Join(home, "agent"), stderr.String()
}

const managedBashPi = `
set -e
PI_CODING_AGENT_DIR="$HOME/agent"
SETUP_ENDPOINT=https://gateway.invalid/
SETUP_EXTENSION_PATH=/extension
SETUP_PI_PROVIDER=floway
SETUP_API_KEY=synthetic-new-secret
SETUP_API_KEY_NAME=fixture
pi_resolve_agent_dir
mkdir -p "$PI_AGENT_DIR/extensions"
printf '%s' '{"key":"synthetic-old-secret"}' > "$PI_AUTH_PATH"
printf '%s' '{"model":"old"}' > "$PI_SETTINGS_PATH"
pi_check_node() { :; }
pi_ensure_installed() { :; }
pi_write_version() { :; }
curl() { printf '%s\n' '// Managed by Floway Agent Setup.' > "$PI_EXTENSION_STAGE"; }
pi_stage_auth() {
  PI_AUTH_STAGE="$PI_AUTH_PATH.floway-stage.$$"
  printf '{"key":"%s"}' "$SETUP_API_KEY" > "$PI_AUTH_STAGE"
}
pi_stage_settings() {
  PI_SETTINGS_STAGE="$PI_SETTINGS_PATH.floway-stage.$$"
  printf '%s' '{"model":"new"}' > "$PI_SETTINGS_STAGE"
}
set +e
`

func TestManagedBashPiTransaction(t *testing.T) {
	for _, tc := range []struct {
		name, inject, diagnostic string
		committed                bool
	}{
		{"replace last file", `
mv() {
  if [ "$1" = "$PI_SETTINGS_PATH.floway-stage.$$" ]; then return 1; fi
  command mv "$@"
}`, "Failed to apply Pi changes; rolling back configuration.", false},
		{"cleanup after commit", `
rm() {
  if [ "$2" = "$PI_AUTH_BACKUP" ]; then return 1; fi
  command rm "$@"
}`, "could not remove credential backup", true},
		{"malformed connections", `
printf '%s' '{"connections":[{"key":"synthetic-old-secret"}' > "$PI_CONNECTIONS_PATH"
`, "could not update the Floway connection configuration", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, log := runManagedBash(t, SetupBashPi, managedBashPi+tc.inject+"\nmain Pi\n", 1,
				"mkdir", "mktemp", "chmod", "date", "cp", "mv", "rm", "jq")
			if !strings.Contains(log, tc.diagnostic) {
				t.Fatalf("stderr %q", log)
			}
			files := map[string]string{"settings.json": `{"model":"old"}`, "auth.json": `{"key":"synthetic-old-secret"}`}
			if tc.name == "malformed connections" {
				files["floway.json"] = `{"connections":[{"key":"synthetic-old-secret"}`
				if strings.Contains(log, "jq:") {
					t.Errorf("raw parser diagnostic %q", log)
				}
			}
			if tc.committed {
				backup := strings.TrimPrefix(strings.TrimSpace(log), "Error: could not remove credential backup ")
				if !strings.HasPrefix(backup, filepath.Join(dir, "auth.json.floway-backup.")) {
					t.Fatalf("backup diagnostic %q", log)
				}
				files[filepath.Base(backup)] = files["auth.json"]
				files["auth.json"] = `{"key":"synthetic-new-secret"}`
				files["settings.json"] = `{"model":"new"}`
				files["extensions/floway.js"] = "// Managed by Floway Agent Setup.\n"
				files["floway.json"] = `{"connections":[{"provider":"floway","endpoint":"https://gateway.invalid"}]}`
			}
			for _, sub := range []string{"", "extensions"} {
				entries, err := os.ReadDir(filepath.Join(dir, sub))
				must(t, err)
				for _, entry := range entries {
					if entry.IsDir() {
						continue
					}
					name := filepath.Join(sub, entry.Name())
					path := filepath.Join(dir, name)
					data, err := os.ReadFile(path)
					must(t, err)
					if tc.committed && name == "floway.json" {
						info, err := entry.Info()
						must(t, err)
						if info.Mode().Perm() != 0600 {
							t.Errorf("connections mode %v", info.Mode())
						}
						var compact bytes.Buffer
						must(t, json.Compact(&compact, data))
						data = compact.Bytes()
					}
					if want, ok := files[name]; !ok || string(data) != want {
						t.Errorf("unexpected %s contents %q", name, data)
					}
					delete(files, name)
				}
			}
			if len(files) != 0 {
				t.Errorf("missing files %v", files)
			}
		})
	}
}

func TestManagedBashOMPVersion(t *testing.T) {
	for _, tc := range []struct {
		version string
		status  int
	}{
		{"18.7.99", 1}, {"18.8.3", 1}, {"omp/18.8.4-rc.1", 1}, {"18.8.4", 0},
		{"18.8.4+build.2", 0}, {"18.8.5-beta", 0}, {"18.10.0", 0}, {"19.0.0-alpha", 0},
	} {
		t.Run(tc.version, func(t *testing.T) {
			_, log := runManagedBash(t, SetupBashOmp, `
SETUP_TMPDIR="$HOME"
printf '%s\n' '`+tc.version+`' > "$SETUP_TMPDIR/omp-version.out"
omp_version_is_supported
`, tc.status, "awk")
			if log != "" {
				t.Errorf("stderr %q", log)
			}
		})
	}
}

func TestManagedBashRestoreFailure(t *testing.T) {
	dir, log := runManagedBash(t, SetupBashPi, managedBashPi+`
mv() {
  if [ "$2" = "$PI_SETTINGS_PATH" ]; then return 1; fi
  command mv "$@"
}
main Pi
`, 1, "mkdir", "mktemp", "chmod", "date", "cp", "mv", "rm", "jq")
	entries, err := os.ReadDir(dir)
	must(t, err)
	var backup string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "settings.json.floway-backup.") {
			backup = filepath.Join(dir, entry.Name())
		}
	}
	if backup == "" || !strings.Contains(log, "your original settings file is preserved at "+backup+" — restore it by hand.") {
		t.Fatalf("missing recovery instructions for %q in %q", backup, log)
	}
	settings, err := os.ReadFile(backup)
	must(t, err)
	if string(settings) != `{"model":"old"}` {
		t.Errorf("backup contents %q", settings)
	}
	auth, err := os.ReadFile(filepath.Join(dir, "auth.json"))
	must(t, err)
	if string(auth) != `{"key":"synthetic-old-secret"}` {
		t.Error("credential was not restored after settings restore failed")
	}
}
