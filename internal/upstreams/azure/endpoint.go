package azure

import (
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	proxy "github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

var endpointHostSuffixes = []string{".openai.azure.com", ".services.ai.azure.com"}

func TrimTrailingSlash(value string) string { return strings.TrimRight(value, "/") }
func IsFoundryProjectRootPath(path string) bool {
	project, ok := strings.CutPrefix(path, "/api/projects/")
	return ok && project != "" && !strings.Contains(project, "/")
}

func isAnthropicBasePath(path string) bool {
	return path == "/anthropic" || path == "/anthropic/v1" || path == "/anthropic/v1/messages"
}

func isEndpointHost(host string) bool {
	for _, suffix := range endpointHostSuffixes {
		if len(host) > len(suffix) && strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func optionalHTTPURLField(value jsonx.Value, label string) (string, *weburl.URL, error) {
	if value == jsonx.Undefined {
		return "", nil, nil
	}
	text, err := shared.NonEmptyStringField(value, label)
	if err != nil {
		return "", nil, err
	}
	text = TrimTrailingSlash(jsonx.Trim(text))
	u, err := weburl.Parse(text)
	if err != nil || strings.ContainsAny(text, "?#") || (u.Protocol() != "https:" && u.Protocol() != "http:") {
		return "", nil, fmt.Errorf("Malformed %s: must be an http(s) URL without query or fragment", label)
	}
	return text, u, nil
}

func EndpointField(value jsonx.Value, label string) (string, error) {
	text, u, err := optionalHTTPURLField(value, label)
	if err != nil {
		return "", err
	}
	if u == nil {
		return "", fmt.Errorf("Malformed %s: is required", label)
	}
	if u.Protocol() != "https:" || !isEndpointHost(u.Hostname()) {
		return "", fmt.Errorf("Malformed %s: must be an https Azure URL on *.openai.azure.com or *.services.ai.azure.com", label)
	}
	path := TrimTrailingSlash(u.Pathname())
	if path != "" && !IsFoundryProjectRootPath(path) && !strings.HasSuffix(path, "/openai/v1") && !isAnthropicBasePath(path) {
		return "", fmt.Errorf("Malformed %s: must be an Azure resource root, a Foundry project endpoint, an OpenAI v1 URL ending in /openai/v1, an /anthropic URL, an /anthropic/v1 URL, or an /anthropic/v1/messages URL", label)
	}
	return text, nil
}

// withBase replaces the parsed URL's host and path while preserving its
// credentials, non-default port, query, and fragment as URL property
// assignment does. A special URL with an empty pathname serializes as "/".
func withBase(u *weburl.URL, host, pathname string) string {
	if pathname == "" {
		pathname = "/"
	}
	s := u.String()
	schemeEnd := strings.Index(s, "://") + len("://")
	pathStart := schemeEnd + strings.IndexByte(s[schemeEnd:], '/')
	prefix := s[:pathStart]
	if host != u.Host() {
		prefix = strings.TrimSuffix(prefix, u.Host()) + host
	}
	return prefix + pathname + s[pathStart+len(u.Pathname()):]
}

func ResourceRootURL(endpoint string) (string, error) {
	u, err := weburl.Parse(endpoint)
	if err != nil {
		return "", err
	}
	return TrimTrailingSlash(withBase(u, u.Host(), "/")), nil
}

func OpenAIV1BaseURL(endpoint string) (string, error) {
	u, err := weburl.Parse(endpoint)
	if err != nil {
		return "", err
	}
	path := TrimTrailingSlash(u.Pathname())
	switch {
	case strings.HasSuffix(path, "/openai/v1"):
	case IsFoundryProjectRootPath(path):
		path += "/openai/v1"
	default:
		path = "/openai/v1"
	}
	return TrimTrailingSlash(withBase(u, u.Host(), path)), nil
}

func AnthropicBaseURL(endpoint string) (string, error) {
	u, err := weburl.Parse(endpoint)
	if err != nil {
		return "", err
	}
	host := u.Host()
	if name, ok := strings.CutSuffix(u.Hostname(), endpointHostSuffixes[0]); ok {
		host = name + endpointHostSuffixes[1] + strings.TrimPrefix(u.Host(), u.Hostname())
	}
	return TrimTrailingSlash(withBase(u, host, "/anthropic")), nil
}

func OpenAIV1URL(endpoint, path, query string) (string, error) {
	base, err := OpenAIV1BaseURL(endpoint)
	if err != nil {
		return "", err
	}
	raw := shared.JoinBaseAndPath(base, path)
	if query == "" {
		return raw, nil
	}
	u, err := weburl.Parse(raw)
	if err != nil {
		return "", err
	}
	params := strings.TrimPrefix(jsonx.ToWellFormed(query), "?")
	if strings.Trim(params, "&") == "" {
		return u.String(), nil
	}
	href, fragment, hasFragment := strings.Cut(u.String(), "#")
	prefix, existing, _ := strings.Cut(href, "?")
	var pairs []string
	for pair := range strings.SplitSeq(existing+"&"+params, "&") {
		if pair == "" {
			continue
		}
		key, value, _ := strings.Cut(pair, "=")
		pairs = append(pairs, formComponent(key)+"="+formComponent(value))
	}
	result := prefix + "?" + strings.Join(pairs, "&")
	if hasFragment {
		result += "#" + fragment
	}
	return result, nil
}

// URLSearchParams accepts malformed percent escapes and preserves pair order.
func formComponent(text string) string {
	var data []byte
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c == '+' {
			c = ' '
		} else if c == '%' && i+2 < len(text) {
			if b, err := jsonx.DecodeHex(text[i+1 : i+3]); err == nil {
				c = b[0]
				i += 2
			}
		}
		data = append(data, c)
	}
	escaped := url.QueryEscape(proxy.DecodeUTF8Lossy(data))
	return strings.ReplaceAll(strings.ReplaceAll(escaped, "%2A", "*"), "~", "%7E")
}

type uriError struct{}

func (uriError) Error() string     { return "URI malformed" }
func (uriError) ErrorName() string { return "URIError" }

var componentMarks = strings.NewReplacer("+", "%20", "%21", "!", "%27", "'", "%28", "(", "%29", ")", "%2A", "*")

func encodeComponent(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", uriError{}
	}
	return componentMarks.Replace(url.QueryEscape(s)), nil
}

func DeploymentScopedOpenAIAudioTranscriptionURL(endpoint, deployment string) (string, error) {
	u, err := weburl.Parse(endpoint)
	if err != nil {
		return "", err
	}
	id, err := encodeComponent(deployment)
	if err != nil {
		return "", err
	}
	target, err := u.Resolve("/openai/deployments/" + id + "/audio/transcriptions?api-version=2025-04-01-preview")
	if err != nil {
		return "", err
	}
	return target.String(), nil
}
