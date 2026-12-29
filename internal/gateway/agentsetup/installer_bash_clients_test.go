//go:build integration

package agentsetup

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type bashClient struct {
	t           *testing.T
	home, agent string
}

func (c bashClient) write(name, contents string) {
	c.t.Helper()
	path := filepath.Join(c.home, name)
	must(c.t, os.MkdirAll(filepath.Dir(path), 0700))
	must(c.t, os.WriteFile(path, []byte(contents), 0700))
}

func (c bashClient) read(name string) string {
	c.t.Helper()
	data, err := os.ReadFile(filepath.Join(c.home, name))
	must(c.t, err)
	return string(data)
}

func (c bashClient) checkJSON(name, want string) {
	c.t.Helper()
	var gotValue, wantValue any
	must(c.t, json.Unmarshal([]byte(c.read(name)), &gotValue))
	must(c.t, json.Unmarshal([]byte(want), &wantValue))
	if !reflect.DeepEqual(gotValue, wantValue) {
		c.t.Errorf("%s = %s, want %s", name, c.read(name), want)
	}
}

func newBashClient(t *testing.T, agent string) bashClient {
	t.Helper()
	c := bashClient{t, t.TempDir(), agent}
	// CLI discovery also tests absolute paths independently of PATH.
	c.write("env.sh", `
function [ {
  if [[ $1 == -x && $2 != "$HOME/"* ]]; then return 1; fi
  builtin [ "$@"
}
unset BASH_ENV
`)
	c.write("bin/timeout", "#!/bin/bash\nshift\nexec \"$@\"\n")
	tools := "awk cat chmod cmp cp date dirname env jq ln mkdir mkfifo mktemp mv readlink rm sleep uname"
	if agent == "pi" {
		tools += " node"
	}
	for _, tool := range strings.Fields(tools) {
		path, err := exec.LookPath(tool)
		must(t, err)
		must(t, os.Symlink(path, filepath.Join(c.home, "bin", tool)))
	}
	c.write("bin/npm", `#!/bin/bash
set -eu
[[ -z ${SETUP_API_KEY+x} ]]
echo "$*" >> "$HOME/installs"
case "$*" in
  'install --global @anthropic-ai/claude-code') cli=claude ;;
  'install --global @openai/codex') cli=codex ;;
  'install --global @earendil-works/pi-coding-agent') cli=pi ;;
  'install --global @oh-my-pi/pi-coding-agent') cli=omp ;;
  *) exit 1 ;;
esac
ln -s "$HOME/cli" "$HOME/bin/$cli"
`)
	c.write("cli", `#!/bin/bash
set -eu
[[ -z ${SETUP_API_KEY+x} && -z ${SETUP_ENDPOINT+x} ]]
echo "$*" >> "$HOME/calls"
case "${0##*/} $*" in
  'claude --version'|'codex --version') echo 2.0.0 ;;
  'omp --version') if [[ -f updated ]]; then echo omp/18.8.4; else echo omp/18.8.3; fi ;;
  'pi --version') if [[ -f updated ]]; then echo 1.1.0; else echo 1.1.0-rc.1; fi ;;
  'pi update --help') echo 'update --self' ;;
  'omp update'|'pi update --self') : > updated ;;
  "omp plugin link $HOME/plugins/floway")
    mkdir -p "$HOME/plugins/node_modules/@floway-dev"
    link="$HOME/plugins/node_modules/@floway-dev/omp"
    [[ -L $link ]] || ln -s "$3" "$link" ;;
  'omp models --no-extensions -e '*)
    [[ -s $4 ]]
    jq -n --arg dir "$HOME" '{agentDir:($dir+"/profile"),pluginsDir:($dir+"/plugins")}' > "$FLOWAY_SETUP_PATHS_FILE" ;;
  'codex app-server --listen stdio://')
    read -r init
    jq -e '.method=="initialize" and .id==1 and .params.clientInfo.name=="codex_cli_rs"' <<< "$init" >/dev/null
    echo '{"id":1,"result":{}}'
    read -r ready
    jq -e '.method=="initialized"' <<< "$ready" >/dev/null
    IFS= read -r batch
    jq -e '.method=="config/batchWrite" and .id==2' <<< "$batch" >/dev/null
    printf '%s\n' "$batch" > batch.json
    echo '{"method":"notice"}'
    if [[ -f reply ]]; then
      echo partial > "${CODEX_HOME:-$HOME/.codex}/config.toml"
      jq -c . reply
      exit 0
    fi
    jq -cn --arg path "${CODEX_HOME:-$HOME/.codex}/config.toml" '{id:2,result:{status:"ok",filePath:$path}}' ;;
  *) exit 1 ;;
esac
`)
	c.write("bin/curl", `#!/bin/bash
set -eu
[[ -z ${SETUP_API_KEY+x} && $6 == -o && $7 == "$HOME/"* && $8 == "$EXPECTED_URL" ]]
cat "$HOME/extension.js" > "$7"
`)
	switch agent {
	case "pi":
		c.write("extension.js", SetupNodePiExtension)
	case "omp":
		c.write("extension.js", SetupNodeOmpExtension)
	}
	return c
}

