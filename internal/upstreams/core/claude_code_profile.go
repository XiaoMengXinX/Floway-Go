package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const (
	claudeCodeSyntheticAck        = "Understood. I will follow these instructions."
	claudeCodeFingerprintMaxIndex = 20
	FingerprintPrefixChars        = claudeCodeFingerprintMaxIndex + 1
)

var (
	claudeCodeLeanPromptModelRe  = regexp.MustCompile(strings.TrimPrefix(claudeCodeLeanPromptModelPattern, "(?i)"))
	claudeCodeFingerprintIndices = [...]int{4, 7, 20}
)

func claudeCodeIsNullish(v jsonx.Value) bool { return v == nil || v == jsonx.Undefined }

func jsTruthy(v jsonx.Value) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case jsonx.Number:
		f := x.Float64()
		return f != 0 && !math.IsNaN(f)
	}
	return v != jsonx.Undefined
}

func claudeCodeTextNonEmpty(v jsonx.Value) bool {
	return jsonx.IsText(v) && jsonx.IsTextNonEmpty(v)
}

// webHeaders builds the merged, lower-case view a Web Headers object gives to
// a list of plain header entries.
func webHeaders(entries [][2]string) map[string]string {
	headers := make(map[string]string, len(entries))
	for _, entry := range entries {
		name := strings.ToLower(entry[0])
		value := strings.Trim(entry[1], "\t\n\r ")
		if previous, ok := headers[name]; ok {
			if value == "" {
				continue
			}
			if previous == "" {
				headers[name] = value
			} else {
				headers[name] = previous + ", " + value
			}
			continue
		}
		headers[name] = value
	}
	return headers
}

func claudeCodeHeadersFromPipeline(headers pipeline.Headers) (map[string]string, error) {
	entries, err := headers.PlainEntries()
	if err != nil {
		return nil, err
	}
	lines := make([]httpx.HeaderLine, len(entries))
	for i, e := range entries {
		lines[i] = httpx.HeaderLine{Name: e[0], Value: e[1]}
	}
	if err := httpx.ValidateRequestHeaders(lines); err != nil {
		return nil, err
	}
	return webHeaders(entries), nil
}

func PickClaudeCodeHeaders(modelID string) []ClaudeCodeHeaderEntry {
	if strings.Contains(modelID, "haiku") {
		return ClaudeCodeHeadersHaiku
	}
	return ClaudeCodeHeadersSonnetOpus
}

// ClaudeCodeReshapedHeadersOptions configures buildClaudeCodeReshapedHeaders.
type ClaudeCodeReshapedHeadersOptions struct {
	AnthropicBeta           []string
	StripBillingAttribution bool
	SessionID               string
}

// BuildClaudeCodeReshapedHeaders builds the wire headers for a reshaped request.
func BuildClaudeCodeReshapedHeaders(modelID string, options ClaudeCodeReshapedHeadersOptions) pipeline.Headers {
	var lines pipeline.Headers
	for _, entry := range PickClaudeCodeHeaders(modelID) {
		if strings.ToLower(entry.Name) == "anthropic-beta" {
			seen := map[string]bool{}
			var merged []string
			tokens := append(strings.Split(entry.Value, ","), options.AnthropicBeta...)
			for _, token := range tokens {
				trimmed := jsonx.Trim(token)
				if trimmed == "" {
					continue
				}
				if options.StripBillingAttribution && trimmed == ClaudeCodeBillingBeta {
					continue
				}
				if seen[trimmed] {
					continue
				}
				seen[trimmed] = true
				merged = append(merged, trimmed)
			}
			if len(merged) > 0 {
				lines = append(lines, pipeline.Plain(entry.Name, strings.Join(merged, ",")))
			}
			continue
		}
		lines = append(lines, pipeline.Plain(entry.Name, entry.Value))
	}
	if options.SessionID != "" {
		lines = append(lines, pipeline.Plain("x-claude-code-session-id", options.SessionID))
	}
	return lines
}

func isLeanPromptModel(modelID string) bool {
	return claudeCodeLeanPromptModelRe.MatchString(strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 32
		}
		return r
	}, modelID))
}

// IsLeanPromptModel reports whether modelID selects the lean system template.
func IsLeanPromptModel(modelID string) bool { return isLeanPromptModel(modelID) }

