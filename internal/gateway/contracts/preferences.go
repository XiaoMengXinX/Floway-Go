package contracts

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// SupportedLanguages lists the languages of the dashboard.
var SupportedLanguages = []string{"en", "zh-Hans"}

// UserPreferences are the dashboard settings of a user.
type UserPreferences struct {
	QuotaDisplay       shared.QuotaDisplay
	Language           *string // nil to follow the browser
	UITextEditor       bool
	MergeModelVariants bool
	FoldSmallSeries    bool
}

// DefaultUserPreferences returns the settings of a user who changed nothing.
func DefaultUserPreferences() UserPreferences {
	return UserPreferences{QuotaDisplay: shared.RemainingQuota}
}

// Object returns the JSON form.
func (p UserPreferences) Object() *jsonx.Object {
	var language jsonx.Value
	if p.Language != nil {
		language = *p.Language
	}
	return jsonx.NewObject(
		jsonx.M("quotaDisplay", string(p.QuotaDisplay)),
		jsonx.M("language", language),
		jsonx.M("uiTextEditor", p.UITextEditor),
		jsonx.M("mergeModelVariants", p.MergeModelVariants),
		jsonx.M("foldSmallSeries", p.FoldSmallSeries),
	)
}

// Serialize returns the text to store.
func (p UserPreferences) Serialize() string { return encodeJSON(p.Object()) }

// ParseUserPreferences validates preferences. Missing ones have their default,
// as all have for null.
func ParseUserPreferences(value jsonx.Value) (UserPreferences, error) {
	preferences := DefaultUserPreferences()
	if value == nil || value == jsonx.Undefined || jsonx.IsRawNumber(value) {
		return preferences, nil
	}
	object, ok := value.(*jsonx.Object)
	if !ok {
		return UserPreferences{}, jsonx.TypeErrorf("preferences must be an object")
	}
	if raw, ok := object.Get("quotaDisplay"); ok && raw != jsonx.Undefined {
		if preferences.QuotaDisplay, ok = oneOf(raw, shared.QuotaDisplays); !ok {
			return UserPreferences{}, jsonx.TypeErrorf("preferences.quotaDisplay is not one of %s", join(shared.QuotaDisplays, ", "))
		}
	}
	if raw, _ := object.Get("language"); raw != nil && raw != jsonx.Undefined {
		language, ok := oneOf(raw, SupportedLanguages)
		if !ok {
			return UserPreferences{}, jsonx.TypeErrorf("preferences.language is not one of %s, null", join(SupportedLanguages, ", "))
		}
		preferences.Language = &language
	}
	for _, field := range []struct {
		key    string
		target *bool
	}{
		{"uiTextEditor", &preferences.UITextEditor},
		{"mergeModelVariants", &preferences.MergeModelVariants},
		{"foldSmallSeries", &preferences.FoldSmallSeries},
	} {
		if err := parseBooleanPreference(object, field.key, field.target); err != nil {
			return UserPreferences{}, err
		}
	}
	return preferences, nil
}

func parseBooleanPreference(object *jsonx.Object, key string, target *bool) error {
	raw, ok := object.Get(key)
	if !ok || raw == jsonx.Undefined {
		return nil
	}
	if *target, ok = raw.(bool); !ok {
		return jsonx.TypeErrorf("preferences.%s must be a boolean", key)
	}
	return nil
}

// ParseStoredUserPreferences is the inverse of [UserPreferences.Serialize].
// Context says in errors where raw comes from.
func ParseStoredUserPreferences(raw, context string) (UserPreferences, error) {
	return parseStored(raw, context, "preferences", ParseUserPreferences)
}
