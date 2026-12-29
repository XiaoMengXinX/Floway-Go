//go:build integration

package agentsetup

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const claudeOriginal = `{"theme":"dark","permissions":{"allow":["Read"]},"env":{"KEEP":"yes"},"attribution":{"extra":1}}`

func configureClaude(o *jsonx.Object, days int) {
	o.Set("model", "opus[1m]")
	o.Set("defaultFableModel", "fable[1m]")
	o.Set("defaultOpusModel", "opus[1m]")
	o.Set("defaultSonnetModel", "sonnet[1m]")
	o.Set("effortLevel", "high")
	o.Set("cleanupPeriodDays", jsonx.Int(int64(days)))
	for _, key := range []string{"disableAutoMemory", "disableAgentView", "disableArtifact", "optOutAiAttribution"} {
		o.Set(key, true)
	}
}

func claudeExpected(endpoint string, days int, extra string) string {
	return fmt.Sprintf(`{
 "theme":"dark","permissions":{"allow":["Read"]},
 "env":{"KEEP":"yes","ANTHROPIC_BASE_URL":"%s","ANTHROPIC_AUTH_TOKEN":"synthetic'$key",
 "ANTHROPIC_MODEL":"opus[1m]","ANTHROPIC_DEFAULT_FABLE_MODEL":"fable[1m]",
 "ANTHROPIC_DEFAULT_OPUS_MODEL":"opus[1m]","ANTHROPIC_DEFAULT_SONNET_MODEL":"sonnet[1m]",
 "CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY":"1"%s},
 "effortLevel":"high","cleanupPeriodDays":%d,"autoMemoryEnabled":false,
 "disableAgentView":true,"enableArtifact":false,"disableArtifact":true,
 "attribution":{"extra":1,"commit":"","pr":"","sessionUrl":false}}`, endpoint, extra, days)
}

func checkCodexBatch(t *testing.T, raw string) {
	t.Helper()
	var batch struct {
		Method string
		Params struct {
			Edits []struct {
				KeyPath, MergeStrategy string
				Value                  any
			}
		}
	}
	must(t, json.Unmarshal([]byte(raw), &batch))
	want := map[string]any{
		"model_provider":                             "floway",
		"suppress_unstable_features_warning":         true,
		"model_providers.floway.name":                "Floway",
		"model_providers.floway.base_url":            "https://gateway.invalid/azure-api.codex",
		"model_providers.floway.model_catalog_url":   "https://gateway.invalid/azure-api.codex/models",
		"model_providers.floway.auth":                map[string]any{"command": "sh", "args": []any{"-c", `cat "${CODEX_HOME:-$HOME/.codex}/floway-token"`}},
		"model_providers.floway.wire_api":            "responses",
		"model_providers.floway.supports_websockets": true,
		"model_providers.floway.http_headers":        map[string]any{"x-openai-actor-authorization": "1"},
		"features.apps":                              false,
		"features.standalone_web_search":             true,
		"model":                                      "gpt-5-codex",
		"model_reasoning_effort":                     "high",
	}
	if batch.Method != "config/batchWrite" || len(batch.Params.Edits) != len(want) {
		t.Fatalf("unexpected batch: %s", raw)
	}
	for _, edit := range batch.Params.Edits {
		v, ok := want[edit.KeyPath]
		if !ok || edit.MergeStrategy != "replace" || !reflect.DeepEqual(edit.Value, v) {
			t.Errorf("unexpected edit: %+v, want %v", edit, v)
		}
		delete(want, edit.KeyPath)
	}
}

func (c bashClient) absent(patterns ...string) {
	c.t.Helper()
	for _, pattern := range patterns {
		files, err := filepath.Glob(filepath.Join(c.home, pattern))
		must(c.t, err)
		if len(files) > 0 {
			c.t.Errorf("unexpected files: %v", files)
		}
	}
}

func runCLI(t *testing.T, cmd *exec.Cmd, status int, message string) string {
	t.Helper()
	output, err := cmd.CombinedOutput()
	out := string(output)
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != status || !strings.Contains(out, message) || strings.Contains(out, "synthetic") || strings.Contains(out, "ambient-fixture") {
		t.Fatalf("want exit %d and %q, got %v\n%s", status, message, err, out)
	}
	return out
}

