package core

import (
	"regexp"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

var (
	claudeCodeUserAgent    = regexp.MustCompile(`(?i)^claude-cli/\d+\.\d+\.\d+`)
	claudeCodeLegacyUserID = regexp.MustCompile(`^user_([a-fA-F0-9]{64})_account_([a-fA-F0-9-]*)_session_([a-fA-F0-9-]{36})$`)
	claudeCodeStainless    = regexp.MustCompile(`^x-stainless-(?:retry-count|timeout|lang|package-version|os|arch|runtime|runtime-version|helper-method)$`)
)

// ClaudeCodeInboundHeaders selects the headers of a genuine Claude Code request
// that are passed on.
var ClaudeCodeInboundHeaders = []HeaderMatcher{
	HeaderNames(
		"accept", "accept-encoding", "accept-language", "anthropic-dangerous-direct-browser-access", "anthropic-version",
		"content-type", "sec-fetch-mode", "user-agent", "x-app", "x-claude-code-session-id", "x-client-request-id",
	),
	HeadersMatching(claudeCodeStainless),
}

// ClaudeCodeUserID is the metadata.user_id of a Claude Code request.
type ClaudeCodeUserID struct {
	DeviceID    string
	AccountUUID string // may be empty
	SessionID   string
	IsNewFormat bool // JSON rather than text with underscores
}

// ParseClaudeCodeUserID parses either format of the ID.
func ParseClaudeCodeUserID(raw string) (ClaudeCodeUserID, bool) {
	raw = jsonx.Trim(raw)
	if !strings.HasPrefix(raw, "{") {
		match := claudeCodeLegacyUserID.FindStringSubmatch(raw)
		if match == nil {
			return ClaudeCodeUserID{}, false
		}
		return ClaudeCodeUserID{DeviceID: match[1], AccountUUID: match[2], SessionID: match[3]}, true
	}
	value, err := jsonx.Parse(raw)
	if err != nil {
		return ClaudeCodeUserID{}, false
	}
	fields := value.(*jsonx.Object)
	id := ClaudeCodeUserID{IsNewFormat: true}
	id.DeviceID, _ = fields.String("device_id")
	id.AccountUUID, _ = fields.String("account_uuid")
	id.SessionID, _ = fields.String("session_id")
	return id, id.DeviceID != "" && id.SessionID != ""
}

// IsClaudeCodeRequest reports whether an Anthropic Messages request comes from
// Claude Code itself, so that it can be forwarded as it is.
func IsClaudeCodeRequest(headers pipeline.Headers, body *jsonx.Object, upstreamModelID string) (bool, error) {
	headerMap, err := claudeCodeHeadersFromPipeline(headers)
	if err != nil {
		return false, err
	}
	return isClaudeCodeShapedRequestHeaders(headerMap, body, upstreamModelID)
}

func isClaudeCodeShapedRequestHeaders(headers map[string]string, body *jsonx.Object, upstreamModelID string) (bool, error) {
	userAgent := headers["user-agent"]
	if !claudeCodeUserAgent.MatchString(userAgent) {
		return false, nil
	}
	for _, name := range []string{"x-app", "anthropic-beta", "anthropic-version"} {
		if headers[name] == "" {
			return false, nil
		}
	}
	if isHaikuProbe(body, upstreamModelID) {
		return true, nil
	}
	texts, err := systemTexts(body.Field("system"))
	if err != nil {
		return false, err
	}
	if !slices.ContainsFunc(texts, func(text string) bool { return isBillingBlock(text) || resemblesIdentity(text) }) {
		return false, nil
	}
	metadata, _ := body.Object("metadata")
	userID, ok := metadata.String("user_id")
	if !ok || userID == "" {
		return false, nil
	}
	_, ok = ParseClaudeCodeUserID(userID)
	return ok, nil
}

// isHaikuProbe recognizes the request by which Claude Code checks its access. It
// has no system prompt.
func isHaikuProbe(body *jsonx.Object, upstreamModelID string) bool {
	maxTokens, ok := jsonx.ReadSafeInteger(body.Field("max_tokens"))
	return ok && maxTokens == 1 && strings.Contains(upstreamModelID, "haiku")
}

func isBillingBlock(text string) bool {
	return strings.HasPrefix(text, "x-anthropic-billing-header") && strings.Contains(text, "cc_entrypoint=cli")
}

func systemTexts(system jsonx.Value) ([]string, error) {
	switch system := system.(type) {
	case string:
		return []string{system}, nil
	case *jsonx.Array:
		var texts []string
		for _, item := range system.All() {
			block, err := common.ReadableObject(item, "text")
			if err != nil {
				return nil, err
			}
			if text, _ := block.String("text"); text != "" {
				texts = append(texts, text)
			}
		}
		return texts, nil
	}
	return nil, nil
}

// claudeCodeIdentities are the openings of the system prompts of Claude Code.
var claudeCodeIdentities = []bigramCounts{
	countBigrams("You are Claude Code, Anthropic's official CLI for Claude."),
	countBigrams("You are a Claude agent, built on Anthropic's Claude Agent SDK."),
	countBigrams("You are Claude Code, Anthropic's official CLI for Claude, running within the Claude Agent SDK."),
	countBigrams("You are a file search specialist for Claude Code, Anthropic's official CLI for Claude."),
	countBigrams("You are a helpful AI assistant tasked with summarizing conversations."),
	countBigrams("You are an interactive CLI tool that helps users"),
	countBigrams("You are an interactive agent that helps users"),
}

const identitySimilarity = 0.5

func resemblesIdentity(text string) bool {
	text = strings.Join(strings.FieldsFunc(text, jsonx.IsSpace), " ")
	if jsonx.UTF16Len(text) < 2 {
		return false
	}
	bigrams := countBigrams(text)
	return slices.ContainsFunc(claudeCodeIdentities, func(identity bigramCounts) bool {
		return bigrams.similarity(identity) >= identitySimilarity
	})
}

// bigramCounts counts the pairs of adjacent characters of a text without regard
// to case.
type bigramCounts struct {
	counts map[[2]rune]int
	total  int
}

func countBigrams(text string) bigramCounts {
	runes := []rune(cases.Lower(language.Und).String(text))
	b := bigramCounts{counts: make(map[[2]rune]int)}
	for i := 1; i < len(runes); i++ {
		b.counts[[2]rune{runes[i-1], runes[i]}]++
		b.total++
	}
	return b
}

// similarity returns the Dice coefficient.
func (b bigramCounts) similarity(other bigramCounts) float64 {
	if b.total+other.total == 0 {
		return 0
	}
	common := 0
	for bigram, count := range b.counts {
		common += min(count, other.counts[bigram])
	}
	return 2 * float64(common) / float64(b.total+other.total)
}

// ClaudeCodeRequest holds the original payload and the headers selected by the
// inbound filter. Shaped reports whether the client matched the profile.
type ClaudeCodeRequest struct {
	Payload *jsonx.Object
	Headers pipeline.Headers
	Shaped  bool
}
