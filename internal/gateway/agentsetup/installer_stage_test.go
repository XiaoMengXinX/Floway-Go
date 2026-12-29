//go:build integration

package agentsetup

import (
	"os"
	"strings"
	"testing"
)

func runStagePS(f *psFixture, body string) string {
	f.t.Helper()
	definitions := powerShellPiPrelude + SetupPowerShellPi
	if f.agent == "omp" {
		definitions = SetupPowerShellOmp
	}
	return runCommonPS(f.t, f, definitions, body, 0)
}

const stagePiPS = `
$PiTmpDir = $HOME
$PiSettingsPath = Join-Path $HOME settings.json
$PiAuthPath = Join-Path $HOME auth.json
$PiConnectionsPath = Join-Path $HOME floway.json
$PiExtensionPath = Join-Path $HOME floway.js
$SetupPiProvider = 'floway'
$SetupApiKey = 'rotated'
`

func TestInstallerStageNode(t *testing.T) {
	for _, tc := range []struct {
		name, probe, diagnostic string
		status                  int
	}{
		{"failure", "echo probe-diagnostic >&2; exit 73", "probe-diagnostic", 73},
		{"empty", "exit 0", "invalid version", 1},
		{"invalid", "echo v24.1.x", "invalid version", 1},
	} {
		t.Run("bash/"+tc.name, func(t *testing.T) {
			_, log := runManagedBash(t, SetupBashPi, `
SETUP_TMPDIR="$HOME"
node() ( [[ "$*" == -v ]] || exit 42; `+tc.probe+` )
pi_check_node
`, tc.status, "mktemp", "rm", "sleep")
			if !strings.Contains(log, tc.diagnostic) {
				t.Fatal(log)
			}
		})
		t.Run("pwsh/"+tc.name, func(t *testing.T) {
			f := newPSFixture(t, "pi")
			must(t, os.Remove(f.path("bin/node")))
			f.write("bin/node", "#!/bin/sh\n[ \"$*\" = -v ] || exit 42\n"+tc.probe+"\n", 0700)
			log := runStagePS(f, `
try { Test-SetupPiNode; throw 'probe succeeded' }
catch { if ($_.Exception.Message -ne 'setup-handled') { throw } }
`)
			if !strings.Contains(log, tc.diagnostic) {
				t.Fatal(log)
			}
		})
	}
}

const stageSettings = `{"private":"fixture"}`

func TestInstallerStageReuse(t *testing.T) {
	t.Run("bash", func(t *testing.T) {
		dir, _ := runManagedBash(t, bashPiPrelude+SetupBashPi, `
set -e
SETUP_TMPDIR="$HOME"
PI_CODING_AGENT_DIR="$HOME/agent"
pi_resolve_agent_dir
mkdir "$PI_AGENT_DIR"
printf '%s' '`+stageSettings+`' > "$PI_SETTINGS_PATH"
stage="$PI_SETTINGS_PATH.floway-stage.$$"
echo stale > "$stage"
chmod 644 "$stage"
mv "$HOME/bin/node" "$HOME/bin/node-real"
cat > "$HOME/bin/node" <<'EOF'
#!/bin/sh
set -e
node-real -e 'const s=require("fs").fstatSync(1); if ((s.mode & 0o777)!==0o600 || s.size) process.exit(1)'
echo checked > "$HOME/agent/checked"
exec node-real "$@"
EOF
chmod 700 "$HOME/bin/node"
pi_stage_settings
[[ "$PI_SETTINGS_STAGE" == "$stage" ]]
mv "$stage" "$PI_AGENT_DIR/result"
`, 0, "mkdir", "node", "cat", "chmod", "env", "mv", "rm")
		f := psFixture{t: t, home: dir}
		f.check("checked", "checked\n")
		f.check("settings.json", stageSettings)
		f.check("result", stageSettings)
		f.checkPrivate("result")
	})
	t.Run("pwsh", func(t *testing.T) {
		f := newPSFixture(t, "pi")
		f.write("settings.json", stageSettings, 0600)
		runStagePS(f, stagePiPS+`
$target = "$PiSettingsPath.floway-stage.$PID"
[IO.File]::WriteAllText($target,'stale')
& chmod 644 $target
$protect = ${function:Protect-SetupFile}
function Protect-SetupFile($Path) {
 if ($Path -cne $target -or (Get-Item -LiteralPath $Path).Length) { throw 'expected empty stage' }
 & $protect $Path
 $script:checked = $true
}
Stage-SetupPiSettings
if (!$checked -or $PiSettingsStage -cne $target) { throw 'stage protection missing' }
Move-Item -LiteralPath $target -Destination result
`)
		f.check("settings.json", stageSettings)
		f.check("result", stageSettings)
		f.checkPrivate("result")
	})
}

