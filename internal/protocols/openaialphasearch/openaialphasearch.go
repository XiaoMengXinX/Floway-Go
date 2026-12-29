// Package openaialphasearch names the known values in the payload of OpenAI's
// alpha search endpoint, which is open otherwise.
package openaialphasearch

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// ContextSizes are the values of settings.search_context_size.
var ContextSizes = []string{"low", "medium", "high"}

// IsContextSize reports whether value is one of [ContextSizes].
func IsContextSize(value jsonx.Value) bool { return isOneOf(ContextSizes, value) }

// ResponseLengths are the values of the length of a response.
var ResponseLengths = []string{"short", "medium", "long"}

// IsResponseLength reports whether value is one of [ResponseLengths].
func IsResponseLength(value jsonx.Value) bool { return isOneOf(ResponseLengths, value) }

func isOneOf(list []string, value jsonx.Value) bool {
	text, ok := value.(string)
	return ok && slices.Contains(list, text)
}
