//go:build integration

package agentsetup

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runCommonPS(t *testing.T, f *psFixture, agent, body string, status int) string {
	t.Helper()
	definitions, _, ok := strings.Cut(agent, "\n$global:LASTEXITCODE = Main ")
	if !ok {
		t.Fatal("missing PowerShell entry point")
	}
	f.write("test.ps1", psHarness+SetupPowerShellCommon+"\n"+definitions+"\n"+body, 0600)
	cmd := exec.CommandContext(t.Context(), f.pwsh, "-NoLogo", "-NoProfile", "-NonInteractive", "-File", f.path("test.ps1"))
	cmd.Dir = f.home
	cmd.Env = []string{"HOME=" + f.home, "TMPDIR=" + f.home, "PATH=" + f.path("bin"), "NO_COLOR=1", "POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off"}
	output, err := cmd.CombinedOutput()
	log := string(output)
	if strings.Contains(log, "synthetic-old-secret") {
		t.Fatal("credential in installer output")
	}
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != status {
		t.Fatalf("want status %d, got %v\n%s", status, err, log)
	}
	return log
}

func commonInput(input string) string {
	return "printf '%s' '" + strings.ReplaceAll(input, "'", "'\\''") + "' > source || exit 2\n"
}

func TestInstallerCommonConnections(t *testing.T) {
	const valid = `{"connections":[{"provider":"personal","endpoint":"https://personal.invalid/prefix"},{"provider":"work","endpoint":"https://old.invalid"}]}`
	const want = `{"connections":[{"provider":"personal","endpoint":"https://personal.invalid/prefix"},{"provider":"work","endpoint":"https://gateway.invalid"}]}`
	for _, shell := range []string{"bash", "pwsh"} {
		for _, tc := range []struct {
			name, input string
			status      int
		}{
			{"merge", valid, 0}, {"malformed", `{"connections":[{"key":"synthetic-old-secret"}`, 1},
		} {
			t.Run(shell+"/"+tc.name, func(t *testing.T) {
				var home, log string
				if shell == "bash" {
					dir, out := runManagedBash(t, SetupBashOmp, commonInput(tc.input)+`
SETUP_TMPDIR=$HOME
SETUP_ENDPOINT=https://gateway.invalid/
_stage_provider_connections source stage work
`, tc.status, "jq", "chmod")
					home, log = filepath.Dir(dir), out
				} else {
					f := newPSFixture(t, "omp")
					f.write("source", tc.input, 0600)
					home = f.home
					log = runCommonPS(t, f, SetupPowerShellOmp, `
$SetupEndpoint = 'https://gateway.invalid/'
Stage-SetupProviderConnections "$HOME/source" "$HOME/stage" work
`, tc.status)
				}
				c := bashClient{t: t, home: home}
				if c.read("source") != tc.input {
					t.Fatal("source changed")
				}
				if tc.status == 0 {
					c.checkJSON("stage", want)
				} else if !strings.Contains(log, "Floway connection configuration") {
					t.Fatal(log)
				}
			})
		}
	}
	t.Run("bash/writer", func(t *testing.T) {
		dir, log := runManagedBash(t, SetupBashOmp, `
SETUP_TMPDIR=$HOME
SETUP_ENDPOINT=https://gateway.invalid
printf stale > stage || exit 2
jq() { echo invoked > marker; return 19; }
_stage_provider_connections missing stage work
`, 1, "chmod")
		c := bashClient{t: t, home: filepath.Dir(dir)}
		if c.read("marker") != "invoked\n" || c.read("stage") != "" {
			t.Fatal(log)
		}
	})
}

func TestInstallerCommonVersion(t *testing.T) {
	const cli = `#!/bin/sh
test "$*" = --version || exit 2
echo upstream-probe-failure >&2
exit 23
`
	for _, tc := range []struct{ name, bash, ps, probe, psProbe string }{
		{"pi", SetupBashPi, SetupPowerShellPi, "pi_write_version", `$global:PiBin = "$HOME/probe"
Write-PiVersion`},
		{"omp", SetupBashOmp, SetupPowerShellOmp, "omp_probe_version", `Test-SetupOmpVersion -Exe "$HOME/probe"`},
	} {
		for _, shell := range []string{"bash", "pwsh"} {
			t.Run(shell+"/"+tc.name, func(t *testing.T) {
				var log string
				if shell == "bash" {
					_, log = runManagedBash(t, tc.bash, `
SETUP_TMPDIR=$HOME
PI_BIN=$HOME/probe
OMP_BIN=$HOME/probe
cat > probe <<'CLI'
`+cli+`CLI
chmod 700 probe || exit 2
`+tc.probe+"\n", 1, "cat", "chmod", "mktemp", "rm", "sleep")
				} else {
					f := newPSFixture(t, "omp")
					f.write("probe", cli, 0700)
					log = runCommonPS(t, f, tc.ps, tc.psProbe, 1)
				}
				if !strings.Contains(log, "upstream-probe-failure") || !strings.Contains(log, tc.name+" --version failed.") {
					t.Fatal(log)
				}
			})
		}
	}
}

