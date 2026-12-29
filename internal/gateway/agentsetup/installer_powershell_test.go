//go:build integration

package agentsetup

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup/shared"
)

const psHarness = `
$ErrorActionPreference = 'Stop'
if ($HOME -cne $env:HOME) { throw 'unexpected HOME' }
$SetupEndpoint = 'https://gateway.invalid'
function Invoke-WebRequest {
  param($Uri, [switch]$UseBasicParsing, $TimeoutSec)
  if ($Uri -cne "$SetupEndpoint/setup/$env:CLIENT.js") { throw "unexpected URL $Uri" }
  @{ Content = "// Managed by Floway Agent Setup." + [char]10 + "// $env:REVISION" }
}
# Keep absolute Homebrew candidates outside discovery even on developer machines.
function Test-Path {
  param($LiteralPath, $PathType = 'Any')
  if ($LiteralPath -match '^/(opt/homebrew|usr/local)/') { return $false }
  Microsoft.PowerShell.Management\Test-Path -LiteralPath $LiteralPath -PathType $PathType
}
if ($env:REVISION -eq 'broken') {
  function Move-Item {
    param($LiteralPath, $Destination, [switch]$Force)
    Microsoft.PowerShell.Management\Move-Item -LiteralPath $LiteralPath -Destination $Destination -Force:$Force
    if ($LiteralPath -like '*.floway-stage.*' -and $Destination.EndsWith('/settings.json')) {
      throw 'injected settings write failure'
    }
  }
}
`

const psCLI = `#!/bin/sh
set -eu
test -z "${SETUP_API_KEY-}"
echo "$*" >> "$HOME/calls"
case "$CLIENT:$*" in
  claude:--version|codex:--version) echo 1.0.0 ;;
  "codex:app-server --listen stdio://")
    IFS= read -r init
    case "$init" in *'"method":"initialize"'*) ;; *) exit 2 ;; esac
    echo '{"id":1,"result":{}}'
    IFS= read -r ready
    test "$ready" = '{"jsonrpc":"2.0","method":"initialized"}'
    IFS= read -r batch
    printf '%s\n' "$batch" > "$HOME/request"
    if test "$REVISION" = broken; then
      echo partial > "$HOME/.codex/config.toml"
      echo '{"id":2,"error":{"message":"failure"}}'
    else
      echo '{"id":2,"result":{"status":"ok","filePath":"config.toml"}}'
    fi ;;
  pi:--version) if test -f upgraded; then echo 1.1.0; else echo 1.1.0-beta; fi ;;
  "pi:update --help") echo --self ;;
  omp:--version) if test -f upgraded; then echo omp/18.8.4; else echo omp/18.8.3; fi ;;
  "pi:update --self"|omp:update) echo updated >> upgraded ;;
  "omp:models --no-extensions -e "*)
    test -s "$4"
    printf '{"agentDir":"%s/agent","pluginsDir":"%s/plugins"}' "$HOME" "$HOME" > "$FLOWAY_SETUP_PATHS_FILE" ;;
  "omp:plugin link $HOME/plugins/floway")
    if test "$REVISION" = broken; then exit 23; fi
    /bin/mkdir -p plugins/node_modules/@floway-dev
    test -L plugins/node_modules/@floway-dev/omp || /bin/ln -s "$3" plugins/node_modules/@floway-dev/omp ;;
  *) exit 3 ;;
esac
`

type psFixture struct {
	t                 *testing.T
	home, agent, pwsh string
}

func newPSFixture(t *testing.T, agent string) *psFixture {
	if runtime.GOOS == "windows" {
		t.Skip("CLI fixtures require POSIX sh")
	}
	pwsh, err := exec.LookPath("pwsh")
	must(t, err)
	f := &psFixture{t, t.TempDir(), agent, pwsh}
	must(t, os.Mkdir(f.path("bin"), 0700))
	chmod, err := exec.LookPath("chmod")
	must(t, err)
	must(t, os.Symlink(chmod, f.path("bin/chmod")))
	if agent == "pi" {
		node, err := exec.LookPath("node")
		must(t, err)
		must(t, os.Symlink(node, f.path("bin/node")))
	}
	if agent == "claude" || agent == "codex" {
		f.write("cli", psCLI, 0700)
		f.write("install", `#!/bin/sh
set -eu
test -z "${SETUP_API_KEY-}"
if test "$CLIENT" = codex; then test "$CODEX_NON_INTERACTIVE" = true; fi
/bin/mv "$HOME/cli" "$HOME/bin/$CLIENT"
`, 0700)
	} else {
		f.write("bin/"+agent, psCLI, 0700)
	}
	return f
}

func (f *psFixture) path(name string) string { return filepath.Join(f.home, name) }

func (f *psFixture) write(name, content string, mode os.FileMode) {
	f.t.Helper()
	must(f.t, os.MkdirAll(filepath.Dir(f.path(name)), 0700))
	must(f.t, os.WriteFile(f.path(name), []byte(content), mode))
}

func (f *psFixture) read(name string) string {
	f.t.Helper()
	b, err := os.ReadFile(f.path(name))
	must(f.t, err)
	return string(b)
}

