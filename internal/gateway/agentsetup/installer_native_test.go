//go:build integration

package agentsetup

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup/shared"
)

const (
	nativeKey     = "synthetic-native-key"
	piDir         = ".pi/agent/"
	piJS          = piDir + "extensions/floway.js"
	piAuth        = piDir + "auth.json"
	piSettings    = piDir + "settings.json"
	piConnections = piDir + "floway.json"
	ompPlugins    = ".omp/plugins/"
	ompPackage    = ompPlugins + "floway"
	ompJS         = ompPackage + "/index.js"
	ompManifest   = ompPackage + "/package.json"
	ompLock       = ompPlugins + "omp-plugins.lock.json"
	ompLink       = ompPlugins + "node_modules/@floway-dev/omp"
)

const nativeCLI = `#!/bin/sh
set -eu
test -z "${SETUP_API_KEY-}"
plugins="$HOME/.omp/plugins"
case "$CLIENT:$*" in
  pi:--version) echo 1.1.0 ;;
  omp:--version) echo omp/18.8.4 ;;
  "omp:models --no-extensions -e "*)
    test "$#" = 4 && test -s "$4" || exit 3
    if test "$FAULT" = probe; then echo 'native probe failed' >&2; exit 4; fi
    printf '{"agentDir":"%s/.omp/agent","pluginsDir":"%s"}' "$HOME" "$plugins" > "$FLOWAY_SETUP_PATHS_FILE"
    echo "$*" >> "$HOME/probes" ;;
  "omp:plugin link $plugins/floway")
    test -s "$3/index.js"
    name=$(jq -er .name "$3/package.json")
    lock="$plugins/omp-plugins.lock.json"
    jq -e --arg name "$name" --arg path "$3" '
      select(.settings[$name].connections | length > 0)
      | .plugins[$name] = {source: $path, enabled: true, enabledFeatures: null}
    ' "$lock" > "$HOME/registered"
    cat "$HOME/registered" > "$lock"
    link="$plugins/node_modules/$name"
    mkdir -p "$(dirname "$link")"
    if test "$FAULT" = link; then
      rm "$link"
      echo 'native link failed after registration' >&2
      exit 5
    fi
    test -L "$link" || ln -s "$3" "$link" ;;
  *) exit 6 ;;
esac
`

type nativeFixture struct {
	*psFixture
	shell string
}

func newNative(t *testing.T, agent, shell string) nativeFixture {
	c := newBashClient(t, agent)
	f := nativeFixture{&psFixture{t: t, agent: agent, home: c.home}, shell}
	if shell == "ps1" {
		var err error
		f.pwsh, err = exec.LookPath("pwsh")
		must(t, err)
	}
	c.write("bin/"+agent, nativeCLI)
	c.write("bin/curl", strings.Replace(c.read("bin/curl"), "set -eu", "set -eu\necho \"$8\" >> \"$HOME/downloads\"", 1))
	return f
}