func TestInstallerStagePiJSONC(t *testing.T) {
	const auth = "\ufeff{\r\n  \"other\":{\"key\":\"中文\"},\r\n  \"floway\":{\"type\":\"api_key\",\"key\":\"old\"}\r\n}\r\n"
	const settings = "\ufeff{\r\n  // 中文\r\n  \"defaultThinkingLevel\": \"low\",\r\n}\r\n"
	large := `{"data":"` + strings.Repeat("x", 2<<20) + `","tail":"end-marker"}`
	for _, tc := range []struct{ name, file, body, input, want string }{
		{"large", "settings.json", "Stage-SetupPiSettings; Move-Item $PiSettingsStage result", large, large},
		{"auth", "auth.json", "Stage-SetupPiAuth; Move-Item $PiAuthStage result", auth, strings.Replace(auth, "old", "rotated", 1)},
		{"thinking", "settings.json", "$SetupPiThinkingLevel='high'; Stage-SetupPiSettings; Move-Item $PiSettingsStage result", settings, strings.Replace(settings, "low", "high", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPSFixture(t, "pi")
			f.write(tc.file, tc.input, 0600)
			runStagePS(f, stagePiPS+tc.body)
			if got := f.read("result"); got != tc.want {
				t.Fatalf("stage differs: got %d bytes, want %d", len(got), len(tc.want))
			}
			if f.read(tc.file) != tc.input {
				t.Fatal("source changed")
			}
		})
	}
}

func TestInstallerStagePiBackup(t *testing.T) {
	for _, mode := range []string{"success", "failure"} {
		t.Run(mode, func(t *testing.T) {
			f := newPSFixture(t, "pi")
			f.write("auth.json", stageSettings, 0600)
			runStagePS(f, stagePiPS+"$mode = '"+mode+"'\n"+`
$protect = ${function:Protect-SetupFile}
function Protect-SetupFile($Path) {
 if ($Path -cne $PiAuthBackup -or (Get-Item -LiteralPath $Path).Length) { throw 'expected empty backup' }
 $script:checked = $true
 if ($mode -eq 'failure') { throw 'backup protection failed' }
 & $protect $Path
}
try {
 Backup-SetupPiFiles
 if ($mode -eq 'failure') { throw 'expected failure' }
} catch {
 if ($mode -ne 'failure' -or $_.Exception.Message -cne 'backup protection failed') { throw }
}
if (!$checked) { throw 'missing protection' }
Move-Item $PiAuthBackup result
`)
			f.check("auth.json", stageSettings)
			if mode == "success" {
				f.check("result", stageSettings)
				f.checkPrivate("result")
			} else {
				f.check("result", "")
			}
		})
	}
}

func TestInstallerStageRollback(t *testing.T) {
	const extension = "// Managed by Floway Agent Setup.\n// old\n"
	const connections = `{"connections":[{"provider":"floway","endpoint":"https://old.invalid"}]}`
	const auth = `{"floway":{"type":"api_key","key":"old"}}`
	check := func(f *psFixture) {
		f.check("auth.json", auth)
		f.check("floway.json", connections)
		f.check("extensions/floway.js", extension)
	}
	t.Run("bash", func(t *testing.T) {
		dir, log := runManagedBash(t, bashPiPrelude+SetupBashPi, `
set -e
PI_CODING_AGENT_DIR="$HOME/agent"
pi_resolve_agent_dir
mkdir -p "$PI_AGENT_DIR/extensions"
printf '%s' '`+extension+`' > "$PI_EXTENSION_PATH"
printf '%s' '`+connections+`' > "$PI_CONNECTIONS_PATH"
printf '%s' '`+auth+`' > "$PI_AUTH_PATH"
SETUP_ENDPOINT=https://gateway.invalid/
SETUP_EXTENSION_PATH=/extension
SETUP_PI_PROVIDER=floway
SETUP_API_KEY=rotated
SETUP_API_KEY_NAME=fixture
SETUP_TMPDIR="$HOME"
pi_check_node() { :; }
pi_ensure_installed() { :; }
pi_write_version() { :; }
curl() { printf '%s\n' '// Managed by Floway Agent Setup.' > "$PI_EXTENSION_STAGE"; }
mv() {
 if [[ "$1" == "$PI_EXTENSION_STAGE" ]]; then
   jq -e '.floway.key == "rotated"' "$PI_AUTH_PATH" && echo observed > "$PI_AGENT_DIR/observed"
   return 1
 fi
 command mv "$@"
}
configure_agent
`, 1, "mkdir", "chmod", "cat", "cp", "mv", "rm", "date", "jq", "node", "mktemp")
		if !strings.Contains(log, "Failed to apply Pi changes") {
			t.Fatal(log)
		}
		f := &psFixture{t: t, home: dir}
		f.check("observed", "observed\n")
		check(f)
	})
	t.Run("pwsh", func(t *testing.T) {
		f := newPSFixture(t, "pi")
		f.write("extensions/floway.js", extension, 0600)
		f.write("auth.json", auth, 0600)
		f.write("floway.json", connections, 0600)
		runStagePS(f, stagePiPS+`
$env:PI_CODING_AGENT_DIR = $HOME
$SetupEndpoint = 'https://gateway.invalid/'
$SetupExtensionPath = '/setup/pi.js'
function Test-SetupPiNode {}
function Ensure-PiInstalled {}
function Write-PiVersion {}
function Invoke-WebRequest { @{Content = "// Managed by Floway Agent Setup." + [char]10 + "// new"} }
function Move-Item {
 param($LiteralPath, $Destination, [switch]$Force)
 if ($LiteralPath -ceq $PiExtensionStage) {
   $auth = [IO.File]::ReadAllText($PiAuthPath) | ConvertFrom-Json
   $config = [IO.File]::ReadAllText($PiConnectionsPath) | ConvertFrom-Json
   if ($auth.floway.key -cne 'rotated' -or $config.connections[0].endpoint -cne 'https://gateway.invalid') { throw 'unexpected state' }
   throw 'extension failure'
 }
 Microsoft.PowerShell.Management\Move-Item -LiteralPath $LiteralPath -Destination $Destination -Force:$Force
}
try { Set-SetupAgent; throw 'expected failure' }
catch { if ($_.Exception.Message -cne 'extension failure') { throw } }
`)
		check(f)
	})
}

