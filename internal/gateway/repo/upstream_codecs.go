package repo

import (
	"errors"
	"fmt"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// NewStoredSet returns the array representation of a set in stored state.
func NewStoredSet(values ...jsonx.Value) (*jsonx.Array, error) {
	items := uniqueValues(values)
	keys := make(map[jsonx.Value]string, len(items))
	for i, v := range items {
		item := canonicalizeStoredJSON(v)
		items[i] = item
		if len(items) > 1 && item != jsonx.Undefined {
			text, err := common.ToString(item)
			if err != nil {
				return nil, err
			}
			keys[item] = text
		}
	}
	slices.SortStableFunc(items, func(a, b jsonx.Value) int {
		if a == jsonx.Undefined {
			return 1
		}
		if b == jsonx.Undefined {
			return -1
		}
		return jsonx.Compare(keys[a], keys[b])
	})
	return jsonx.NewArray(items...), nil
}

// canonicalizeStoredJSON sorts the members of objects by UTF-16 code units, so
// that equal values have the same text. A raw number becomes {"rawJSON": text}.
func canonicalizeStoredJSON(value jsonx.Value) jsonx.Value {
	switch value := value.(type) {
	case *jsonx.Array:
		canonical := jsonx.NewArray()
		for _, item := range value.All() {
			canonical.Append(canonicalizeStoredJSON(item))
		}
		return canonical
	case *jsonx.Object:
		canonical := jsonx.NewObject()
		for _, key := range slices.SortedFunc(slices.Values(value.Keys()), jsonx.Compare) {
			if member := value.Field(key); member != jsonx.Undefined {
				canonical.Set(key, canonicalizeStoredJSON(member))
			}
		}
		return canonical
	case jsonx.Number:
		if value.IsRaw() {
			return jsonx.NewObject(jsonx.M("rawJSON", value.String()))
		}
	}
	return value
}

// serializeStoredState returns nil, for SQL NULL, if there is no state.
func serializeStoredState(value jsonx.Value) (*string, error) {
	if value == nil || value == jsonx.Undefined {
		return nil, nil
	}
	text, err := serializeStoredConfig(value)
	if err != nil {
		return nil, err
	}
	return &text, nil
}

// EqualStoredConfig compares values using the representation stored in SQLite.
func EqualStoredConfig(a, b jsonx.Value) (bool, error) {
	left, err := serializeStoredConfig(a)
	if err != nil {
		return false, err
	}
	right, err := serializeStoredConfig(b)
	return left == right, err
}

func serializeStoredConfig(value jsonx.Value) (string, error) {
	text, err := jsonx.Encode(canonicalizeStoredJSON(value))
	return string(text), err
}

func decodeUpstreamConfig(raw, id string) (jsonx.Value, error) {
	return parseStoredJSON(raw, "Malformed upstream config JSON for "+id)
}

func decodeUpstreamState(raw, id string) (jsonx.Value, error) {
	return parseStoredJSON(raw, "Malformed upstream state JSON for "+id)
}

func decodeUpstreamModel(raw, id string) (jsonx.Value, error) {
	return parseStoredJSON(raw, "Malformed upstream model JSON for "+id)
}

func decodeUpstreamManualModel(raw, id string) (jsonx.Value, error) {
	return parseStoredJSON(raw, "Malformed upstream manual model JSON for "+id)
}

func decodeUpstreamOptionOverrides(raw, id string) (jsonx.Value, error) {
	return parseStoredJSON(raw, "Malformed upstream option_overrides JSON for "+id)
}

func decodeDisabledPublicModelIDs(raw, id string) (jsonx.Value, error) {
	return parseStoredJSON(raw, "Malformed upstream disabled_public_model_ids JSON for "+id)
}

func decodeProxyFallbackList(raw, id string) (jsonx.Value, error) {
	return parseStoredJSON(raw, "Malformed upstream proxy_fallback_list_json for "+id)
}

// encodeUpstreamModel encodes a model or the configuration of a manual one.
func encodeUpstreamModel(model *jsonx.Object) string {
	return encodeJSON(canonicalizeStoredJSON(model))
}

func encodeProxyFallbackList(entries []shared.ProxyFallbackEntry) string {
	array := jsonx.NewArray()
	for _, entry := range entries {
		array.Append(entry.Object())
	}
	return encodeJSON(array)
}

func parseUpstreamKind(id, kind string) (string, error) {
	if err := shared.AssertUpstreamKind(kind); err != nil {
		return "", jsonx.WithCause(errorText("Invalid upstream kind for "+id), err)
	}
	return kind, nil
}

func parseUpstreamHue(id string, value jsonx.Value) (float64, error) {
	hue, err := shared.NormalizeUpstreamHue(value)
	if err != nil {
		return 0, jsonx.WithCause(errorText("Invalid upstream hue for "+id), err)
	}
	return hue, nil
}

// storedForms is the text of a column that holds a set of forms.
func storedForms(forms []shared.ModelForm) string {
	switch len(forms) {
	case 0:
		return "none"
	case 1:
		return string(forms[0])
	default:
		return "both"
	}
}

func formsFromStoredMode(mode, field, id string) ([]shared.ModelForm, error) {
	switch mode {
	case "none":
		return []shared.ModelForm{}, nil
	case "both":
		return []shared.ModelForm{shared.Unprefixed, shared.Prefixed}, nil
	case string(shared.Unprefixed), string(shared.Prefixed):
		return []shared.ModelForm{shared.ModelForm(mode)}, nil
	}
	return nil, fmt.Errorf("Invalid upstream %s for %s: %s", field, id, mode)
}

// modelPrefixColumns are the columns model_prefix, model_prefix_addressable and
// model_prefix_listed. All or none of them are nil.
type modelPrefixColumns struct{ prefix, addressable, listed *string }

func (c *modelPrefixColumns) targets() []any { return []any{&c.prefix, &c.addressable, &c.listed} }

func encodeModelPrefixColumns(config *shared.ModelPrefixConfig) (modelPrefixColumns, error) {
	if config == nil {
		return modelPrefixColumns{}, nil
	}
	config, err := shared.NormalizeModelPrefix(config.Object())
	if err != nil {
		return modelPrefixColumns{}, err
	}
	addressable, listed := storedForms(config.Addressable), storedForms(config.Listed)
	return modelPrefixColumns{&config.Prefix, &addressable, &listed}, nil
}

func (c *modelPrefixColumns) parse(id string) (*shared.ModelPrefixConfig, error) {
	if c.prefix == nil && c.addressable == nil && c.listed == nil {
		return nil, nil
	}
	if c.prefix == nil || c.addressable == nil || c.listed == nil {
		return nil, errors.New("Incomplete upstream model_prefix columns for " + id)
	}
	addressable, err := formsFromStoredMode(*c.addressable, "model_prefix_addressable", id)
	var listed []shared.ModelForm
	if err == nil {
		listed, err = formsFromStoredMode(*c.listed, "model_prefix_listed", id)
	}
	var config *shared.ModelPrefixConfig
	if err == nil {
		config, err = shared.NormalizeModelPrefix((&shared.ModelPrefixConfig{Prefix: *c.prefix, Addressable: addressable, Listed: listed}).Object())
	}
	if err != nil {
		return nil, jsonx.WithCause(errorText("Invalid upstream model_prefix columns for "+id), err)
	}
	return config, nil
}
