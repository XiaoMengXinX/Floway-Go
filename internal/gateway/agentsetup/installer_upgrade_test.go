//go:build integration

package agentsetup

import (
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup/shared"
)

const upgradeCLI = `#!/bin/sh
set -eu
case "$1" in
  --version)
    echo "$*" >> "$HOME/probes"
    if test -f "$HOME/upgraded"; then echo "$CURRENT"; else echo "$INITIAL"; fi ;;
  update)
    echo "$*" >> "$HOME/probes"
    if test "$CLIENT" = omp; then
      test "$*" = update
      command -v omp > "$HOME/launcher"
    elif test "$*" = 'update --help'; then
      if test "$INITIAL" = 0.58.0; then echo update; else echo 'update --self'; fi
      exit 0
    else
      test "$*" = 'update --self'
    fi
    case "$OUTCOME" in
      failed) exit 23 ;;
      stale) exit 0 ;;
      *) echo updated > "$HOME/upgraded" ;;
    esac ;;
  *) exec "$HOME/plugin-cli" "$@" ;;
esac
`

const upgradePS = `
$SetupEndpoint = $env:SETUP_ENDPOINT
function Invoke-WebRequest {
  param($Uri, [switch]$UseBasicParsing, $TimeoutSec)
  if ($Uri -cne $env:EXPECTED_URL) { throw "unexpected URL $Uri" }
  @{ Content = [IO.File]::ReadAllText("$HOME/extension.js") }
}
if ($env:OUTCOME -eq 'cleanup') {
  function Remove-Item {
    [CmdletBinding()]
    param([Parameter(Position=0,ValueFromPipeline)]$LiteralPath, [switch]$Force, [switch]$Recurse)
    process {
      if ($LiteralPath -like '*.floway-backup.*') {
        if (-not [IO.File]::Exists("$HOME/cleanup")) {
          [IO.File]::Copy($env:CONNECTIONS, "$HOME/committed")
        }
        [IO.File]::WriteAllText("$HOME/cleanup", $LiteralPath)
        throw 'injected backup removal failure'
      }
      Microsoft.PowerShell.Management\Remove-Item @PSBoundParameters
    }
  }
}
`

type upgradeFixture struct {
	*psFixture
	initial, current, extension, source, launcher string
}

func newUpgradeFixture(t *testing.T, shell, agent, initial string, bun bool) upgradeFixture {
	var f *psFixture
	if shell == "PowerShell" {
		f = newPSFixture(t, agent)
	} else {
		c := newBashClient(t, agent)
		f = &psFixture{t: t, home: c.home, agent: agent}
		must(t, os.Symlink("/bin/bash", f.path("bin/bash")))
		must(t, os.Remove(f.path("bin/rm")))
		c.write("bin/rm", `#!/bin/bash
if [[ $OUTCOME == cleanup && ${!#} == *.floway-backup.* ]]; then
  if [[ ! -e $HOME/cleanup ]]; then cp "$CONNECTIONS" "$HOME/committed" || exit 2; fi
  printf %s "${!#}" > "$HOME/cleanup"
  echo 'injected backup removal failure' >&2
  exit 23
fi
exec /bin/rm "$@"
`)
	}
	u := upgradeFixture{psFixture: f, initial: initial, launcher: "bin/" + agent}
	if agent == "pi" {
		u.current, u.extension, u.source = "1.1.0", ".pi/agent/extensions/floway.js", SetupNodePiExtension
	} else {
		u.current, u.extension, u.source = "omp/18.8.4", "plugins/floway/index.js", SetupNodeOmpExtension
		f.write("plugin-cli", psCLI, 0700)
	}
	if initial == "" {
		u.initial = u.current
	}
	if bun {
		if f.pwsh != "" {
			must(t, os.Remove(f.path("bin/omp")))
		}
		u.launcher = ".bun/bin/omp"
		f.write(".bun/install/global/node_modules/@oh-my-pi/pi-coding-agent/omp", upgradeCLI, 0700)
		must(t, os.MkdirAll(f.path(".bun/bin"), 0700))
		must(t, os.Symlink("../install/global/node_modules/@oh-my-pi/pi-coding-agent/omp", f.path(u.launcher)))
	} else {
		f.write(u.launcher, upgradeCLI, 0700)
	}
	f.write("extension.js", u.source, 0600)
	f.write("install", `#!/bin/sh
echo installed > "$HOME/upgraded"
`, 0700)
	return u
}