func (f nativeFixture) install(model, fault, failure string) {
	f.t.Helper()
	cfg := shared.DefaultAgentSetupConfiguration("fixture")
	client, _ := cfg.Object(f.agent)
	client.Set("model", model)
	path := "/setup/" + f.agent + ".js"
	input := RenderPrefixInput{Agent: f.agent, APIKey: nativeKey, APIKeyName: "fixture", Configuration: cfg, ExtensionPath: path}
	body := SetupScriptBodies[f.agent][f.shell]
	var cmd *exec.Cmd
	if f.shell == "sh" {
		prefix, err := RenderShellPrefix(input)
		must(f.t, err)
		cmd = exec.CommandContext(f.t.Context(), "/bin/bash", "--noprofile", "--norc", "-s")
		cmd.Stdin = strings.NewReader(prefix + body)
	} else {
		prefix, err := RenderPowerShellPrefix(input)
		must(f.t, err)
		harness := psHarness + `
function Invoke-WebRequest {
  param($Uri, [switch]$UseBasicParsing, $TimeoutSec)
  Add-Content -LiteralPath "$HOME/downloads" -Value $Uri
  if ($Uri -cne "$SetupEndpoint/setup/$env:CLIENT.js") { throw "unexpected URL $Uri" }
  @{ Content = [IO.File]::ReadAllText("$HOME/extension.js") }
}
if ($env:FAULT -eq 'config') {
  function Remove-Item {
    [CmdletBinding()]
    param([Parameter(Position=0)]$LiteralPath, [switch]$Force, [switch]$Recurse)
    if ($LiteralPath -like '*.floway-stage.*' -and $LiteralPath -like '*/floway.js.*') {
      [IO.File]::Copy($LiteralPath, "$HOME/staged.js")
    }
    Microsoft.PowerShell.Management\Remove-Item @PSBoundParameters
  }
}
`
		f.write("setup.ps1", harness+prefix+body+"\nexit $global:LASTEXITCODE\n", 0600)
		cmd = exec.CommandContext(f.t.Context(), f.pwsh, "-NoLogo", "-NoProfile", "-NonInteractive", "-File", f.path("setup.ps1"))
	}
	cmd.Dir = f.home
	cmd.Env = []string{"HOME=" + f.home, "TMPDIR=" + f.home, "PATH=" + f.path("bin"), "CLIENT=" + f.agent, "FAULT=" + fault,
		"BASH_ENV=" + f.path("env.sh"), "SETUP_ENDPOINT=https://gateway.invalid", "EXPECTED_URL=https://gateway.invalid" + path,
		"AGENT_SETUP_TEST_NO_JQ_DOWNLOAD=1", "NO_COLOR=1", "POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off"}
	if fault == "config" {
		cmd.Env = append(cmd.Env, "AGENT_SETUP_TEST_FAIL_CONFIG=1")
	}
	if fault == "probe" {
		cmd.Env = append(cmd.Env, "PI_CODING_AGENT_DIR="+f.path("fallback"))
	}
	data, err := cmd.CombinedOutput()
	out := string(data)
	if strings.Contains(out, nativeKey) || strings.Contains(out, "old-private-key") {
		f.t.Fatal("installer logged credentials")
	}
	if failure == "" {
		if err != nil || !strings.Contains(out, "Completed Agent Setup") {
			f.t.Fatalf("install: %v\n%s", err, out)
		}
	} else if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() <= 0 || !strings.Contains(out, failure) {
		f.t.Fatalf("expected failure %q: %v\n%s", failure, err, out)
	}
}

func (f nativeFixture) absent(patterns ...string) {
	f.t.Helper()
	for _, p := range patterns {
		matches, err := filepath.Glob(f.path(p))
		must(f.t, err)
		if len(matches) > 0 {
			f.t.Fatalf("unexpected files: %v", matches)
		}
	}
}

func (f nativeFixture) json(name, want string) {
	f.t.Helper()
	bashClient{f.t, f.home, f.agent}.checkJSON(name, want)
}

func TestInstallerNativePi(t *testing.T) {
	for _, shell := range []string{"sh", "ps1"} {
		t.Run(shell+"/install", func(t *testing.T) {
			f := newNative(t, "pi", shell)
			const models = "{\r\n  \"providers\": {}\r\n}\r\n"
			f.write(piDir+"models.json", models, 0600)
			for i := 1; i <= 2; i++ {
				f.install("", "", "")
				f.check("downloads", strings.Repeat("https://gateway.invalid/setup/pi.js\n", i))
				f.check(piJS, SetupNodePiExtension)
				f.checkPrivate(piJS)
				f.checkPrivate(piAuth)
				f.json(piAuth, `{"floway":{"type":"api_key","key":"`+nativeKey+`"}}`)
				f.json(piConnections, `{"connections":[{"provider":"floway","endpoint":"https://gateway.invalid"}]}`)
				f.check(piDir+"models.json", models)
				f.absent(piSettings, piJS+".floway-backup.*")
			}
		})
		t.Run(shell+"/rollback", func(t *testing.T) {
			f := newNative(t, "pi", shell)
			if shell == "sh" {
				c := bashClient{t, f.home, "pi"}
				c.write("env.sh", c.read("env.sh")+`
rm() {
  if [[ ${!#} == */floway.js.floway-stage.* ]]; then
    cp "${!#}" "$HOME/staged.js" || exit 2
  fi
  command rm "$@"
}
`)
			}
			files := map[string]string{piJS: "// Managed by Floway Agent Setup.\n// previous", piSettings: `{"theme":"dark"}`, piAuth: `{"floway":{"type":"api_key","key":"old-private-key"}}`, piConnections: `{"connections":[{"provider":"floway","endpoint":"https://old.invalid"}]}`}
			for p, b := range files {
				f.write(p, b, 0600)
			}
			f.install("new", "config", "Pi simulated failure")
			f.check("staged.js", SetupNodePiExtension)
			f.check("downloads", "https://gateway.invalid/setup/pi.js\n")
			for p, b := range files {
				f.check(p, b)
			}
			f.absent(piDir + "extensions/*.floway-stage.*")
		})
		t.Run(shell+"/malformedAuth", func(t *testing.T) {
			f := newNative(t, "pi", shell)
			const broken = `{"floway":{"key":"old-private-key"`
			f.write(piAuth, broken, 0600)
			f.install("", "", "credential/settings staging failed")
			f.check(piAuth, broken)
			f.absent(piJS)
		})
		t.Run(shell+"/unmanaged", func(t *testing.T) {
			f := newNative(t, "pi", shell)
			const custom = "export default () => {}\n"
			f.write(piJS, custom, 0600)
			f.install("new", "", "unmanaged floway.js")
			f.check(piJS, custom)
			f.absent(piSettings)
		})
	}
}