func pickDefaultTemplateBlock(modelID string) *jsonx.Object {
	if isLeanPromptModel(modelID) {
		return claudeCodeLeanTemplateBlock
	}
	return claudeCodeDefaultTemplateBlock
}

// PickDefaultTemplateBlock returns the system prompt block selected by modelID.
func PickDefaultTemplateBlock(modelID string) *jsonx.Object {
	return pickDefaultTemplateBlock(modelID)
}

// The system blocks that client-profiles exposes to host plugins.
var (
	ClaudeCodeIdentityBlock        = claudeCodeIdentityBlock
	ClaudeCodeDefaultTemplateBlock = claudeCodeDefaultTemplateBlock
	ClaudeCodeLeanTemplateBlock    = claudeCodeLeanTemplateBlock
)

func extractFirstUserText(body *jsonx.Object) jsonx.Value {
	messages, _ := body.Array("messages")
	for _, item := range messages.All() {
		msg, _ := item.(*jsonx.Object)
		if msg == nil {
			continue
		}
		if role, _ := msg.String("role"); role != "user" {
			continue
		}
		content := msg.Field("content")
		if jsonx.IsText(content) {
			return content
		}
		if blocks, ok := content.(*jsonx.Array); ok {
			for _, blockItem := range blocks.Items() {
				block, _ := blockItem.(*jsonx.Object)
				if block != nil && block.Field("type") == "text" {
					return block.Field("text")
				}
			}
		}
		return ""
	}
	return ""
}

// ExtractFirstUserText returns the text of the first user message.
func ExtractFirstUserText(body *jsonx.Object) jsonx.Value {
	return extractFirstUserText(body)
}

func inlineFingerprintBytes(text jsonx.Value) []byte {
	if s, ok := text.(string); ok {
		return []byte(jsonx.ToWellFormed(s))
	}
	if lazy, ok := text.(jsonx.LazyText); ok {
		chunks := lazy.Chunks()
		if len(chunks) == 0 || chunks[0].Blob != nil {
			return nil
		}
		prefix := []byte(jsonx.ToWellFormed(chunks[0].Text))
		if len(prefix) > claudeCodeFingerprintMaxIndex {
			return prefix
		}
		return nil
	}
	return nil
}

func leadingFingerprintBytes(body *jsonx.Object, firstUserTextOverride *string) ([]byte, error) {
	if inline := inlineFingerprintBytes(extractFirstUserText(body)); inline != nil {
		return inline, nil
	}
	if firstUserTextOverride != nil {
		return []byte(jsonx.ToWellFormed(*firstUserTextOverride)), nil
	}
	return nil, errors.New("Cannot compute Claude Code version fingerprint from spilled LazyText; pass a resolved prefix before calling")
}

// ComputeCcVersionFingerprint computes the three-hex-digit Claude Code version fingerprint.
func ComputeCcVersionFingerprint(version string, body *jsonx.Object, firstUserTextOverride *string) (string, error) {
	utf8Bytes, err := leadingFingerprintBytes(body, firstUserTextOverride)
	if err != nil {
		return "", err
	}
	indices := claudeCodeFingerprintIndices
	salt := []byte(claudeCodeFingerprintSalt)
	versionBytes := []byte(jsonx.ToWellFormed(version))
	input := make([]byte, 0, len(salt)+len(indices)+len(versionBytes))
	input = append(input, salt...)
	for _, index := range indices {
		if index < len(utf8Bytes) {
			input = append(input, utf8Bytes[index])
		} else {
			input = append(input, 0x30)
		}
	}
	input = append(input, versionBytes...)
	sum := sha256.Sum256(input)
	return hex.EncodeToString(sum[:])[:3], nil
}

func FirstUserFingerprintNeedsPrefix(text jsonx.Value) bool {
	return jsonx.IsLazyText(text) && inlineFingerprintBytes(text) == nil
}

// BuildBillingBlock returns the billing attribution block.
func BuildBillingBlock(version, fingerprint string) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("type", "text"),
		jsonx.M("text", fmt.Sprintf("x-anthropic-billing-header: cc_version=%s.%s; cc_entrypoint=cli; cch=00000;", version, fingerprint)))
}

func hasCacheControl(item *jsonx.Object) bool {
	return item != nil && item.Has("cache_control") && jsTruthy(item.Field("cache_control"))
}

