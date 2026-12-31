package shared

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var localePattern = regexp.MustCompile("^[A-Za-z]{2,3}(?:-[A-Za-z0-9]{2,8})*$")

var localizedTextSchema = zodx.Preprocess(trimLocalizedText, zodx.Unknown().SuperRefine(validateLocalizedText))

func trimLocalizedText(v any) any {
	switch x := v.(type) {
	case string:
		return jsonx.Trim(x)
	case *jsonx.Object:
		out := jsonx.NewObject()
		for key, value := range x.All() {
			if text, ok := value.(string); ok {
				value = jsonx.Trim(text)
			}
			out.Define(key, value)
		}
		return out
	}
	return v
}

func validateLocalizedText(v any, r *zodx.Refinement) {
	switch x := v.(type) {
	case string:
		if x == "" {
			r.AddIssueAt("Localized text must be a non-empty string")
		}
	case *jsonx.Object:
		seen := map[string]bool{}
		hasEnglish := false
		for key, value := range x.All() {
			folded := strings.ToLower(key)
			if !localePattern.MatchString(key) {
				r.AddIssueAt(fmt.Sprintf(`Invalid locale key "%s"; expected a BCP-47 language tag (for example, "en" or "zh-Hans")`, key), key)
				continue
			}
			if seen[folded] {
				r.AddIssueAt(fmt.Sprintf(`Duplicate locale key "%s" differing only in case`, key), key)
				continue
			}
			seen[folded] = true
			if s, ok := value.(string); !ok || s == "" {
				r.AddIssueAt(fmt.Sprintf(`Localized text for "%s" must be a non-empty string`, key), key)
			} else if key == "en" {
				hasEnglish = true
			}
		}
		if !hasEnglish {
			r.AddIssueAt(`Localized text map must include a non-empty "en" entry`, "en")
		}
	default:
		r.AddIssueAt(`Localized text must be a non-empty string or a map of BCP-47 locale tags to non-empty strings including "en"`)
	}
}

func ParsePluginLocalizedText(raw any) (any, error) {
	return zodx.Parse(context.Background(), localizedTextSchema, raw)
}

func ResolvePluginLocalizedText(value any, language string) any {
	if text, ok := value.(string); ok {
		return text
	}
	locales := value.(*jsonx.Object)
	lookup := func(tag string) any {
		if text, ok := locales.Get(tag); ok {
			return text
		}
		folded := jsonx.LowerCase(tag)
		for key, text := range locales.All() {
			if jsonx.LowerCase(key) == folded {
				return text
			}
		}
		return jsonx.Undefined
	}
	tags := strings.FieldsFunc(jsonx.Trim(language), func(c rune) bool { return c == '-' || c == '_' })
	for n := len(tags); n > 0; n-- {
		if text := lookup(strings.Join(tags[:n], "-")); text != jsonx.Undefined {
			return text
		}
	}
	if len(tags) > 0 && strings.EqualFold(tags[0], "zh") {
		if text := lookup("zh-Hans"); text != jsonx.Undefined {
			return text
		}
	}
	return locales.Field("en")
}