const commonOmpBash = `
OMP_CONFIG_PATH=$HOME/source
SETUP_OMP_PROVIDER=work
JQ=jq
`
const commonOmpPS = `
$script:OmpConfigPath = "$HOME/source"
$SetupOmpProvider = 'work'
$script:OmpManifestPath = "$HOME/manifest"
$script:OmpExtensionPath = "$HOME/extension"
$script:OmpPluginSettingsPath = "$HOME/omp-plugins.lock.json"
$script:OmpConfigExisted = $true
$script:OmpExtensionExisted = $false
$script:OmpManifestExisted = $false
$script:OmpPluginSettingsExisted = $false
`

func TestInstallerCommonOmpConfig(t *testing.T) {
	const retry = "retry: # policy\r\n    enabled: true  # switch\r\n    maxRetries: 10 # limit\r\n    baseDelayMs: 500\r\n    fallback: true\r\ntheme: dark"
	const roles = "\ufeffmodelRoles:\n    default: personal/old  # keep\n    plan: personal/plan\n"
	const cleared = "modelRoles:\n      # keep\n    plan: personal/plan\n"
	for _, tc := range []struct{ name, input, want, diagnostic string }{
		{"retry", retry, strings.NewReplacer("true  #", "false  #", "10 #", "0 #").Replace(retry), ""},
		{"model", roles, strings.Replace(roles, "personal/old", `"work/chosen"`, 1), ""},
		{"plain", strings.Replace(cleared, "  #", "default: work/old  #", 1), cleared, ""},
		{"quoted", strings.Replace(cleared, "  #", "default: 'work/old'  #", 1), cleared, ""},
		{"inline", "retry: {enabled: true}\n", "", "retry must be a single"},
		{"duplicate", "retry:\n  enabled: true\nretry:\n  maxRetries: 10\n", "", "retry must be a single"},
		{"list", "retry:\n  enabled: [true]\n", "", "retry.enabled must be a single scalar"},
		{"quoted-key", "\"retry\":\n  enabled: true\n", "", "quoted retry mapping keys"},
	} {
		for _, shell := range []string{"bash", "pwsh"} {
			t.Run(shell+"/"+tc.name, func(t *testing.T) {
				sh, ps := commonInput(tc.input)+commonOmpBash, commonOmpPS
				if tc.name == "retry" || tc.diagnostic != "" {
					sh += "SETUP_OMP_RETRY_ENABLED=false\nSETUP_OMP_MAX_RETRIES=0\n"
					ps += "$SetupOmpRetryEnabled = $false\n$SetupOmpMaxRetries = '0'\n"
				}
				if tc.name == "model" {
					sh += "SETUP_OMP_MODEL=chosen\n"
					ps += "$SetupOmpModel = 'chosen'\n"
				}
				status := 0
				if tc.diagnostic != "" {
					status = 1
				}
				var home, log string
				if shell == "bash" {
					dir, out := runManagedBash(t, SetupBashOmp, sh+`
omp_stage_config || {
  rc=$?
  OMP_LINK_EXISTED=0 OMP_CONFIG_EXISTED=1
  OMP_MANIFEST_EXISTED=0 OMP_MANIFEST_PATH=manifest
  OMP_EXTENSION_EXISTED=0 OMP_EXTENSION_PATH=extension
  OMP_PLUGIN_SETTINGS_EXISTED=0 OMP_PLUGIN_SETTINGS_PATH=settings
  omp_rollback || exit 2
  exit "$rc"
}
`, status, "awk", "chmod", "jq", "rm")
					home, log = filepath.Dir(dir), out
				} else {
					f := newPSFixture(t, "omp")
					f.write("source", tc.input, 0600)
					home = f.home
					log = runCommonPS(t, f, SetupPowerShellOmp, ps+`
try { Stage-SetupOmpConfig } catch { Restore-SetupOmpFiles; throw }
`, status)
				}
				c := bashClient{t: t, home: home}
				if c.read("source") != tc.input {
					t.Fatal("source changed")
				}
				stages, err := filepath.Glob(filepath.Join(home, "source.floway-stage.*"))
				must(t, err)
				if status != 0 {
					if len(stages) != 0 || !strings.Contains(log, tc.diagnostic) {
						t.Fatalf("stages %v, output %s", stages, log)
					}
				} else if len(stages) != 1 || c.read(filepath.Base(stages[0])) != tc.want {
					t.Fatalf("stages %v, want %q, output %s", stages, tc.want, log)
				}
			})
		}
	}
}