func stripCacheControl(item *jsonx.Object) *jsonx.Object {
	if item == nil || !item.Has("cache_control") {
		return item
	}
	stripped := item.ShallowCopy()
	stripped.Delete("cache_control")
	return stripped
}

// TrimCallerCacheBreakpoints enforces Anthropic's four-breakpoint cap while keeping
// protected system breakpoints.
func TrimCallerCacheBreakpoints(payload *jsonx.Object, protectedSystemIndices map[int]bool) *jsonx.Object {
	protectedCount := 0
	systemVal := payload.Field("system")
	if system, ok := systemVal.(*jsonx.Array); ok {
		for i, blockItem := range system.Items() {
			if block, ok := blockItem.(*jsonx.Object); ok && protectedSystemIndices[i] && jsTruthy(block.Field("cache_control")) {
				protectedCount++
			}
		}
	}
	remaining := max(0, AnthropicCacheBreakpointCap-protectedCount)
	keepOrStrip := func(item *jsonx.Object) *jsonx.Object {
		if !hasCacheControl(item) {
			return item
		}
		if remaining > 0 {
			remaining--
			return item
		}
		return stripCacheControl(item)
	}

	messagesVal := payload.Field("messages")
	if messages, ok := messagesVal.(*jsonx.Array); ok {
		items := messages.Items()
		out := make([]jsonx.Value, len(items))
		for i := len(items) - 1; i >= 0; i-- {
			msg, ok := items[i].(*jsonx.Object)
			if !ok {
				out[i] = items[i]
				continue
			}
			content := msg.Field("content")
			if jsonx.IsText(content) {
				out[i] = msg
				continue
			}
			blocks, ok := content.(*jsonx.Array)
			if !ok {
				out[i] = msg
				continue
			}
			blockItems := blocks.Items()
			blockOut := make([]jsonx.Value, len(blockItems))
			for j := len(blockItems) - 1; j >= 0; j-- {
				block, ok := blockItems[j].(*jsonx.Object)
				if !ok {
					blockOut[j] = blockItems[j]
					continue
				}
				if block.Field("type") == "tool_result" {
					if inner, ok := block.Field("content").(*jsonx.Array); ok {
						innerItems := inner.Items()
						innerOut := make([]jsonx.Value, len(innerItems))
						for k := len(innerItems) - 1; k >= 0; k-- {
							if innerBlock, ok := innerItems[k].(*jsonx.Object); ok {
								innerOut[k] = keepOrStrip(innerBlock)
							} else {
								innerOut[k] = innerItems[k]
							}
						}
						copied := block.ShallowCopy()
						copied.Set("content", jsonx.NewArray(innerOut...))
						blockOut[j] = copied
						continue
					}
				}
				blockOut[j] = keepOrStrip(block)
			}
			copied := msg.ShallowCopy()
			copied.Set("content", jsonx.NewArray(blockOut...))
			out[i] = copied
		}
		messagesVal = jsonx.NewArray(out...)
	}

	nextSystem := systemVal
	if system, ok := systemVal.(*jsonx.Array); ok {
		items := system.Items()
		out := make([]jsonx.Value, len(items))
		for i := len(items) - 1; i >= 0; i-- {
			if protectedSystemIndices[i] {
				out[i] = items[i]
				continue
			}
			if block, ok := items[i].(*jsonx.Object); ok {
				out[i] = keepOrStrip(block)
			} else {
				out[i] = items[i]
			}
		}
		nextSystem = jsonx.NewArray(out...)
	}

	toolsVal := payload.Field("tools")
	if toolsVal != jsonx.Undefined && jsTruthy(toolsVal) {
		if tools, ok := toolsVal.(*jsonx.Array); ok {
			items := tools.Items()
			out := make([]jsonx.Value, len(items))
			for i := len(items) - 1; i >= 0; i-- {
				if tool, ok := items[i].(*jsonx.Object); ok {
					out[i] = keepOrStrip(tool)
				} else {
					out[i] = items[i]
				}
			}
			toolsVal = jsonx.NewArray(out...)
		}
	}

	cacheControl := jsonx.Undefined
	if remaining > 0 && jsTruthy(payload.Field("cache_control")) {
		cacheControl = payload.Field("cache_control")
	}
	if jsTruthy(payload.Field("cache_control")) && remaining > 0 {
		remaining--
	}

	result := payload.ShallowCopy()
	result.Delete("cache_control")
	if toolsVal != jsonx.Undefined {
		result.Set("tools", toolsVal)
	}
	if nextSystem != jsonx.Undefined {
		result.Set("system", nextSystem)
	}
	if cacheControl != jsonx.Undefined {
		result.Set("cache_control", cacheControl)
	}
	result.Set("messages", messagesVal)
	return result
}