func TestInstallerStageReplace(t *testing.T) {
	for _, agent := range []string{"pi", "omp"} {
		for _, mode := range []string{"ordinary", "windows"} {
			t.Run(agent+"/"+mode, func(t *testing.T) {
				f := newPSFixture(t, agent)
				fields := []string{"Auth", "Connections", "Extension", "Settings"}
				if agent == "omp" {
					fields = []string{"PluginSettings", "Extension", "Manifest", "Config"}
					f.write("bin/omp", "#!/bin/sh\n[ \"$*\" = \"plugin link $HOME/plugin\" ]\n", 0700)
				}
				runStagePS(f, "$agent='"+agent+"'\n$mode='"+mode+"'\n$fields=@('"+strings.Join(fields, "','")+"')\n"+`
$OmpExe = Join-Path $HOME bin/omp
$OmpPluginDir = Join-Path $HOME plugin
$counts = @{}
foreach ($field in $fields) {
 $name = $agent + $field
 $path = Join-Path $HOME $field
 $stage = "$path.stage"
 [IO.File]::WriteAllText($path, "old-$field")
 [IO.File]::WriteAllText($stage, "new-$field")
 Protect-SetupFile $stage
 Set-Variable -Name ($name+'Path') -Value $path
 Set-Variable -Name ($name+'Stage') -Value $stage
 Set-Variable -Name ($name+'Existed') -Value $true
 $counts[$path] = 0
}
function Test-SetupIsWindows { $mode -eq 'windows' }
function Protect-SetupFile($Path) {
 if (!$counts.ContainsKey($Path) -or [IO.File]::ReadAllText($Path) -cne ('old-' + [IO.Path]::GetFileName($Path))) { throw "unexpected protection $Path" }
 $counts[$Path]++
 & chmod 600 $Path
 if ($LASTEXITCODE) { throw 'chmod failed' }
}
if ($agent -eq 'pi') { Apply-SetupPiStaged } else { Apply-SetupOmpStaged }
foreach ($field in $fields) {
 $path = Join-Path $HOME $field
 if ($counts[$path] -ne [int]($mode -eq 'windows')) { throw "protection count for $field" }
 if ($null -ne (Get-Variable -ValueOnly -Name ($agent+$field+'Stage'))) { throw "stage retained for $field" }
}
`)
				for _, field := range fields {
					f.check(field, "new-"+field)
					f.checkPrivate(field)
				}
			})
		}
	}
}

func TestInstallerStageProcess(t *testing.T) {
	for _, entry := range []string{"native", "launcher.cmd"} {
		for _, mode := range []string{"captured", "live"} {
			t.Run(entry+"/"+mode, func(t *testing.T) {
				f := newPSFixture(t, "omp")
				path := "bin/agent's folder/run " + entry
				f.write(path, `#!/bin/sh
printf '%s\000' "$@" > "$HOME/argv"
echo recorded
`, 0700)
				args := []string{"two words", `a"b`, "agent's", `tail\`, `before\"`, "line\nbreak", "中文"}
				f.write("args", strings.Join(args, "\x00"), 0600)
				runStagePS(f, "$mode='"+mode+"'\n$exe=Join-Path $HOME \""+path+"\"\n"+`
function Test-SetupIsWindows { $true }
$values = [IO.File]::ReadAllText((Join-Path $HOME args)).Split([char]0)
if ($mode -eq 'captured') {
 $result = Invoke-SetupProcess -Exe $exe -Arguments $values -TimeoutSeconds 30
 if ($result.ExitCode -ne 0 -or $result.Output.Trim() -cne 'recorded') { throw "capture failed: $($result.Output)" }
} else {
 Invoke-SetupLiveProcess -Exe $exe -Arguments $values -TimeoutSeconds 30
}
`)
				f.check("argv", strings.Join(args, "\x00")+"\x00")
			})
		}
	}
}