func TestInstallerNativeOMP(t *testing.T) {
	const otherPlugins = `"other":{"enabled":false,"source":"local"},`
	const otherSettings = `"other":{"enabled":true},`
	const custom = `"theme":"dark","custom":{"nested":[1,true]},`
	const previous = `{"provider":"other","endpoint":"https://other.invalid","apiKey":"keep"}`
	const current = `{"provider":"floway","endpoint":"https://gateway.invalid","apiKey":"` + nativeKey + `"}`
	const oldLock = `{"plugins":{` + otherPlugins + `"@floway-dev/omp":{"enabled":false}},"settings":{` + otherSettings + `"@floway-dev/omp":{` + custom + `"connections":[` + previous + `]}}}`
	for _, shell := range []string{"sh", "ps1"} {
		for _, scenario := range []string{"install", "merge"} {
			if scenario == "install" && shell == "ps1" {
				continue
			}
			t.Run(shell+"/"+scenario, func(t *testing.T) {
				f := newNative(t, "omp", shell)
				plugins, settings, fields, connections := "", "", "", current
				if scenario == "merge" {
					f.write(ompLock, oldLock, 0600)
					plugins, settings, fields, connections = otherPlugins, otherSettings, custom, previous+","+current
				}
				f.install("", "", "")
				if !strings.HasPrefix(f.read("probes"), "models --no-extensions -e ") {
					t.Fatal("missing native probe")
				}
				info, err := os.Stat(f.path(".omp/agent"))
				must(t, err)
				if !info.IsDir() {
					t.Fatal("missing native agent directory")
				}
				f.check(ompJS, SetupNodeOmpExtension)
				f.checkPrivate(ompJS)
				f.checkPrivate(ompLock)
				f.json(ompManifest, `{"name":"@floway-dev/omp","version":"1.0.0","type":"module","omp":{"extensions":["index.js"]}}`)
				f.json(ompLock, `{"plugins":{`+plugins+`"@floway-dev/omp":{"enabled":true,"enabledFeatures":null,"source":"`+f.path(ompPackage)+`"}},"settings":{`+settings+`"@floway-dev/omp":{`+fields+`"connections":[`+connections+`]}}}`)
				target, err := os.Readlink(f.path(ompLink))
				must(t, err)
				if target != f.path(ompPackage) {
					t.Fatalf("plugin link: %s", target)
				}
				f.absent(".omp/agent/config.yml", ".omp/agent/config.yaml", ".omp/agent/models.json")
			})
		}
		t.Run(shell+"/unmanaged", func(t *testing.T) {
			f := newNative(t, "omp", shell)
			const manifest = `{"name":"@floway-dev/omp","omp":{"extensions":["main.js"]}}`
			const entry = "export default () => {}\n"
			f.write(ompManifest, manifest, 0600)
			f.write(ompPackage+"/main.js", entry, 0600)
			f.install("", "", "Failed to prepare OMP extension")
			f.check(ompManifest, manifest)
			f.check(ompPackage+"/main.js", entry)
			f.absent(ompJS, ompLock)
		})
	}
	t.Run("sh/rollback", func(t *testing.T) {
		f := newNative(t, "omp", "sh")
		const oldJS = "// Managed by Floway Agent Setup.\n// previous\n"
		f.write(ompJS, oldJS, 0600)
		f.write(ompLock, oldLock, 0600)
		must(t, os.MkdirAll(filepath.Dir(f.path(ompLink)), 0700))
		must(t, os.Symlink(f.path(ompPackage), f.path(ompLink)))
		f.install("", "link", "native link failed after registration")
		if !strings.Contains(f.read("registered"), nativeKey) {
			t.Fatal("registration missing updated connection")
		}
		f.check(ompJS, oldJS)
		f.check(ompLock, oldLock)
		target, err := os.Readlink(f.path(ompLink))
		must(t, err)
		if target != f.path(ompPackage) {
			t.Fatalf("restored link: %s", target)
		}
		f.absent(ompPackage+"/*.floway-stage.*", ompPlugins+"*.floway-stage.*")
	})
	t.Run("sh/probeFailure", func(t *testing.T) {
		f := newNative(t, "omp", "sh")
		f.install("", "probe", "native probe failed")
		f.absent("fallback", ".pi", ".omp", "probes")
	})
}