func TestInstallerCommonOmpFailures(t *testing.T) {
	const original = "modelRoles:\n  default: work/old\n"
	for _, tc := range []struct{ name, body, diagnostic string }{
		{"serialize", `
SETUP_OMP_MODEL=chosen
jq() { echo serialization-failed >&2; return 73; }
omp_stage_config
`, "serialization-failed"},
		{"remove", `
omp_stage_config || exit 2
[ -f "$OMP_CONFIG_STAGE" ] && [ ! -s "$OMP_CONFIG_STAGE" ] || exit 2
OMP_PLUGIN_SETTINGS_STAGE=settings.tmp OMP_PLUGIN_SETTINGS_PATH=settings
OMP_EXTENSION_STAGE=extension.tmp OMP_EXTENSION_PATH=extension
OMP_MANIFEST_STAGE=manifest.tmp OMP_MANIFEST_PATH=manifest
: > settings.tmp && : > extension.tmp && : > manifest.tmp || exit 2
rm() {
  [ "$*" = "-f $OMP_CONFIG_STAGE $OMP_CONFIG_PATH" ] || return 2
  echo removal-failed >&2
  return 73
}
omp_apply_staged
`, "removal-failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, log := runManagedBash(t, SetupBashOmp, commonInput(original)+commonOmpBash+tc.body, 73, "chmod", "awk", "mv")
			c := bashClient{t: t, home: filepath.Dir(dir)}
			if c.read("source") != original || !strings.Contains(log, tc.diagnostic) {
				t.Fatal(log)
			}
		})
	}
}

func TestInstallerCommonOmpPrivateStage(t *testing.T) {
	const original = "theme: private\n"
	dir, _ := runManagedBash(t, SetupBashOmp, commonInput(original)+commonOmpBash+`
stage="$OMP_CONFIG_PATH.floway-stage.$$"
echo stale > "$stage" && chmod 644 "$stage" || exit 2
printf() {
  if [[ ! -e modes ]]; then
    node -e '
      const fs = require("node:fs"), target = fs.statSync(process.argv[1]), out = fs.fstatSync(1);
      if (out.dev === target.dev && out.ino === target.ino)
        fs.writeFileSync("modes", (out.mode & 0o777).toString(8) + ":" + out.size);
    ' "$stage" || return 2
  fi
  builtin printf "$@"
}
omp_stage_config || exit 2
mv "$stage" result
`, 0, "chmod", "awk", "node", "mv")
	c := bashClient{t: t, home: filepath.Dir(dir)}
	if c.read("modes") != "600:0" || c.read("source") != original || c.read("result") != original {
		t.Fatal("expected private stage before writing unchanged settings")
	}
}

func TestInstallerCommonOmpRestoreLock(t *testing.T) {
	f := newPSFixture(t, "omp")
	const original = "\ufeff{\"key\":\"synthetic-old-secret\"}\r\n"
	f.write("backup", original, 0600)
	f.write("omp-plugins.lock.json", "changed", 0600)
	log := runCommonPS(t, f, SetupPowerShellOmp, commonOmpPS+`
$script:OmpPluginSettingsBackup = "$HOME/backup"
$script:OmpPluginSettingsExisted = $true
$script:OmpPluginLinkPath = "$HOME/link"
$script:OmpPluginLinkExisted = $true
$script:OmpPluginLinkAttempted = $true
function Get-Item {
  param($LiteralPath, [switch]$Force)
  if ($LiteralPath -ceq $script:OmpPluginLinkPath) {
    throw [UnauthorizedAccessException]::new('link access denied')
  }
  Microsoft.PowerShell.Management\Get-Item -LiteralPath $LiteralPath -Force:$Force
}
Restore-SetupOmpFiles
`, 0)
	if !strings.Contains(log, "could not restore the existing @floway-dev/omp plugin link") {
		t.Fatal(log)
	}
	f.check("omp-plugins.lock.json", original)
}
