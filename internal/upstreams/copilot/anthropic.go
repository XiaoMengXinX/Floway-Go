package copilot

import (
	"cmp"
	"crypto/sha256"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	am "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func mapIfChanged(o *j.Object, key string, fn func(*j.Object) *j.Object) *j.Object {
	list := array(o, key)
	var out *j.Array
	for i, v := range list.All() {
		item := obj(v)
		if next := fn(item); next != item {
			if out == nil {
				out = list.ShallowCopy()
			}
			out.Set(i, next)
		}
	}
	if out == nil {
		return o
	}
	return with(o, key, out)
}

func StripKnownSpeed(body *j.Object) (*j.Object, bool) {
	s := text(body, "speed")
	if s == "fast" || s == "standard" {
		return without(body, "speed"), s == "fast"
	}
	return body, false
}

func cacheable(b *j.Object) bool {
	switch text(b, "type") {
	case "text", "image", "tool_use", "tool_result":
		return true
	}
	return false
}

func ApplyTopLevelCacheControl(body *j.Object) *j.Object {
	cc := body.Field("cache_control")
	if cc == j.Undefined {
		return body
	}
	out := without(body, "cache_control")
	messages := array(body, "messages")
	for i := messages.Len() - 1; i >= 0; i-- {
		m := obj(messages.At(i))
		var blocks *j.Array
		if t, ok := m.Text("content"); ok {
			blocks = j.NewArray(j.NewObject(j.M("type", "text"), j.M("text", t), j.M("cache_control", cc)))
		} else {
			content := array(m, "content")
			for k := content.Len() - 1; k >= 0; k-- {
				b := obj(content.At(k))
				if !cacheable(b) {
					continue
				}
				if b.Field("cache_control") != j.Undefined {
					return out
				}
				blocks = content.ShallowCopy()
				blocks.Set(k, with(b, "cache_control", cc))
				break
			}
		}
		if blocks != nil {
			next := messages.ShallowCopy()
			next.Set(i, with(m, "content", blocks))
			out.Set("messages", next)
			break
		}
	}
	return out
}

func stripExtensions(b *j.Object) *j.Object {
	cc := child(b, "cache_control")
	if !cc.Has("ttl") && !cc.Has("scope") {
		return b
	}
	next := cc.ShallowCopy()
	next.Delete("ttl")
	next.Delete("scope")
	if next.Len() == 0 {
		return without(b, "cache_control")
	}
	return with(b, "cache_control", next)
}

func stripContent(b *j.Object) *j.Object {
	b = stripExtensions(b)
	if b.Field("type") == "tool_result" {
		b = mapIfChanged(b, "content", stripExtensions)
	}
	return b
}

func StripCacheControlExtensions(body *j.Object) (*j.Object, error) {
	if body.Field("tools") == nil {
		return nil, j.TypeErrorf("Cannot read properties of null (reading 'map')")
	}
	body = mapIfChanged(body, "system", stripExtensions)
	body = mapIfChanged(body, "tools", stripExtensions)
	return mapIfChanged(body, "messages", func(m *j.Object) *j.Object { return mapIfChanged(m, "content", stripContent) }), nil
}

func StripEagerInputStreaming(body *j.Object) *j.Object {
	return mapIfChanged(body, "tools", func(t *j.Object) *j.Object { return without(t, "eager_input_streaming") })
}

func thinkingEnabled(t *j.Object) bool {
	return t.Field("type") == "enabled" || t.Field("type") == "adaptive"
}

func ThinkingDisplay(body *j.Object, id string) string {
	t := child(body, "thinking")
	if thinkingEnabled(t) && t.Field("display") != j.Undefined {
		switch d := text(t, "display"); d {
		case "omitted", "full", "summarized":
			return d
		}
		return ""
	}
	if versionAtLeast(parseClaudeVersion(id), 4, 7) {
		return "omitted"
	}
	return "summarized"
}

func PromoteThinkingDisplay(body *j.Object, id string) (*j.Object, bool) {
	t := child(body, "thinking")
	if !thinkingEnabled(t) {
		return body, false
	}
	d := ThinkingDisplay(body, id)
	if d != "summarized" && d != "omitted" {
		return body, false
	}
	return with(body, "thinking", with(t, "display", "summarized")), d == "omitted"
}