func (f *psFixture) check(name, want string) {
	f.t.Helper()
	if got := f.read(name); got != want {
		f.t.Fatalf("%s = %q, want %q", name, got, want)
	}
}

func (f *psFixture) checkPrivate(name string) {
	f.t.Helper()
	info, err := os.Stat(f.path(name))
	must(f.t, err)
	if info.Mode().Perm() != 0600 {
		f.t.Fatalf("%s permissions: %o", name, info.Mode().Perm())
	}
}

func (f *psFixture) run(revision, failure string) {
	f.t.Helper()
	config := shared.DefaultAgentSetupConfiguration("fixture")
	section := f.agent
	if section == "claude" {
		section = "claudeCode"
	}
	client, _ := config.Object(section)
	client.Set("model", "model-"+revision)
	prefix, err := RenderPowerShellPrefix(RenderPrefixInput{Agent: f.agent, APIKey: "synthetic-" + revision, APIKeyName: "fixture", Configuration: config, ExtensionPath: "/setup/" + f.agent + ".js"})
	must(f.t, err)
	f.write("setup.ps1", psHarness+prefix+SetupScriptBodies[f.agent]["ps1"]+"\nexit $global:LASTEXITCODE\n", 0600)
	cmd := exec.CommandContext(f.t.Context(), f.pwsh, "-NoLogo", "-NoProfile", "-NonInteractive", "-File", f.path("setup.ps1"))
	cmd.Dir = f.home
	cmd.Env = []string{"HOME=" + f.home, "TMPDIR=" + f.home, "PATH=" + f.path("bin"), "CLIENT=" + f.agent, "REVISION=" + revision,
		"SETUP_API_KEY=ambient-fixture", "NO_COLOR=1", "POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off",
		"AGENT_SETUP_TEST_INSTALL_" + strings.ToUpper(f.agent) + "_SCRIPT=" + f.path("install")}
	output, err := cmd.CombinedOutput()
	out := string(output)
	if strings.Contains(out, "synthetic-") {
		f.t.Fatal("installer exposed a synthetic key")
	}
	if failure == "" {
		if err != nil || !strings.Contains(out, "Completed Agent Setup") {
			f.t.Fatalf("%s: %v\n%s", revision, err, out)
		}
	} else if err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 || !strings.Contains(out, failure) {
		f.t.Fatalf("expected %q: %v\n%s", failure, err, out)
	}
}

func (f *psFixture) rollback(failure string, files ...string) {
	f.t.Helper()
	before := map[string]string{}
	for _, name := range files {
		before[name] = f.read(name)
	}
	f.run("broken", failure)
	for name, want := range before {
		f.check(name, want)
	}
}

func TestInstallerPowerShellClaude(t *testing.T) {
	f := newPSFixture(t, "claude")
	const name = ".claude/settings.json"
	f.write(name, `{"theme":"dark","env":{"KEEP":"yes","ANTHROPIC_DEFAULT_OPUS_MODEL":"old"}}`, 0600)
	for _, rev := range []string{"first", "second"} {
		before := f.read(name)
		f.run(rev, "")
		f.checkPrivate(name)
		var doc struct {
			Theme string
			Env   map[string]string
		}
		must(t, json.Unmarshal([]byte(f.read(name)), &doc))
		if doc.Theme != "dark" || doc.Env["KEEP"] != "yes" || doc.Env["ANTHROPIC_AUTH_TOKEN"] != "synthetic-"+rev || doc.Env["ANTHROPIC_MODEL"] != "model-"+rev || doc.Env["ANTHROPIC_BASE_URL"] != "https://gateway.invalid" {
			t.Fatalf("settings: %+v", doc)
		}
		if _, exists := doc.Env["ANTHROPIC_DEFAULT_OPUS_MODEL"]; exists {
			t.Fatal("stale model")
		}
		backups, err := filepath.Glob(f.path(name + ".floway-backup.*"))
		must(t, err)
		if len(backups) != 1 {
			t.Fatalf("backups: %v", backups)
		}
		b, err := os.ReadFile(backups[0])
		must(t, err)
		if string(b) != before {
			t.Fatal("backup differs from previous settings")
		}
	}
	f.rollback("injected settings write failure", name)
}

func TestInstallerPowerShellCodex(t *testing.T) {
	f := newPSFixture(t, "codex")
	const config = ".codex/config.toml"
	const auth = ".codex/auth.json"
	const token = ".codex/floway-token"
	f.write(config, "theme = \"dark\"\n", 0600)
	f.write(auth, `{"account":"fixture"}`, 0600)
	for _, rev := range []string{"first", "second"} {
		f.run(rev, "")
		f.checkPrivate(token)
		f.check(token, "synthetic-"+rev)
		f.check(auth, `{"account":"fixture"}`)
		f.check(config, "theme = \"dark\"\n")
		var req struct {
			Method string
			Params struct {
				Edits []struct {
					KeyPath string
					Value   any
				}
			}
		}
		raw := f.read("request")
		must(t, json.Unmarshal([]byte(raw), &req))
		edits := map[string]any{}
		for _, edit := range req.Params.Edits {
			edits[edit.KeyPath] = edit.Value
		}
		if req.Method != "config/batchWrite" || edits["model"] != "model-"+rev || edits["model_provider"] != "floway" || edits["model_providers.floway.base_url"] != "https://gateway.invalid/azure-api.codex" || !strings.Contains(raw, "floway-token") || strings.Contains(raw, "synthetic-") {
			t.Fatalf("batch: %s", raw)
		}
	}
	f.rollback("app-server reported an error", config, token, auth)
}

