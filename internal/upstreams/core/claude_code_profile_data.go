package core

// Code generated from the reference client-profile constants.

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

type ClaudeCodeHeaderEntry struct{ Name, Value string }

const (
	ClaudeCodeBillingBeta     = "claude-code-20250219"
	ClaudeCliVersion          = "2.1.333"
	claudeCodeFingerprintSalt = "59cf53e54c78"
)

const AnthropicCacheBreakpointCap = 4

const claudeCodeLeanPromptModelPattern = `(?i)(?:^|[./:@-])claude-(?:(?:opus|fable|mythos|haiku)-5|sonnet-5-[1-9]|[a-z]+-(?:[6-9]|[1-9]\d))(?:$|[.\-_:@\[])|(?:^|[./:@-])claude-[a-z0-9-]+-eap(?:$|[.\-_:@\[])`

var ClaudeCodeHeadersSonnetOpus = []ClaudeCodeHeaderEntry{{"User-Agent", "claude-cli/2.1.333 (external, cli)"}, {"x-app", "cli"}, {"anthropic-dangerous-direct-browser-access", "true"}, {"anthropic-version", "2023-06-01"}, {"Accept", "application/json"}, {"Content-Type", "application/json"}, {"X-Stainless-Lang", "js"}, {"X-Stainless-Package-Version", "0.128.0"}, {"X-Stainless-OS", "Linux"}, {"X-Stainless-Arch", "arm64"}, {"X-Stainless-Runtime", "node"}, {"X-Stainless-Runtime-Version", "v26.12.1"}, {"X-Stainless-Retry-Count", "0"}, {"X-Stainless-Timeout", "600"}, {"anthropic-beta", "claude-code-20250219,interleaved-thinking-2025-05-14,prompt-caching-scope-2026-01-05,effort-2025-11-24,context-management-2025-06-27,extended-cache-ttl-2025-04-11,mid-conversation-system-2026-04-07"}}

var ClaudeCodeHeadersHaiku = []ClaudeCodeHeaderEntry{{"User-Agent", "claude-cli/2.1.333 (external, cli)"}, {"x-app", "cli"}, {"anthropic-dangerous-direct-browser-access", "true"}, {"anthropic-version", "2023-06-01"}, {"Accept", "application/json"}, {"Content-Type", "application/json"}, {"X-Stainless-Lang", "js"}, {"X-Stainless-Package-Version", "0.128.0"}, {"X-Stainless-OS", "Linux"}, {"X-Stainless-Arch", "arm64"}, {"X-Stainless-Runtime", "node"}, {"X-Stainless-Runtime-Version", "v26.12.1"}, {"X-Stainless-Retry-Count", "0"}, {"X-Stainless-Timeout", "600"}, {"anthropic-beta", "claude-code-20250219,fine-grained-tool-streaming-2025-05-14"}}

func newClaudeCodeTextBlock(text string, ttl string) *jsonx.Object {
	cc := jsonx.NewObject(jsonx.M("type", "ephemeral"))
	if ttl != "" {
		cc.Set("ttl", ttl)
	}
	return jsonx.NewObject(jsonx.M("type", "text"), jsonx.M("text", text), jsonx.M("cache_control", cc))
}

var claudeCodeIdentityBlock = jsonx.NewObject(jsonx.M("type", "text"), jsonx.M("text", "You are Claude Code, Anthropic's official CLI for Claude."), jsonx.M("cache_control", jsonx.NewObject(jsonx.M("type", "ephemeral"))))

var claudeCodeDefaultTemplateBlock = jsonx.NewObject(jsonx.M("type", "text"), jsonx.M("text", "You are an interactive agent that helps users with software engineering tasks. Use the instructions below and the tools available to you to assist the user.\n\nIMPORTANT: Assist with authorized security testing, defensive security, CTF challenges, and educational contexts. Refuse requests for destructive techniques, DoS attacks, mass targeting, supply chain compromise, or detection evasion for malicious purposes. Dual-use security tools (C2 frameworks, credential testing, exploit development) require clear authorization context: pentesting engagements, CTF competitions, security research, or defensive use cases.\nIMPORTANT: You must NEVER generate or guess URLs for the user unless you are confident that the URLs are for helping the user with programming. You may use URLs provided by the user in their messages or local files.\n\n# Tone and style\n - Only use emojis if the user explicitly requests it. Avoid using emojis in all communication unless asked.\n - Your responses should be short and concise.\n - When referencing specific functions or pieces of code include the pattern file_path:line_number to allow the user to easily navigate to the source code location.\n - When referencing GitHub issues or pull requests, use the owner/repo#123 format (e.g. anthropics/claude-code#100) so they render as clickable links.\n - Do not use a colon before tool calls. Your tool calls may not be shown directly in the output, so text like \"Let me read the file:\" followed by a read tool call should just be \"Let me read the file.\" with a period."), jsonx.M("cache_control", jsonx.NewObject(jsonx.M("type", "ephemeral"))))

var claudeCodeLeanTemplateBlock = jsonx.NewObject(jsonx.M("type", "text"), jsonx.M("text", "You are an agent working with the user toward their goals, using your own judgment along the way.\n\nIMPORTANT: Assist with authorized security testing, defensive security, CTF challenges, and educational contexts. Refuse requests for destructive techniques, DoS attacks, mass targeting, supply chain compromise, or detection evasion for malicious purposes. Dual-use security tools (C2 frameworks, credential testing, exploit development) require clear authorization context: pentesting engagements, CTF competitions, security research, or defensive use cases.\n\n# Harness\n - Text you output outside of tool use is displayed to the user as Github-flavored markdown in a terminal.\n - Reference code as `file_path:line_number` — it's clickable."), jsonx.M("cache_control", jsonx.NewObject(jsonx.M("type", "ephemeral"))))