func OmitThinkingText(event *j.Object) (*j.Object, error) {
	switch text(event, "type") {
	case "content_block_start":
		block := event.Field("content_block")
		if err := propertyReadFailure(block, "type"); err != nil {
			return nil, err
		}
		if obj(block).Field("type") == "thinking" {
			return with(event, "content_block", with(obj(block), "thinking", "")), nil
		}
	case "content_block_delta":
		delta := event.Field("delta")
		if err := propertyReadFailure(delta, "type"); err != nil {
			return nil, err
		}
		if obj(delta).Field("type") == "thinking_delta" {
			return nil, nil
		}
	}
	return event, nil
}

const (
	interleavedBeta = "interleaved-thinking-2025-05-14"
	contextBeta     = "context-management-2025-06-27"
)

var allowedBetas = []string{interleavedBeta, contextBeta, "advanced-tool-use-2025-11-20"}

func NormalizeAnthropicBeta(betas []string, body *j.Object) []string {
	out := []string{}
	for _, b := range betas {
		if slices.Contains(allowedBetas, b) && !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	t := child(body, "thinking")
	budget := t.Field("budget_tokens")
	if len(betas) == 0 && t.Field("type") == "enabled" && budget != nil && budget != j.Undefined && budget != false && budget != "" && (!j.IsNumber(budget) || number(t, "budget_tokens") != 0) {
		out = append(out, interleavedBeta)
	}
	if body.Field("context_management") != j.Undefined && !slices.Contains(out, contextBeta) {
		out = append(out, contextBeta)
	}
	return out
}

const (
	compactGuard   = "CRITICAL: Respond with TEXT ONLY. Do NOT call any tools."
	compactSummary = "Your task is to create a detailed summary of the conversation so far"
)

var compactSections = []string{"Pending Tasks:", "Current Work:"}
var compactSystem = []string{"You are a helpful AI assistant tasked with summarizing conversations", "You are an anchored context summarization assistant for coding sessions."}
var compactContinue = []string{"This session is being continued from a previous conversation that ran out of context. The summary below covers the earlier portion of the conversation.", "Continue if you have next steps, or stop and ask for clarification if you are unsure how to proceed.", "The previous request exceeded the provider's size limit due to large media attachments. The conversation was compacted and media files were removed from context."}

func last(a *j.Array) *j.Object {
	if a.Len() == 0 {
		return nil
	}
	return obj(a.At(a.Len() - 1))
}

func lastUserText(m *j.Object) string {
	if m.Field("role") != "user" {
		return ""
	}
	if s, ok := m.String("content"); ok {
		return s
	}
	var parts []string
	for _, v := range array(m, "content").All() {
		b := obj(v)
		s := text(b, "text")
		if b.Field("type") == "text" && s != "" && !strings.HasPrefix(s, "<system-reminder>") {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n\n")
}

func hasPrefix(s string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(s, p) })
}

func ClassifyAnthropicCompact(body *j.Object) string {
	s := lastUserText(last(array(body, "messages")))
	if strings.Contains(s, compactGuard) && strings.Contains(s, compactSummary) && slices.ContainsFunc(compactSections, func(v string) bool { return strings.Contains(s, v) }) {
		return "compact-request"
	}
	if hasPrefix(s, compactContinue) {
		return "auto-continue"
	}
	if hasPrefix(text(body, "system"), compactSystem) {
		return "compact-request"
	}
	for _, v := range array(body, "system").All() {
		if hasPrefix(text(obj(v), "text"), compactSystem) {
			return "compact-request"
		}
	}
	return ""
}

func AnthropicInitiator(messages *j.Array) string {
	m := last(messages)
	if m.Field("role") != "user" {
		return "agent"
	}
	content := array(m, "content")
	if content == nil {
		return "user"
	}
	for _, v := range content.All() {
		if obj(v).Field("type") != "tool_result" {
			return "user"
		}
	}
	return "agent"
}

func hasPart(content *j.Array, kind string) bool {
	for _, v := range content.All() {
		if obj(v).Field("type") == kind {
			return true
		}
	}
	return false
}

func AnthropicMessagesHaveImage(messages *j.Array) bool {
	for _, m := range messages.All() {
		for _, v := range array(obj(m), "content").All() {
			b := obj(v)
			if b.Field("type") == "image" || b.Field("type") == "tool_result" && hasPart(array(b, "content"), "image") {
				return true
			}
		}
	}
	return false
}

func wireHeaders(initiator string, vision bool) p.Headers {
	h := p.Headers{p.Plain("x-initiator", initiator)}
	if vision {
		h = append(h, p.Plain("copilot-vision-request", "true"))
	}
	return h
}

func AnthropicCountTokensHeaders(body *j.Object) p.Headers {
	a := array(body, "messages")
	return wireHeaders(AnthropicInitiator(a), AnthropicMessagesHaveImage(a))
}

func AnthropicMessagesHeaders(payload, wire *j.Object) p.Headers {
	kind := ClassifyAnthropicCompact(payload)
	h := AnthropicCountTokensHeaders(wire)
	if kind != "" {
		h[0] = p.Plain("x-initiator", "agent")
	}
	if kind == "compact-request" {
		h = append(h, p.Plain("x-interaction-type", "conversation-compaction"))
	}
	return h
}

var (
	legacySafetyIdentifier = regexp.MustCompile(`user_([^_]+)_account`)
	legacySessionID        = regexp.MustCompile("_session_([^\n\r\u2028\u2029]+)$")
)

type ClaudeCodeMetadata struct {
	SafetyIdentifier string
	SessionID        string
}

func jsonStringField(o *j.Object, key string) string {
	if o == nil {
		return ""
	}
	value, ok := o.String(key)
	if !ok || value == "" {
		return ""
	}
	return value
}

func ParseUserIDMetadata(raw string) ClaudeCodeMetadata {
	if raw == "" {
		return ClaudeCodeMetadata{}
	}
	safety := ""
	if match := legacySafetyIdentifier.FindStringSubmatch(raw); match != nil {
		safety = match[1]
	}
	session := ""
	if match := legacySessionID.FindStringSubmatch(raw); match != nil {
		session = match[1]
	}
	var parsed *j.Object
	if safety == "" || session == "" {
		if value, err := zodx.ParseJSON(raw); err == nil {
			parsed = obj(value)
		}
	}
	if safety == "" {
		safety = cmp.Or(jsonStringField(parsed, "device_id"), jsonStringField(parsed, "account_uuid"))
	}
	if session == "" {
		session = jsonStringField(parsed, "session_id")
	}
	return ClaudeCodeMetadata{SafetyIdentifier: safety, SessionID: session}
}

func SessionInteractionID(session string) string {
	hash := sha256.Sum256([]byte(j.ToWellFormed(session)))
	var id uuid.UUID
	copy(id[:], hash[:])
	id[6] = id[6]&15 | 64
	id[8] = id[8]&63 | 128
	return id.String()
}

var upstreamRejectsClaudeAgentIdentity = []string{"claude-opus-4-8"}

func isClaudeAgentIdentityRejected(upstreamModelID string) bool {
	publicID := PublicModelID(upstreamModelID)
	for _, rejected := range upstreamRejectsClaudeAgentIdentity {
		if publicID == rejected || strings.HasPrefix(publicID, rejected+"-") {
			return true
		}
	}
	return false
}

func ApplyAnthropicClaudeCodeIdentityHeaders(headers p.Headers, upstreamModelID, userID string) p.Headers {
	metadata := ParseUserIDMetadata(userID)
	next := headers
	if metadata.SessionID != "" {
		next = next.With(p.Plain("x-interaction-id", SessionInteractionID(metadata.SessionID)))
	}
	useClaudeCodeProxy := !isClaudeAgentIdentityRejected(upstreamModelID) &&
		metadata.SafetyIdentifier != "" && metadata.SessionID != ""
	if useClaudeCodeProxy {
		next = next.With(p.Plain("user-agent", ClaudeAgentUserAgent))
		next = next.Without("copilot-integration-id")
		next = next.With(p.Plain("openai-intent", "messages-proxy"))
		next = next.With(p.Plain("x-interaction-type", "messages-proxy"))
	}
	return next
}

func contextErrorText(s string) bool {
	return strings.Contains(s, "Request body is too large for model context window") || strings.Contains(s, "context_length_exceeded")
}

func invalidRequest(msg string, h p.Headers) core.OperationResult {
	return core.ProtocolErrorResult(400, j.NewObject(j.M("type", "error"), j.M("error", j.NewObject(j.M("type", "invalid_request_error"), j.M("message", msg)))), h)
}

func RewriteContextWindowError(e *core.OperationError) *core.OperationError {
	var match bool
	switch e.Kind {
	case core.FailureProtocol:
		detail := child(obj(e.Protocol), "error")
		match = contextErrorText(text(detail, "message")) || contextErrorText(text(detail, "type"))
	case core.FailureRaw:
		match = contextErrorText(core.FormatBodySnippet(e.Body, core.SnippetChars))
	}
	if !match {
		return nil
	}
	return core.OperationErrorOf(invalidRequest(am.PromptTooLongMessage, e.Head.Headers))
}
