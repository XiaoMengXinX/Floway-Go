package shared

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

var HostServerModuleSpecifiers = []string{
	"@floway-dev/gateway-data-plane/pipeline-stages",
	"@floway-dev/gateway-repo",
	"@floway-dev/gateway-runtime",
	"@floway-dev/http",
	"@floway-dev/json-shared",
	"@floway-dev/pipeline",
	"@floway-dev/platform",
	"@floway-dev/plugin-contracts",
	"@floway-dev/pricing",
	"@floway-dev/protocols/anthropic-messages",
	"@floway-dev/protocols/common",
	"@floway-dev/protocols/decision",
	"@floway-dev/protocols/gemini-generate-content",
	"@floway-dev/protocols/openai-alpha-search",
	"@floway-dev/protocols/openai-audio",
	"@floway-dev/protocols/openai-chat-completions",
	"@floway-dev/protocols/openai-completions",
	"@floway-dev/protocols/openai-embeddings",
	"@floway-dev/protocols/openai-images",
	"@floway-dev/protocols/openai-responses",
	"@floway-dev/protocols/rerank",
	"@floway-dev/translate",
	"@floway-dev/translate/decision",
	"@floway-dev/translate/images",
	"@floway-dev/translate/lowering",
	"@floway-dev/translate/rerank",
	"@floway-dev/upstream",
	"@floway-dev/upstream/client-profiles",
	"@floway-dev/upstream-control-plane",
	"@floway-dev/upstream-shared",
	"hono",
	"hono/client",
	"zod",
}

var HostWebModuleSpecifiers = []string{
	"@floway-dev/plugin-contracts",
	"@floway-dev/pricing",
	"@floway-dev/upstream-shared",
	"@floway-dev/upstream-web",
	"@floway-dev/web-i18n",
	"@floway-dev/web-lib",
	"@floway-dev/web-ui",
	"@floway-dev/web-ui/markdown",
	"@floway-dev/web-winui",
	"hono/client",
	"react",
	"react/jsx-runtime",
	"react-dom",
	"react-hook-form",
	"zod",
}

func GetHostModuleLevel(side, specifier string) string {
	if side == "server" {
		switch specifier {
		case "@floway-dev/gateway-repo", "@floway-dev/gateway-runtime", "@floway-dev/http", "@floway-dev/platform":
			return "internal"
		}
		if slices.Contains(HostServerModuleSpecifiers, specifier) {
			return "standard"
		}
	} else if side == "web" && slices.Contains(HostWebModuleSpecifiers, specifier) {
		return "standard"
	}
	return ""
}

func IsInternalHostModule(side, specifier string) bool {
	return GetHostModuleLevel(side, specifier) == "internal"
}

func IsInternalHostModuleDeclared(manifest *jsonx.Object, side, specifier string) bool {
	permissions, _ := manifest.Object("internalHostModules")
	modules, _ := permissions.Array(side)
	return slices.Contains(modules.Items(), any(specifier))
}