func (c bashClient) command(provider, key string, config shared.AgentSetupConfiguration) *exec.Cmd {
	c.t.Helper()
	path := "/setup/fixture/" + c.agent + ".js"
	prefix, err := RenderShellPrefix(RenderPrefixInput{Agent: c.agent, APIKey: key, APIKeyName: "fixture", Configuration: config, ExtensionPath: path})
	must(c.t, err)
	endpoint := "https://" + provider + "gateway.invalid"
	cmd := exec.CommandContext(c.t.Context(), "/bin/bash", "--noprofile", "--norc", "-s")
	cmd.Stdin = strings.NewReader(prefix + SetupScriptBodies[c.agent]["sh"])
	cmd.Dir = c.home
	cmd.Env = []string{
		"HOME=" + c.home, "TMPDIR=" + c.home,
		"PATH=" + c.home + "/bin", "BASH_ENV=" + c.home + "/env.sh",
		"SETUP_ENDPOINT=" + endpoint + "/", "EXPECTED_URL=" + endpoint + path,
		"AGENT_SETUP_TEST_NO_JQ_DOWNLOAD=1",
	}
	return cmd
}

func (c bashClient) run(provider, key string, configure func(*jsonx.Object)) {
	c.t.Helper()
	config := shared.DefaultAgentSetupConfiguration("fixture")
	name := c.agent
	if name == "claude" {
		name = "claudeCode"
	}
	options, _ := config.Object(name)
	if provider != "" {
		options.Set("provider", provider)
	}
	configure(options)
	cmd := c.command(provider, key, config)
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), "Completed Agent Setup") || strings.Contains(string(output), key) {
		c.t.Fatalf("%s setup: %v\n%s", c.agent, err, output)
	}
	if strings.Count(c.read("installs"), "\n") != 1 {
		c.t.Fatalf("unexpected installs: %s", c.read("installs"))
	}
}

func TestInstallerBashClaude(t *testing.T) {
	c := newBashClient(t, "claude")
	const file = ".claude/settings.json"
	c.write(file, claudeOriginal)
	c.run("", "synthetic'$key", func(o *jsonx.Object) {
		configureClaude(o, 365)
		o.Set("defaultHaikuModel", "haiku")
	})
	c.checkJSON(file, claudeExpected("https://gateway.invalid/", 365, `,"ANTHROPIC_DEFAULT_HAIKU_MODEL":"haiku"`))
	for range 2 {
		c.run("", "rotated-key", func(o *jsonx.Object) { o.Set("modelDiscovery", false) })
		c.checkJSON(file, `{"theme":"dark","permissions":{"allow":["Read"]},"env":{"KEEP":"yes","ANTHROPIC_AUTH_TOKEN":"rotated-key","ANTHROPIC_BASE_URL":"https://gateway.invalid/"},"attribution":{"extra":1}}`)
	}
}