func (u upgradeFixture) runSetup(provider, rev, model, outcome string) {
	t := u.t
	t.Helper()
	config := shared.DefaultAgentSetupConfiguration("fixture")
	options, _ := config.Object(u.agent)
	options.Set("provider", provider)
	options.Set("model", model)
	endpoint := "https://" + rev + ".invalid"
	input := RenderPrefixInput{Agent: u.agent, APIKey: "synthetic-" + rev, APIKeyName: "fixture", Configuration: config, ExtensionPath: "/setup/" + u.agent + ".js"}
	var cmd *exec.Cmd
	if u.pwsh == "" {
		prefix, err := RenderShellPrefix(input)
		must(t, err)
		cmd = exec.CommandContext(t.Context(), "/bin/bash", "--noprofile", "--norc", "-s")
		cmd.Stdin = strings.NewReader(prefix + SetupScriptBodies[u.agent]["sh"])
		cmd.Env = []string{"BASH_ENV=" + u.path("env.sh"), "AGENT_SETUP_TEST_NO_JQ_DOWNLOAD=1"}
	} else {
		prefix, err := RenderPowerShellPrefix(input)
		must(t, err)
		u.write("setup.ps1", psHarness+upgradePS+prefix+SetupScriptBodies[u.agent]["ps1"]+"\nexit $global:LASTEXITCODE\n", 0600)
		cmd = exec.CommandContext(t.Context(), u.pwsh, "-NoLogo", "-NoProfile", "-NonInteractive", "-File", u.path("setup.ps1"))
		cmd.Env = []string{"NO_COLOR=1", "POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off"}
	}
	cmd.Dir = u.home
	cmd.Env = append(cmd.Env, "HOME="+u.home, "TMPDIR="+u.home, "PATH="+u.path("bin"), "CLIENT="+u.agent, "INITIAL="+u.initial, "CURRENT="+u.current, "OUTCOME="+outcome, "REVISION="+rev,
		"SETUP_ENDPOINT="+endpoint, "EXPECTED_URL="+endpoint+input.ExtensionPath, "AGENT_SETUP_TEST_INSTALL_"+strings.ToUpper(u.agent)+"_SCRIPT="+u.path("install"))
	connections := piConnections
	if u.agent == "omp" {
		connections = "plugins/omp-plugins.lock.json"
	}
	cmd.Env = append(cmd.Env, "CONNECTIONS="+u.path(connections))
	output, err := cmd.CombinedOutput()
	out := string(output)
	if strings.Contains(out, "synthetic-") {
		t.Fatal("installer exposed a key")
	}
	if outcome == "" {
		if err != nil || !strings.Contains(out, "Completed Agent Setup") {
			t.Fatalf("%v\n%s", err, out)
		}
	} else {
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() <= 0 {
			t.Fatalf("expected failure: %v\n%s", err, out)
		}
		if outcome == "cleanup" {
			u.check("committed", u.read(connections))
			if !strings.Contains(out, "injected backup removal failure") {
				t.Fatalf("missing cleanup diagnostic: %s", out)
			}
			backup := u.read("cleanup")
			if !strings.Contains(backup, ".floway-backup.") {
				t.Fatal(backup)
			}
			_, err := os.Stat(backup)
			must(t, err)
		} else {
			if outcome == "stale" && !strings.Contains(out, strings.TrimPrefix(u.current, "omp/")) {
				t.Fatalf("missing version diagnostic: %s", out)
			}
			if _, err := os.Lstat(u.path(u.extension)); !os.IsNotExist(err) {
				t.Fatalf("extension after failed upgrade: %v", err)
			}
			return
		}
	}
	u.check(u.extension, u.source)
}