func TestInstallerBashClaudeProtection(t *testing.T) {
	const file = ".claude/settings.json"
	t.Run("invalid JSON", func(t *testing.T) {
		c := newBashClient(t, "claude")
		const original = "{broken\n"
		c.write(file, original)
		runCLI(t, c.command("", "synthetic", cliConfiguration()), 1, "not valid Claude settings")
		if c.read(file) != original {
			t.Fatal("invalid settings changed")
		}
		c.absent(file + ".*")
	})
	t.Run("exported key", func(t *testing.T) {
		c := newBashClient(t, "claude")
		cmd := c.command("", "synthetic", cliConfiguration())
		cmd.Env = append(cmd.Env, "SETUP_API_KEY=ambient-fixture")
		runCLI(t, cmd, 0, "Completed Agent Setup")
		if c.read("installs") != "install --global @anthropic-ai/claude-code\n" || c.read("calls") != "--version\n" {
			t.Fatal("expected installer and CLI")
		}
	})
	t.Run("truncated", func(t *testing.T) {
		c := newBashClient(t, "claude")
		cmd := c.command("", "synthetic", cliConfiguration())
		script, err := io.ReadAll(cmd.Stdin)
		must(t, err)
		body, _, ok := strings.Cut(string(script), "\nmain '")
		if !ok {
			t.Fatal("missing entry point")
		}
		cmd.Stdin = strings.NewReader(body)
		if out := runCLI(t, cmd, 0, ""); out != "" {
			t.Fatalf("truncated output: %s", out)
		}
		c.absent("installs", "calls", file)
	})
	for signal, status := range map[string]int{"INT": 130, "TERM": 143} {
		t.Run(signal, func(t *testing.T) {
			c := newBashClient(t, "claude")
			c.write("env.sh", c.read("env.sh")+"\nexport SETUP_TEST_PID=$$\n")
			c.write("bin/npm", `#!/bin/bash
set -eu
[[ $PPID == "$SETUP_TEST_PID" ]]
echo started > installs
kill -"$SIGNAL" "$SETUP_TEST_PID"
`)
			cmd := c.command("", "synthetic", cliConfiguration())
			cmd.Env = append(cmd.Env, "SIGNAL="+signal)
			runCLI(t, cmd, status, "installing with npm")
			if c.read("installs") != "started\n" {
				t.Fatal("installer did not start")
			}
			c.absent("agent-setup.*", file, ".codex/config.toml", ".codex/floway-token")
		})
	}
	t.Run("process tree timeout", func(t *testing.T) {
		c := newBashClient(t, "claude")
		must(t, os.Remove(filepath.Join(c.home, "bin/timeout")))
		c.write("bin/npm", `#!/bin/bash
(
 trap 'echo stopped > stopped; exit 0' TERM
 echo started > started
 sleep 5
 echo finished > finished
) &
wait
`)
		cmd := c.command("", "synthetic", cliConfiguration())
		cmd.Env = append(cmd.Env, "AGENT_SETUP_TEST_TRACE_TIMEOUT=1", "AGENT_SETUP_TEST_TIMEOUT_SECONDS=1")
		start := time.Now()
		runCLI(t, cmd, 1, "timeout fallback: process-tree")
		if elapsed := time.Since(start); elapsed >= 4*time.Second {
			t.Errorf("timeout took %v", elapsed)
		}
		if c.read("started") != "started\n" || c.read("stopped") != "stopped\n" {
			t.Fatal("child termination missing")
		}
		c.absent("finished", file, "agent-setup.*")
	})
}

func TestInstallerBashCodexResponse(t *testing.T) {
	const config = ".codex/config.toml"
	const token = ".codex/floway-token"
	const auth = ".codex/auth.json"
	const original = "theme = \"dark\"\n"
	const account = "{ \"account\": \"fixture\" }\n"
	t.Run("overridden", func(t *testing.T) {
		c := newBashClient(t, "codex")
		c.write("reply", `{"id":2,"result":{"status":"okOverridden","filePath":"config.toml","overriddenMetadata":{"message":"session flags","overridingLayer":{"name":{"type":"sessionFlags"}},"effectiveValue":"hidden-value"}}}`)
		out := runCLI(t, c.command("", "synthetic", cliConfiguration()), 0, "session flags")
		if !strings.Contains(out, "sessionFlags") || strings.Contains(out, "hidden-value") || c.read(token) != "synthetic" {
			t.Fatalf("override: %s", out)
		}
	})
	for _, failRestore := range []bool{false, true} {
		t.Run(fmt.Sprintf("restore failure=%t", failRestore), func(t *testing.T) {
			c := newBashClient(t, "codex")
			c.write(config, original)
			c.write(token, "previous")
			c.write(auth, account)
			c.write("reply", `{"id":2,"error":{"message":"failure"}}`)
			if failRestore {
				must(t, os.Remove(filepath.Join(c.home, "bin/mv")))
				c.write("bin/mv", `#!/bin/bash
[[ $1 != "$HOME/.codex/floway-token.floway-backup."* ]] || exit 1
exec /bin/mv "$@"
`)
			}
			out := runCLI(t, c.command("", "synthetic", cliConfiguration()), 1, "app-server reported an error")
			if c.read(config) != original || c.read(auth) != account {
				t.Fatal("config or auth changed")
			}
			c.absent(".codex/*.floway-stage.*")
			if !failRestore {
				if c.read(token) != "previous" {
					t.Fatal("token not restored")
				}
				return
			}
			backups, err := filepath.Glob(filepath.Join(c.home, token+".floway-backup.*"))
			must(t, err)
			if len(backups) != 1 || c.read(token) != "synthetic" || !strings.Contains(out, "could not restore "+filepath.Join(c.home, token)) || !strings.Contains(out, backups[0]) {
				t.Fatalf("token recovery: %v\n%s", backups, out)
			}
			b, err := os.ReadFile(backups[0])
			must(t, err)
			if string(b) != "previous" {
				t.Fatal("wrong token backup")
			}
		})
	}
}

