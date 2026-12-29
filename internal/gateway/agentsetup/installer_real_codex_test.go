//go:build integration && realcodex && darwin

package agentsetup

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallerRealCodex(t *testing.T) {
	const key = "synthetic'$key"
	for _, shell := range []string{"bash", "pwsh"} {
		t.Run(shell, func(t *testing.T) {
			home, err := os.MkdirTemp("/private/tmp", "floway-real-")
			must(t, err)
			defer os.RemoveAll(home)
			c := bashClient{t, home, "codex"}
			custom := home + "/custom home"
			must(t, os.Mkdir(custom, 0700))
			must(t, os.Mkdir(home+"/tmp", 0700))
			must(t, os.Mkdir(home+"/bin", 0700))
			for _, tool := range strings.Fields("codex awk cat chmod cmp cp date dirname env jq ln mkdir mkfifo mktemp mv readlink rm sleep uname sh") {
				path, err := exec.LookPath(tool)
				must(t, err)
				must(t, os.Symlink(path, home+"/bin/"+tool))
			}
			const profile = `(version 1)
 (allow default)
 (deny network*)
 (deny mach-lookup (global-name "com.apple.securityd") (global-name "com.apple.trustd.agent"))
 (deny file-read* (subpath "/Users") (subpath "/private/var/folders") (subpath "/Library/Keychains") (subpath "/Library/Preferences/com.openai.codex") (subpath "/private/etc/codex"))
 (deny file-write*)
 (allow file-write* (subpath (param "ROOT")) (literal "/dev/null"))`
			command := func(args ...string) *exec.Cmd {
				cmd := exec.CommandContext(t.Context(), "/usr/bin/sandbox-exec", append([]string{"-D", "ROOT=" + home, "-p", profile}, args...)...)
				cmd.Dir = home
				cmd.Env = []string{"HOME=" + home, "CFFIXED_USER_HOME=" + home, "TMPDIR=" + home + "/tmp", "CODEX_HOME=" + custom, "PATH=" + home + "/bin", "NO_COLOR=1", "LANG=en_US.UTF-8", "POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off", "DOTNET_EnableDiagnostics=0", "AGENT_SETUP_TEST_NO_JQ_DOWNLOAD=1"}
				return cmd
			}
			stdout, err := command(home+"/bin/codex", "--version").Output()
			must(t, err)
			version := strings.TrimSpace(string(stdout))
			if version == "" {
				t.Fatal("empty codex --version output")
			}
			t.Log(version)
			var cmd *exec.Cmd
			if shell == "bash" {
				cmd = command("/bin/bash", "--noprofile", "--norc", "-s")
				cmd.Stdin = c.command("", key, cliConfiguration()).Stdin
				cmd.Env = append(cmd.Env, "SETUP_ENDPOINT=https://gateway.invalid/")
			} else {
				prefix, err := RenderPowerShellPrefix(RenderPrefixInput{Agent: "codex", Configuration: cliConfiguration(), APIKey: key, APIKeyName: "fixture"})
				must(t, err)
				c.write("setup.ps1", psHarness+prefix+SetupScriptBodies["codex"]["ps1"]+"\nexit $global:LASTEXITCODE\n")
				pwsh, err := exec.LookPath("pwsh")
				must(t, err)
				cmd = command(pwsh, "-NoLogo", "-NoProfile", "-NonInteractive", "-File", home+"/setup.ps1")
			}
			out := runCLI(t, cmd, 0, "Completed Agent Setup")
			if !strings.Contains(out, "already installed") || !strings.Contains(out, version) {
				t.Fatal(out)
			}
			c.absent(".codex/floway-token", ".codex/config.toml")
			if c.read("custom home/floway-token") != key || strings.Contains(c.read("custom home/config.toml"), "synthetic") {
				t.Fatal("unexpected token storage")
			}
			python, err := exec.LookPath("python3")
			must(t, err)
			// Map the persisted TOML fields to the existing batch assertions.
			raw := runCLI(t, command(python, "-I", "-B", "-c", `
import json,sys,tomllib
with open(sys.argv[1],"rb") as f:
    config=tomllib.load(f)
edits=[]
for prefix in ("","features","model_providers.floway"):
    section=config
    for part in prefix.split(".") if prefix else ():
        section=section[part]
    for name,value in section.items():
        if not prefix and name in ("features","model_providers"):
            continue
        edits.append(dict(keyPath=(prefix+"." if prefix else "")+name,mergeStrategy="replace",value=value))
print(json.dumps(dict(method="config/batchWrite",params=dict(edits=edits))))
`, filepath.Join(custom, "config.toml")), 0, "")
			checkCodexBatch(t, raw)
		})
	}
}