func backfillRequiredFields(payload *jsonx.Object, model shared.Model) *jsonx.Object {
	next := payload.ShallowCopy()
	if claudeCodeIsNullish(payload.Field("max_tokens")) {
		var maxTokens jsonx.Value = jsonx.Int(anthropicmessages.FallbackMaxTokens)
		if limits, ok := model.Object("limits"); ok {
			if v := limits.Field("max_output_tokens"); !claudeCodeIsNullish(v) {
				maxTokens = v
			}
		}
		next.Set("max_tokens", maxTokens)
	}
	if claudeCodeIsNullish(payload.Field("temperature")) {
		next.Set("temperature", jsonx.Int(1))
	}
	return next
}

// BackfillRequiredFields fills max_tokens and temperature when they are null
// or undefined.
func BackfillRequiredFields(payload *jsonx.Object, model shared.Model) *jsonx.Object {
	return backfillRequiredFields(payload, model)
}

func deviceIDForUpstream(upstreamID string) string {
	sum := sha256.Sum256([]byte("claude-code-device:" + jsonx.ToWellFormed(upstreamID)))
	return hex.EncodeToString(sum[:])
}

func firstUserMessageTextParts(messages *jsonx.Array) []jsonx.Value {
	for _, item := range messages.All() {
		msg, _ := item.(*jsonx.Object)
		if msg == nil {
			continue
		}
		if role, _ := msg.String("role"); role != "user" {
			continue
		}
		content := msg.Field("content")
		if jsonx.IsText(content) {
			return []jsonx.Value{content}
		}
		var parts []jsonx.Value
		if blocks, ok := content.(*jsonx.Array); ok {
			for _, blockItem := range blocks.Items() {
				block, _ := blockItem.(*jsonx.Object)
				if block == nil || block.Field("type") != "text" {
					continue
				}
				text := block.Field("text")
				if claudeCodeTextNonEmpty(text) {
					parts = append(parts, text)
				}
			}
		}
		return parts
	}
	return nil
}

func firstUserMessageText(messages *jsonx.Array, override *string) (string, error) {
	if override != nil {
		return *override, nil
	}
	parts := firstUserMessageTextParts(messages)
	for _, part := range parts {
		if jsonx.IsLazyText(part) {
			return "", errors.New("Cannot derive Claude Code session_id from spilled LazyText; unspill before calling")
		}
	}
	texts := make([]string, len(parts))
	for i, part := range parts {
		texts[i] = part.(string)
	}
	return strings.Join(texts, "\n"), nil
}

func hasNonEmptySystemPrompt(system jsonx.Value) bool {
	if system == jsonx.Undefined {
		return false
	}
	if jsonx.IsText(system) {
		return claudeCodeTextNonEmpty(system)
	}
	if blocks, ok := system.(*jsonx.Array); ok {
		for _, blockItem := range blocks.Items() {
			block, _ := blockItem.(*jsonx.Object)
			if block == nil {
				continue
			}
			if claudeCodeTextNonEmpty(block.Field("text")) {
				return true
			}
		}
	}
	return false
}

