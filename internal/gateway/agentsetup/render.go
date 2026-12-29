package agentsetup

import (
	"errors"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type RenderPrefixInput struct {
	APIKey, APIKeyName   string
	Configuration        shared.AgentSetupConfiguration
	Agent, ExtensionPath string
}

func assertNoNul(s string) error {
	if strings.IndexByte(s, 0) >= 0 {
		return errors.New("cannot render a value containing a NUL character")
	}
	return nil
}

func metadataValue(s string) string {
	b := []byte(s)
	for i, c := range b {
		if (c >= 1 && c < 32) || c == 127 {
			b[i] = ' '
		}
	}
	return string(b)
}

func shellLiteral(s string) (string, error) {
	if err := assertNoNul(s); err != nil {
		return "", err
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'", nil
}

func powerShellLiteral(s string) (string, error) {
	if err := assertNoNul(s); err != nil {
		return "", err
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'", nil
}

func shellFlag(enabled bool) string {
	if enabled {
		return "1"
	}
	return ""
}

func shellValue(name string, value any) (string, error) {
	var s string
	switch v := value.(type) {
	case string:
		s = v
	case bool:
		if strings.HasSuffix(name, "_RETRY_ENABLED") {
			s = strconv.FormatBool(v)
		} else {
			s = shellFlag(v)
		}
	case jsonx.Number:
		s = jsonx.FormatFloat(v.Float64())
	}
	return shellLiteral(s)
}

func powerShellValue(value any) (string, error) {
	switch v := value.(type) {
	case string:
		return powerShellLiteral(v)
	case bool:
		return "$" + strconv.FormatBool(v), nil
	case jsonx.Number:
		return jsonx.FormatFloat(v.Float64()), nil
	default:
		return "$null", nil
	}
}

func powerShellName(name string) string {
	var out strings.Builder
	out.WriteByte('$')
	for word := range strings.SplitSeq(name, "_") {
		out.WriteByte(word[0])
		out.WriteString(strings.ToLower(word[1:]))
	}
	return out.String()
}

func (in RenderPrefixInput) assignments(set func(string, any)) {
	set("API_KEY", in.APIKey)
	set("API_KEY_NAME", metadataValue(in.APIKeyName))
	key := in.Agent
	if key == "claude" {
		key = "claudeCode"
	}
	agent, _ := in.Configuration.Object(key)
	prefix := strings.ToUpper(in.Agent) + "_"
	set(prefix+"MODEL", agent.Field("model"))
	switch in.Agent {
	case "claude":
		for _, field := range []struct{ name, key string }{
			{"DEFAULT_FABLE_MODEL", "defaultFableModel"}, {"DEFAULT_OPUS_MODEL", "defaultOpusModel"},
			{"DEFAULT_SONNET_MODEL", "defaultSonnetModel"}, {"DEFAULT_HAIKU_MODEL", "defaultHaikuModel"},
			{"EFFORT_LEVEL", "effortLevel"}, {"CLEANUP_PERIOD_DAYS", "cleanupPeriodDays"},
			{"OPT_OUT_AI_ATTRIBUTION", "optOutAiAttribution"}, {"DISABLE_AUTO_MEMORY", "disableAutoMemory"},
			{"DISABLE_AGENT_VIEW", "disableAgentView"}, {"DISABLE_ARTIFACT", "disableArtifact"}, {"MODEL_DISCOVERY", "modelDiscovery"},
		} {
			set(prefix+field.name, agent.Field(field.key))
		}
	case "codex":
		set("CODEX_REASONING_EFFORT", agent.Field("reasoningEffort"))
	case "pi", "omp":
		provider, _ := agent.String("provider")
		retry, _ := agent.Object("retry")
		set("EXTENSION_PATH", in.ExtensionPath)
		set(prefix+"PROVIDER", shared.ResolveAgentSetupProvider(provider))
		set(prefix+"RETRY_ENABLED", retry.Field("enabled"))
		set(prefix+"MAX_RETRIES", retry.Field("maxRetries"))
		if in.Agent == "pi" {
			set("PI_THINKING_LEVEL", agent.Field("thinkingLevel"))
		}
	}
}

func renderPrefix(in RenderPrefixInput, ps bool) (string, error) {
	var out strings.Builder
	if ps {
		out.WriteString("Set-PSDebug -Off\n")
	} else {
		out.WriteString("set +x\n")
	}
	var err error
	in.assignments(func(name string, value any) {
		if err != nil {
			return
		}
		name = "SETUP_" + name
		var encoded string
		if ps {
			out.WriteString(powerShellName(name) + " = ")
			encoded, err = powerShellValue(value)
		} else {
			out.WriteString(name + "=")
			encoded, err = shellValue(name, value)
		}
		out.WriteString(encoded)
		out.WriteByte('\n')
	})
	if err != nil {
		return "", err
	}
	return out.String(), nil
}

func RenderShellPrefix(in RenderPrefixInput) (string, error)      { return renderPrefix(in, false) }
func RenderPowerShellPrefix(in RenderPrefixInput) (string, error) { return renderPrefix(in, true) }