type psConnection struct{ Provider, Endpoint, APIKey string }

func TestInstallerPowerShellPi(t *testing.T) {
	f := newPSFixture(t, "pi")
	const settings = ".pi/agent/settings.json"
	const auth = ".pi/agent/auth.json"
	const connections = ".pi/agent/floway.json"
	const extension = ".pi/agent/extensions/floway.js"
	f.write(settings, "{\n // keep comment\n \"theme\": \"dark\",\n}\n", 0600)
	f.write(auth, `{"other":{"type":"api_key","key":"keep"}}`, 0600)
	f.write(connections, `{"connections":[{"provider":"other","endpoint":"https://other.invalid"}]}`, 0600)
	for _, rev := range []string{"first", "second"} {
		f.run(rev, "")
		f.check(extension, "// Managed by Floway Agent Setup.\n// "+rev)
		f.checkPrivate(auth)
		var credentials map[string]struct{ Type, Key string }
		must(t, json.Unmarshal([]byte(f.read(auth)), &credentials))
		if credentials["other"].Key != "keep" || credentials["floway"].Type != "api_key" || credentials["floway"].Key != "synthetic-"+rev {
			t.Fatalf("auth: %+v", credentials)
		}
		var doc struct{ Connections []psConnection }
		must(t, json.Unmarshal([]byte(f.read(connections)), &doc))
		if len(doc.Connections) != 2 || doc.Connections[0] != (psConnection{"other", "https://other.invalid", ""}) || doc.Connections[1] != (psConnection{"floway", "https://gateway.invalid", ""}) {
			t.Fatalf("connections: %+v", doc)
		}
		s := f.read(settings)
		for _, part := range []string{"// keep comment", `"theme": "dark"`, `"defaultProvider": "floway"`, `"defaultModel": "model-` + rev + `"`} {
			if !strings.Contains(s, part) {
				t.Fatalf("missing %q in %s", part, s)
			}
		}
	}
	f.rollback("injected settings write failure", settings, auth, connections, extension)
	f.check("upgraded", "updated\n")
	if calls := f.read("calls"); !strings.HasPrefix(calls, "--version\nupdate --help\nupdate --self\n--version\n") {
		t.Fatalf("Pi upgrade calls: %s", calls)
	}
}

func TestInstallerPowerShellOMP(t *testing.T) {
	f := newPSFixture(t, "omp")
	const lock = "plugins/omp-plugins.lock.json"
	const config = "agent/config.yaml"
	const extension = "plugins/floway/index.js"
	const manifest = "plugins/floway/package.json"
	const link = "plugins/node_modules/@floway-dev/omp"
	f.write(lock, `{"settings":{"@floway-dev/omp":{"connections":[{"provider":"other","endpoint":"https://other.invalid","apiKey":"keep"}]}}}`, 0600)
	f.write(config, "theme: dark\r\nmodelRoles:\r\n  default: old # keep\r\n  fast: local", 0600)
	for _, rev := range []string{"first", "second"} {
		f.run(rev, "")
		f.check(extension, "// Managed by Floway Agent Setup.\n// "+rev)
		f.checkPrivate(lock)
		f.check(config, "theme: dark\r\nmodelRoles:\r\n  default: \"floway/model-"+rev+"\" # keep\r\n  fast: local")
		var doc struct {
			Settings map[string]struct{ Connections []psConnection }
		}
		must(t, json.Unmarshal([]byte(f.read(lock)), &doc))
		got := doc.Settings["@floway-dev/omp"].Connections
		if len(got) != 2 || got[0] != (psConnection{"other", "https://other.invalid", "keep"}) || got[1] != (psConnection{"floway", "https://gateway.invalid", "synthetic-" + rev}) {
			t.Fatalf("connections: %+v", got)
		}
		var pkg struct{ Name string }
		must(t, json.Unmarshal([]byte(f.read(manifest)), &pkg))
		if pkg.Name != "@floway-dev/omp" {
			t.Fatalf("plugin: %+v", pkg)
		}
	}
	f.rollback("exited with status 23", config, extension, lock, manifest)
	target, err := os.Readlink(f.path(link))
	must(t, err)
	if target != f.path("plugins/floway") {
		t.Fatalf("plugin link: %s", target)
	}
	f.check("upgraded", "updated\n")
	if calls := f.read("calls"); !strings.HasPrefix(calls, "--version\nupdate\n--version\n") {
		t.Fatalf("OMP upgrade calls: %s", calls)
	}
}