func cliConfiguration() shared.AgentSetupConfiguration {
	config := shared.DefaultAgentSetupConfiguration("fixture")
	claude, _ := config.Object("claudeCode")
	configureClaude(claude, 180)
	codex, _ := config.Object("codex")
	codex.Set("model", "gpt-5-codex")
	codex.Set("reasoningEffort", "high")
	return config
}

func TestInstallerBashCodexHome(t *testing.T) {
	c := newBashClient(t, "codex")
	must(t, os.Symlink(filepath.Join(c.home, "cli"), filepath.Join(c.home, "bin/codex")))
	cmd := c.command("", "synthetic-key", cliConfiguration())
	cmd.Env = append(cmd.Env, "CODEX_HOME="+c.home+"/custom home")
	runCLI(t, cmd, 0, "already installed")
	c.absent("installs", ".codex/floway-token")
	if c.read("custom home/floway-token") != "synthetic-key" {
		t.Fatal("unexpected token bytes")
	}
	checkCodexBatch(t, c.read("batch.json"))
}

func TestInstallerCLIExisting(t *testing.T) {
	const key = "synthetic'$key"
	for _, agent := range []string{"claude", "codex"} {
		t.Run(agent, func(t *testing.T) {
			c := newBashClient(t, agent)
			must(t, os.Symlink(filepath.Join(c.home, "cli"), filepath.Join(c.home, "bin", agent)))
			c.write("install", "#!/bin/sh\necho attempted > \"$HOME/installs\"\nexit 1\n")
			if agent == "claude" {
				c.write(".claude/settings.json", claudeOriginal)
			} else {
				c.write("custom home/floway-token", "previous")
			}
			prefix, err := RenderPowerShellPrefix(RenderPrefixInput{Agent: agent, Configuration: cliConfiguration(), APIKey: key, APIKeyName: "fixture"})
			must(t, err)
			c.write("setup.ps1", psHarness+`
$culture = [cultureinfo]::CurrentCulture.Clone()
$culture.DateTimeFormat.TimeSeparator = '.'
[cultureinfo]::CurrentCulture = $culture
`+prefix+SetupScriptBodies[agent]["ps1"]+`
Write-Output 'caller resumed'
exit $global:LASTEXITCODE
`)
			cmd := exec.CommandContext(t.Context(), "pwsh", "-NoLogo", "-NoProfile", "-NonInteractive", "-File", filepath.Join(c.home, "setup.ps1"))
			cmd.Dir = c.home
			cmd.Env = []string{
				"HOME=" + c.home, "PATH=" + c.home + "/bin", "TMPDIR=" + c.home,
				"CODEX_HOME=" + c.home + "/custom home", "NO_COLOR=1",
				"POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off",
				"AGENT_SETUP_TEST_INSTALL_" + strings.ToUpper(agent) + "_SCRIPT=" + c.home + "/install",
			}
			out := runCLI(t, cmd, 0, "caller resumed")
			if !strings.Contains(out, "already installed") || !strings.Contains(out, "Completed Agent Setup") {
				t.Fatal(out)
			}
			c.absent("installs", ".codex/floway-token")
			if agent == "claude" {
				c.checkJSON(".claude/settings.json", claudeExpected("https://gateway.invalid", 180, ""))
			} else {
				if c.read("custom home/floway-token") != key {
					t.Fatal("unexpected token bytes")
				}
				checkCodexBatch(t, c.read("batch.json"))
			}
		})
	}
}