func TestInstallerUpgradeVersions(t *testing.T) {
	for _, shell := range []string{"Bash", "PowerShell"} {
		for _, tc := range []struct{ agent, version, action string }{
			{"pi", "1.0.4", "update"}, {"omp", "omp/17.4.1", "update"}, {"omp", "18.8.3", "bun"},
			{"omp", "18.8.4-canary.1", "update"}, {"omp", "18.8.10-canary.1", "use"},
			{"pi", "1.0.4", "failed"}, {"pi", "1.0.4", "stale"}, {"omp", "18.8.3", "failed"}, {"omp", "18.8.3", "stale"},
			{"pi", "0.58.0", "install"},
		} {
			t.Run(shell+"/"+tc.agent+"/"+strings.TrimPrefix(tc.version, "omp/")+"/"+tc.action, func(t *testing.T) {
				u := newUpgradeFixture(t, shell, tc.agent, tc.version, tc.action == "bun")
				outcome := ""
				if tc.action == "failed" || tc.action == "stale" {
					outcome = tc.action
				}
				u.runSetup("home", "home", "first", outcome)
				probes := "--version\n"
				if tc.action != "use" {
					if tc.agent == "pi" {
						probes += "update --help\n"
						if tc.action == "install" {
							u.check("upgraded", "installed\n")
						} else {
							probes += "update --self\n"
						}
					} else {
						probes += "update\n"
						u.check("launcher", u.path(u.launcher)+"\n")
					}
					if tc.action != "failed" {
						probes += "--version\n"
					}
				}
				u.check("probes", probes)
			})
		}
	}
}

func (u upgradeFixture) checkConnections(model string, want ...psConnection) {
	t := u.t
	t.Helper()
	type connections struct{ Connections []psConnection }
	var got connections
	if u.agent == "pi" {
		u.checkPrivate(".pi/agent/floway.json")
		must(t, json.Unmarshal([]byte(u.read(".pi/agent/floway.json")), &got))
		var auth map[string]struct{ Type, Key string }
		must(t, json.Unmarshal([]byte(u.read(".pi/agent/auth.json")), &auth))
		if len(auth) != len(want) {
			t.Fatalf("auth: %+v", auth)
		}
		for i, c := range want {
			cred := auth[c.Provider]
			if cred.Type != "api_key" || cred.Key != c.APIKey {
				t.Fatalf("auth for %s: %+v", c.Provider, cred)
			}
			want[i].APIKey = ""
		}
		var settings struct{ DefaultProvider, DefaultModel string }
		must(t, json.Unmarshal([]byte(u.read(".pi/agent/settings.json")), &settings))
		if settings.DefaultProvider != "home" || settings.DefaultModel != model {
			t.Fatalf("settings: %+v", settings)
		}
	} else {
		const lock = "plugins/omp-plugins.lock.json"
		u.checkPrivate(lock)
		var doc struct{ Settings map[string]connections }
		must(t, json.Unmarshal([]byte(u.read(lock)), &doc))
		got = doc.Settings["@floway-dev/omp"]
		u.check("agent/config.yml", "modelRoles:\n  default: \"home/"+model+"\"\n")
	}
	if !slices.Equal(got.Connections, want) {
		t.Fatalf("connections: %+v, want %+v", got.Connections, want)
	}
}

func TestInstallerUpgradeConnections(t *testing.T) {
	for _, shell := range []string{"Bash", "PowerShell"} {
		for _, agent := range []string{"pi", "omp"} {
			t.Run(shell+"/"+agent+"/providers", func(t *testing.T) {
				u := newUpgradeFixture(t, shell, agent, "", false)
				work := psConnection{"work", "https://work.invalid", "synthetic-work"}
				u.runSetup("home", "home", "first", "")
				u.runSetup("work", "work", "", "")
				u.checkConnections("first", psConnection{"home", "https://home.invalid", "synthetic-home"}, work)
				u.runSetup("home", "new", "first", "")
				u.checkConnections("first", work, psConnection{"home", "https://new.invalid", "synthetic-new"})
			})
			t.Run(shell+"/"+agent+"/cleanup", func(t *testing.T) {
				u := newUpgradeFixture(t, shell, agent, "", false)
				u.runSetup("home", "home", "first", "")
				u.runSetup("home", "new", "second", "cleanup")
				u.checkConnections("second", psConnection{"home", "https://new.invalid", "synthetic-new"})
			})
		}
	}
}