func TestInstallerBashCodex(t *testing.T) {
	c := newBashClient(t, "codex")
	c.write(".codex/auth.json", `{"account":"fixture"}`)
	for _, key := range []string{"first-key", "second-key", "second-key"} {
		c.write("batch.json", "")
		c.run("", key, func(o *jsonx.Object) { o.Set("model", "gpt-5-codex"); o.Set("reasoningEffort", "high") })
		if c.read(".codex/floway-token") != key || strings.Contains(c.read("batch.json"), key) {
			t.Fatal("unexpected provider token storage")
		}
		c.checkJSON(".codex/auth.json", `{"account":"fixture"}`)
		checkCodexBatch(t, c.read("batch.json"))
	}
}

func TestInstallerBashProviders(t *testing.T) {
	for _, agent := range []string{"pi", "omp"} {
		t.Run(agent, func(t *testing.T) {
			c := newBashClient(t, agent)
			if agent == "omp" {
				c.write("profile/config.yaml", "theme: dark\nretry:\n  enabled: true # keep\n")
				c.write("plugins/omp-plugins.lock.json", `{"plugins":{"other":{}},"settings":{"other":{"keep":true}}}`)
			} else {
				c.write(".pi/agent/settings.json", "{\n// keep\n\"theme\":\"dark\"\n}\n")
			}
			configure := func(o *jsonx.Object) {
				o.Set("model", "model-a")
				retry, _ := o.Object("retry")
				retry.Set("enabled", false)
				retry.Set("maxRetries", jsonx.Int(0))
				if agent == "pi" {
					o.Set("thinkingLevel", "high")
				}
			}
			c.run("alpha", "alpha-key", configure)
			c.run("beta", "old-key", configure)
			for range 2 {
				c.run("beta", "!beta$key", configure)
				if agent == "pi" {
					c.checkJSON(".pi/agent/floway.json", `{"connections":[{"provider":"alpha","endpoint":"https://alphagateway.invalid"},{"provider":"beta","endpoint":"https://betagateway.invalid"}]}`)
					c.checkJSON(".pi/agent/auth.json", `{"alpha":{"type":"api_key","key":"alpha-key"},"beta":{"type":"api_key","key":"$!beta$$key"}}`)
					settings := c.read(".pi/agent/settings.json")
					if !strings.Contains(settings, "// keep") || c.read(".pi/agent/extensions/floway.js") != SetupNodePiExtension {
						t.Fatal("lost Pi comment or extension")
					}
					var got, want any
					must(t, json.Unmarshal([]byte(strings.Replace(settings, "// keep", "", 1)), &got))
					must(t, json.Unmarshal([]byte(`{"theme":"dark","defaultProvider":"beta","defaultModel":"model-a","defaultThinkingLevel":"high","retry":{"enabled":false,"maxRetries":0}}`), &want))
					if !reflect.DeepEqual(got, want) {
						t.Errorf("Pi settings: %s", settings)
					}
				} else {
					c.checkJSON("plugins/omp-plugins.lock.json", `{"plugins":{"other":{}},"settings":{"other":{"keep":true},"@floway-dev/omp":{"connections":[{"provider":"alpha","endpoint":"https://alphagateway.invalid","apiKey":"alpha-key"},{"provider":"beta","endpoint":"https://betagateway.invalid","apiKey":"!beta$key"}]}}}`)
					c.checkJSON("plugins/floway/package.json", `{"name":"@floway-dev/omp","version":"1.0.0","type":"module","omp":{"extensions":["index.js"]}}`)
					if c.read("plugins/node_modules/@floway-dev/omp/index.js") != SetupNodeOmpExtension {
						t.Fatal("unexpected OMP extension")
					}
					if got := c.read("profile/config.yaml"); got != "theme: dark\nretry:\n  enabled: false # keep\n  maxRetries: 0\nmodelRoles:\n  default: \"beta/model-a\"\n" {
						t.Errorf("OMP config: %q", got)
					}
				}
			}
			calls := c.read("calls")
			update := "update\n"
			if agent == "pi" {
				update = "update --help\nupdate --self\n"
			}
			if !strings.HasPrefix(calls, "--version\n"+update+"--version\n") || strings.Count(calls, "--version\n") != 5 {
				t.Errorf("unexpected upgrade sequence: %s", calls)
			}
		})
	}
}