func claudeCodeSessionIDForPayload(upstreamID string, payload *jsonx.Object, firstUserSessionText *string) (string, error) {
	messages, _ := payload.Array("messages")
	firstUser, err := firstUserMessageText(messages, firstUserSessionText)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(jsonx.ToWellFormed("claude-code-session:" + upstreamID + firstUser)))
	random := sum[:16]
	random[6] = (random[6] & 0x0f) | 0x40
	random[8] = (random[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", random[0:4], random[4:6], random[6:8], random[8:10], random[10:16]), nil
}

// SynthesizeMetadataUserID fills metadata.user_id when the caller supplied none.
func SynthesizeMetadataUserID(payload *jsonx.Object, upstreamID string, firstUserSessionText *string) (*jsonx.Object, error) {
	metadata, _ := payload.Object("metadata")
	if existing, ok := metadata.String("user_id"); ok && existing != "" {
		return payload, nil
	}
	sessionID, err := claudeCodeSessionIDForPayload(upstreamID, payload, firstUserSessionText)
	if err != nil {
		return nil, err
	}
	userID := jsonx.NewObject(jsonx.M("device_id", deviceIDForUpstream(upstreamID)),
		jsonx.M("account_uuid", ""), jsonx.M("session_id", sessionID))
	encoded, err := jsonx.Encode(userID)
	if err != nil {
		return nil, err
	}
	var nextMetadata *jsonx.Object
	if metadata != nil {
		nextMetadata = metadata.ShallowCopy()
	} else {
		nextMetadata = jsonx.NewObject()
	}
	nextMetadata.Set("user_id", string(encoded))
	next := payload.ShallowCopy()
	next.Set("metadata", nextMetadata)
	return next, nil
}

// HoistUserSystemToMessages moves caller system content into a synthetic turn.
func HoistUserSystemToMessages(payload *jsonx.Object) *jsonx.Object {
	system := payload.Field("system")
	var captured jsonx.Value = ""
	if jsonx.IsText(system) {
		captured = system
	} else if system != jsonx.Undefined && system != nil {
		var pieces []jsonx.Value
		if blocks, ok := system.(*jsonx.Array); ok {
			for _, blockItem := range blocks.Items() {
				block, _ := blockItem.(*jsonx.Object)
				if block == nil {
					continue
				}
				text := block.Field("text")
				if claudeCodeTextNonEmpty(text) {
					if len(pieces) > 0 {
						pieces = append(pieces, "\n\n")
					}
					pieces = append(pieces, text)
				}
			}
		}
		captured = jsonx.ConcatText(pieces...)
	}
	next := payload.ShallowCopy()
	next.Delete("system")
	if claudeCodeTextNonEmpty(captured) {
		userText := jsonx.ConcatText("[System Instructions]\n", captured)
		syntheticUser := jsonx.NewObject(jsonx.M("role", "user"),
			jsonx.M("content", jsonx.NewArray(jsonx.NewObject(jsonx.M("type", "text"), jsonx.M("text", userText)))))
		syntheticAssistant := jsonx.NewObject(jsonx.M("role", "assistant"),
			jsonx.M("content", jsonx.NewArray(jsonx.NewObject(jsonx.M("type", "text"), jsonx.M("text", claudeCodeSyntheticAck)))))
		var merged []jsonx.Value
		merged = append(merged, syntheticUser, syntheticAssistant)
		if messages, ok := payload.Array("messages"); ok {
			merged = append(merged, messages.Items()...)
		}
		next.Set("messages", jsonx.NewArray(merged...))
	}
	return next
}

// InjectBillingBlock replaces system with the billing block.
func InjectBillingBlock(payload *jsonx.Object, firstUserFingerprintText *string) (*jsonx.Object, error) {
	fingerprint, err := ComputeCcVersionFingerprint(ClaudeCliVersion, payload, firstUserFingerprintText)
	if err != nil {
		return nil, err
	}
	block := BuildBillingBlock(ClaudeCliVersion, fingerprint)
	next := payload.ShallowCopy()
	next.Set("system", jsonx.NewArray(block))
	return next, nil
}

// InjectIdentityBlock appends the identity block to system.
func InjectIdentityBlock(payload *jsonx.Object) (*jsonx.Object, error) {
	system, ok := payload.Field("system").(*jsonx.Array)
	if !ok {
		return nil, errors.New("inject-identity-block: expected system to be an array (inject-billing-block must run first)")
	}
	items := append(slices.Clone(system.Items()), claudeCodeIdentityBlock)
	next := payload.ShallowCopy()
	next.Set("system", jsonx.NewArray(items...))
	return next, nil
}

type cacheBreakpointInspection struct {
	count            int
	has1hAfterSystem bool
}

func inspectCacheBreakpoints(payload *jsonx.Object) cacheBreakpointInspection {
	var result cacheBreakpointInspection
	inspectMarker := func(marker jsonx.Value, afterSystem bool) {
		obj, ok := marker.(*jsonx.Object)
		if !ok || obj == nil {
			return
		}
		result.count++
		if afterSystem && obj.Field("ttl") == "1h" {
			result.has1hAfterSystem = true
		}
	}
	inspectMarker(payload.Field("cache_control"), true)
	if tools, ok := payload.Field("tools").(*jsonx.Array); ok {
		for _, toolItem := range tools.Items() {
			if tool, ok := toolItem.(*jsonx.Object); ok {
				inspectMarker(tool.Field("cache_control"), false)
			}
		}
	}
	if system, ok := payload.Field("system").(*jsonx.Array); ok {
		for _, blockItem := range system.Items() {
			if block, ok := blockItem.(*jsonx.Object); ok {
				inspectMarker(block.Field("cache_control"), false)
			}
		}
	}
	if messages, ok := payload.Field("messages").(*jsonx.Array); ok {
		for _, messageItem := range messages.Items() {
			message, _ := messageItem.(*jsonx.Object)
			if message == nil {
				continue
			}
			blocks, ok := message.Field("content").(*jsonx.Array)
			if !ok {
				continue
			}
			for _, blockItem := range blocks.Items() {
				block, _ := blockItem.(*jsonx.Object)
				if block == nil {
					continue
				}
				if block.Has("cache_control") {
					inspectMarker(block.Field("cache_control"), true)
				}
				if block.Field("type") == "tool_result" {
					if inner, ok := block.Field("content").(*jsonx.Array); ok {
						for _, innerItem := range inner.Items() {
							if innerBlock, ok := innerItem.(*jsonx.Object); ok {
								inspectMarker(innerBlock.Field("cache_control"), true)
							}
						}
					}
				}
			}
		}
	}
	return result
}

// InjectDefaultTemplate appends the template block and trims cache breakpoints.
func InjectDefaultTemplate(payload *jsonx.Object, modelID string) (*jsonx.Object, error) {
	system, ok := payload.Field("system").(*jsonx.Array)
	if !ok {
		return nil, errors.New("inject-default-template: expected system to be an array (inject-billing-block must run first)")
	}
	inspection := inspectCacheBreakpoints(payload)
	selected := pickDefaultTemplateBlock(modelID)
	templateBlock := selected
	if inspection.has1hAfterSystem {
		templateBlock = selected.ShallowCopy()
		templateBlock.Set("cache_control", jsonx.NewObject(jsonx.M("type", "ephemeral"), jsonx.M("ttl", "1h")))
	}
	items := append(slices.Clone(system.Items()), templateBlock)
	protected := map[int]bool{len(items) - 1: true}
	for i, blockItem := range items {
		block, _ := blockItem.(*jsonx.Object)
		if block != nil && block.Field("text") == claudeCodeIdentityBlock.Field("text") && jsTruthy(block.Field("cache_control")) {
			protected[i] = true
			break
		}
	}
	withSystem := payload.ShallowCopy()
	withSystem.Set("system", jsonx.NewArray(items...))
	return TrimCallerCacheBreakpoints(withSystem, protected), nil
}

// ApplyClaudeCodeMimicry rewrites a request into canonical Claude Code shape.
func ApplyClaudeCodeMimicry(ctx context.Context, payload *jsonx.Object, model shared.Model, upstreamID string, fileStore jsonx.BlobStore) (*jsonx.Object, error) {
	metadata, _ := payload.Object("metadata")
	existingUserID, _ := metadata.String("user_id")
	needsSessionID := existingUserID == ""
	var sessionParts []jsonx.Value
	if needsSessionID {
		messages, _ := payload.Array("messages")
		sessionParts = firstUserMessageTextParts(messages)
	}
	hasLazySession := slices.ContainsFunc(sessionParts, jsonx.IsLazyText)
	var firstText jsonx.Value = ""
	system := payload.Field("system")
	if system == nil {
		return nil, jsonx.TypeErrorf("Cannot read properties of null (reading 'some')")
	}
	options, _ := model.Object("options")
	stripBilling, _ := options.Bool("anthropicMessagesStripBillingAttribution")
	if !stripBilling && !hasNonEmptySystemPrompt(system) {
		firstText = extractFirstUserText(payload)
	}
	hasLazyFingerprint := FirstUserFingerprintNeedsPrefix(firstText)

	var firstUserSessionText *string
	var firstUserFingerprintText *string
	if hasLazySession {
		parts := jsonx.NewArray(sessionParts...)
		if hasLazyFingerprint {
			parts.Append(firstText)
		}
		resolved, err := jsonx.UnspillAll(ctx, parts, fileStore, nil)
		if err != nil {
			return nil, err
		}
		texts := resolved.(*jsonx.Array)
		if hasLazyFingerprint {
			text := texts.At(len(sessionParts)).(string)
			firstUserFingerprintText = &text
		}
		var kept []string
		for i := range sessionParts {
			if text := texts.At(i).(string); text != "" {
				kept = append(kept, text)
			}
		}
		joined := strings.Join(kept, "\n")
		firstUserSessionText = &joined
	} else if hasLazyFingerprint {
		prefix, err := jsonx.ReadLazyTextPrefix(ctx, firstText, fileStore, FingerprintPrefixChars)
		if err != nil {
			return nil, err
		}
		firstUserFingerprintText = &prefix
	}

	step1 := backfillRequiredFields(payload, model)
	step2, err := SynthesizeMetadataUserID(step1, upstreamID, firstUserSessionText)
	if err != nil {
		return nil, err
	}
	step3 := HoistUserSystemToMessages(step2)
	var step4 *jsonx.Object
	if stripBilling {
		step4 = step3.ShallowCopy()
		step4.Set("system", jsonx.NewArray())
	} else {
		step4, err = InjectBillingBlock(step3, firstUserFingerprintText)
		if err != nil {
			return nil, err
		}
	}
	step5, err := InjectIdentityBlock(step4)
	if err != nil {
		return nil, err
	}
	upstreamModelID, _ := model.String("upstreamModelId")
	return InjectDefaultTemplate(step5, upstreamModelID)
}

// ClaudeCodeProfileInput is what ShapeClaudeCodeRequest shapes.
type ClaudeCodeProfileInput struct {
	UpstreamID    string
	Model         shared.Model
	Payload       *jsonx.Object
	Headers       pipeline.Headers
	AnthropicBeta []string
	FileStore     jsonx.BlobStore
	CountTokens   bool
}

// ShapeClaudeCodeRequest passes a Claude Code shaped request through and reshapes any other.
func ShapeClaudeCodeRequest(ctx context.Context, input ClaudeCodeProfileInput) (ClaudeCodeRequest, error) {
	headerMap, err := claudeCodeHeadersFromPipeline(input.Headers)
	if err != nil {
		return ClaudeCodeRequest{}, err
	}
	if len(input.AnthropicBeta) > 0 {
		beta := strings.Join(input.AnthropicBeta, ",")
		for i, unit := range jsonx.UTF16Units(beta) {
			if unit > 255 {
				return ClaudeCodeRequest{}, jsonx.TypeErrorf("Cannot convert argument to a ByteString because the character at index %d has a value of %d which is greater than 255.", i, unit)
			}
		}
		beta = strings.Trim(beta, "\t\n\r ")
		if strings.ContainsAny(beta, "\x00\r\n") {
			return ClaudeCodeRequest{}, jsonx.TypeErrorf("Headers.set: \"%s\" is an invalid header value.", beta)
		}
		headerMap["anthropic-beta"] = beta
	}
	upstreamModelID, _ := input.Model.String("upstreamModelId")
	shaped, err := isClaudeCodeShapedRequestHeaders(headerMap, input.Payload, upstreamModelID)
	if err != nil {
		return ClaudeCodeRequest{}, err
	}
	if shaped {
		return ClaudeCodeRequest{Payload: input.Payload, Headers: input.Headers, Shaped: true}, nil
	}
	payload := input.Payload
	if !input.CountTokens {
		payload, err = ApplyClaudeCodeMimicry(ctx, input.Payload, input.Model, input.UpstreamID, input.FileStore)
		if err != nil {
			return ClaudeCodeRequest{}, err
		}
	}
	var sessionID string
	if metadata, ok := payload.Object("metadata"); ok {
		if rawUserID, ok := metadata.String("user_id"); ok {
			if parsed, ok := ParseClaudeCodeUserID(rawUserID); ok {
				sessionID = parsed.SessionID
			}
		}
	}
	options, _ := input.Model.Object("options")
	stripBilling, _ := options.Bool("anthropicMessagesStripBillingAttribution")
	wireHeaders := BuildClaudeCodeReshapedHeaders(upstreamModelID, ClaudeCodeReshapedHeadersOptions{
		AnthropicBeta:           input.AnthropicBeta,
		StripBillingAttribution: stripBilling,
		SessionID:               sessionID,
	})
	return ClaudeCodeRequest{Payload: payload, Headers: wireHeaders, Shaped: false}, nil
}
