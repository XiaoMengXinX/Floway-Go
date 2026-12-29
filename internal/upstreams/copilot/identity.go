package copilot

import (
	"sync"

	"github.com/google/uuid"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

const (
	ClientID             = "Iv1.b507a08c87ecfe98"
	CopilotVersion       = "0.52.0"
	VSCodeVersion        = "1.124.2"
	EditorVersion        = "vscode/" + VSCodeVersion
	EditorPluginVersion  = "copilot-chat/" + CopilotVersion
	UserAgent            = "GitHubCopilotChat/" + CopilotVersion
	ClaudeAgentUserAgent = "vscode_claude_code/2.1.112 (external, sdk-ts, agent-sdk/0.2.112)"

	identityVSCodeChat      = "vscode-chat"
	identityClaudeCodeProxy = "claude-code-proxy"
	identityModelAccess     = "model-access"
	userAgentLibraryVersion = "electron-fetch"
	integrationID           = "vscode-chat"
)

var (
	randomUUID = uuid.NewString

	editorDeviceIDMu sync.Mutex
	editorDeviceID   string
)

func getEditorDeviceID() string {
	editorDeviceIDMu.Lock()
	defer editorDeviceIDMu.Unlock()
	if editorDeviceID == "" {
		editorDeviceID = randomUUID()
	}
	return editorDeviceID
}

type CopilotHeaderOptions struct {
	Identity        string
	InteractionType *string
	ExtraHeaders    p.Headers
}

func identityHeaders(options CopilotHeaderOptions) p.Headers {
	identity := options.Identity
	if identity == "" {
		identity = identityVSCodeChat
	}
	requestID := randomUUID()
	isClaudeCodeProxy := identity == identityClaudeCodeProxy
	isModelAccess := identity == identityModelAccess

	userAgent := UserAgent
	if isClaudeCodeProxy {
		userAgent = ClaudeAgentUserAgent
	}
	headers := p.Headers{
		p.Plain("editor-version", EditorVersion),
		p.Plain("editor-plugin-version", EditorPluginVersion),
		p.Plain("editor-device-id", getEditorDeviceID()),
		p.Plain("user-agent", userAgent),
		p.Plain("x-github-api-version", apiVersion),
		p.Plain("x-vscode-user-agent-library-version", userAgentLibraryVersion),
		p.Plain("x-request-id", requestID),
		p.Plain("x-agent-task-id", requestID),
	}
	if !isClaudeCodeProxy {
		headers = append(headers, p.Plain("copilot-integration-id", integrationID))
	}
	intent := "conversation-agent"
	interaction := "conversation-agent"
	if isClaudeCodeProxy {
		intent, interaction = "messages-proxy", "messages-proxy"
	} else if isModelAccess {
		intent, interaction = "model-access", "model-access"
	} else if options.InteractionType != nil {
		interaction = *options.InteractionType
	}
	headers = append(headers,
		p.Plain("openai-intent", intent),
		p.Plain("x-interaction-type", interaction),
	)
	for _, header := range options.ExtraHeaders {
		headers = headers.With(header)
	}
	return headers
}

func BuildHeaders(token string, options CopilotHeaderOptions) p.Headers {
	headers := p.Headers{p.Hidden("Authorization", p.NewSecret("Bearer "+token))}
	return append(headers, identityHeaders(options)...)
}

func BuildModelAccessHeaders(token string) []httpx.HeaderLine {
	lines := []httpx.HeaderLine{{Name: "Authorization", Value: "Bearer " + token}}
	for _, header := range identityHeaders(CopilotHeaderOptions{Identity: identityModelAccess}) {
		lines = append(lines, httpx.HeaderLine{Name: header.Name, Value: header.Reveal()})
	}
	return lines
}
