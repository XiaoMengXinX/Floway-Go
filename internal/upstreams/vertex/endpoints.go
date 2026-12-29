package vertex

import (
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/vertex/shared"
)

var multiRegions = map[string]bool{"us": true, "eu": true}

func apiBaseURL(location, version string) string {
	host := location + "-aiplatform.googleapis.com"
	switch {
	case location == "global":
		host = "aiplatform.googleapis.com"
	case multiRegions[location]:
		host = "aiplatform." + location + ".rep.googleapis.com"
	}
	return "https://" + host + "/" + version
}

func locationURL(config *jsonx.Object, version string) string {
	location := config.Field("location").(string)
	return apiBaseURL(location, version) + "/projects/" + config.Field("projectId").(string) + "/locations/" + location
}

type uriError struct{}

func (uriError) Error() string     { return "URI malformed" }
func (uriError) ErrorName() string { return "URIError" }

var componentEscapes = strings.NewReplacer("+", "%20", "%21", "!", "%27", "'", "%28", "(", "%29", ")", "%2A", "*")

func encodeComponent(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", uriError{}
	}
	return componentEscapes.Replace(url.QueryEscape(s)), nil
}

func modelPathSegment(model string) (string, error) {
	segment, err := encodeComponent(model)
	return strings.ReplaceAll(segment, "%40", "@"), err
}

func GeminiURL(config *jsonx.Object, id, action string) (string, error) {
	parts := shared.SplitModelID(id)
	publisher := "google"
	if parts.HasPublisher {
		var err error
		publisher, err = encodeComponent(parts.Publisher)
		if err != nil {
			return "", err
		}
	}
	model, err := modelPathSegment(parts.Model)
	if err != nil {
		return "", err
	}
	if action == "streamGenerateContent" {
		action += "?alt=sse"
	}
	return locationURL(config, "v1") + "/publishers/" + publisher + "/models/" + model + ":" + action, nil
}

func AnthropicMessagesURL(config *jsonx.Object, model string) (string, error) {
	segment, err := modelPathSegment(model)
	if err != nil {
		return "", err
	}
	return locationURL(config, "v1") + "/publishers/anthropic/models/" + segment + ":streamRawPredict", nil
}

func AnthropicCountTokensURL(config *jsonx.Object) string {
	return locationURL(config, "v1") + "/publishers/anthropic/models/count-tokens:rawPredict"
}

func OpenAIChatCompletionsURL(config *jsonx.Object) string {
	return locationURL(config, "v1") + "/endpoints/openapi/chat/completions"
}

func DecisionsURL(config *jsonx.Object) string { return locationURL(config, "v1beta1") + "/decisions" }
