package host

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	customdefaults "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var epoch1OptionOverridesSchema = zodx.Custom(func(v jsonx.Value) bool { return v != jsonx.Undefined }, "Invalid input").Transform(func(v jsonx.Value) (jsonx.Value, error) {
	return shared.ParseEpoch1OptionOverridesWire(v)
})

// Go storage and execution use the current contract. Fill only the newly
// introduced defaults when adapting a complete epoch1 provider options object;
// the existing provider controls its own original defaults.
func atomicPluginOptions(v *jsonx.Object, complete bool) (*jsonx.Object, error) {
	out, err := shared.ExpandEpoch1Dialect(v)
	if err != nil || v == nil {
		return out, err
	}
	if complete {
		for id, value := range customdefaults.DefaultOptions.All() {
			if !slices.Contains(shared.Epoch1UpstreamOptionIDs, id) && !out.Has(id) {
				out.Set(id, jsonx.Clone(value))
			}
		}
		// Current control-plane defaults use catalog order, independently of
		// the legacy runtime object's original vendorDialect position.
		ordered := jsonx.NewObject()
		for _, id := range shared.UpstreamOptionIDs {
			if value, exists := out.Get(id); exists {
				ordered.Set(id, value)
			}
		}
		for id, value := range out.All() {
			if !ordered.Has(id) {
				ordered.Set(id, value)
			}
		}
		out = ordered
	}
	return out, nil
}

// Project options to the v1 SDK. Do not misrepresent non-default independent
// options or nonrepresentable dialect tuples as a legacy enum.
func legacyPluginOptions(v *jsonx.Object, complete bool) (*jsonx.Object, error) {
	out, err := shared.ProjectEpoch1Dialect(v)
	if err != nil || out == nil {
		return out, err
	}
	for _, id := range out.Keys() {
		if slices.Contains(shared.Epoch1UpstreamOptionIDs, id) {
			continue
		}
		if value := out.Field(id); value != jsonx.Undefined && (!complete || !jsonx.Equal(customdefaults.DefaultOptions.Field(id), value)) {
			return nil, jsonx.TypeErrorf("Protocol option %s cannot be represented by epoch 1", id)
		}
		out.Delete(id)
	}
	return out, nil
}

func atomicPluginModels(v any, complete bool) ([]shared.Model, error) {
	models := modelList(v)
	for i, item := range models {
		if item == nil {
			continue
		}
		copy := item.ShallowCopy()
		for _, key := range []string{"options", "optionOverrides"} {
			if options, ok := copy.Object(key); ok {
				converted, err := atomicPluginOptions(options, complete && key == "options")
				if err != nil {
					return nil, err
				}
				copy.Set(key, converted)
			}
		}
		models[i] = copy
	}
	return models, nil
}

func legacyRecord(u *shared.UpstreamRecord) (*jsonx.Object, error) {
	v := record(u)
	if u == nil {
		return v, nil
	}
	options, err := legacyPluginOptions(u.OptionOverrides, false)
	if err != nil {
		return nil, err
	}
	v.Set("optionOverrides", options)
	return v, nil
}

func orderedLegacyCatalog(options *jsonx.Object) *jsonx.Object {
	if options == nil {
		return nil
	}
	out := jsonx.NewObject()
	for _, id := range shared.Epoch1UpstreamOptionIDs {
		if value, exists := options.Get(id); exists {
			out.Set(id, value)
		}
	}
	return out
}

func legacyModels(models []shared.Model) ([]shared.Model, error) {
	return legacyModelsProjected(models, legacyPluginOptions)
}

func legacyModelsProjected(models []shared.Model, project func(*jsonx.Object, bool) (*jsonx.Object, error)) ([]shared.Model, error) {
	if models == nil {
		return nil, nil
	}
	out := make([]shared.Model, len(models))
	for i, model := range models {
		if model == nil {
			continue
		}
		m := model.ShallowCopy()
		for _, key := range []string{"options", "optionOverrides"} {
			if options, ok := m.Object(key); ok {
				projected, err := project(options, key == "options")
				if err != nil {
					return nil, err
				}
				m.Set(key, projected)
			}
		}
		out[i] = m
	}
	return out, nil
}

// rewriteLegacyOptionEnvelope replaces only declared top-level option members.
// The rest of the original JS serialization is left byte-for-byte intact,
// including raw numbers, getters' results, and arbitrary provider config.
func rewriteLegacyOptionEnvelope(text string, fields map[string]bool) (string, error) {
	return rewriteJSONMembers(text, func(key string, value json.RawMessage) (string, error) {
		complete, ok := fields[key]
		if !ok {
			return string(value), nil
		}
		parsed, err := jsonx.Parse(string(value))
		if err != nil {
			return "", err
		}
		option, ok := parsed.(*jsonx.Object)
		if !ok {
			return string(value), nil
		}
		atomic, err := atomicPluginOptions(option, complete)
		if err != nil {
			return "", err
		}
		if jsonx.Equal(option, atomic) {
			return string(value), nil
		}
		encoded, err := jsonx.Encode(atomic)
		return string(encoded), err
	})
}

func rewriteJSONMembers(text string, rewrite func(string, json.RawMessage) (string, error)) (string, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	first, err := dec.Token()
	if err != nil {
		return "", err
	}
	if first != json.Delim('{') {
		return text, nil
	}
	var result strings.Builder
	previous := 0
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return "", err
		}
		var value json.RawMessage
		if err = dec.Decode(&value); err != nil {
			return "", err
		}
		encoded, err := rewrite(key.(string), value)
		if err != nil {
			return "", err
		}
		if encoded == string(value) {
			continue
		}
		end := int(dec.InputOffset())
		start := end - len(value)
		result.WriteString(text[previous:start])
		result.WriteString(encoded)
		previous = end
	}
	result.WriteString(text[previous:])
	return result.String(), nil
}

var legacyModelOptionEnvelope = map[string]bool{"options": true, "optionOverrides": false}
var legacySerializedOptionEnvelope = map[string]bool{"option_defaults": true, "option_overrides": false}

func legacyBase(base *jsonx.Object) (*jsonx.Object, error) {
	copy := base.ShallowCopy()
	for key, complete := range legacySerializedOptionEnvelope {
		if options, ok := copy.Object(key); ok {
			converted, err := legacyPluginOptions(options, complete)
			if err != nil {
				return nil, err
			}
			if complete {
				converted = orderedLegacyCatalog(converted)
			}
			copy.Set(key, converted)
		}
	}
	return copy, nil
}

func atomicRecordOptions(base *jsonx.Object) (*jsonx.Object, error) {
	copy := base.ShallowCopy()
	for key, complete := range legacySerializedOptionEnvelope {
		if options, ok := copy.Object(key); ok {
			converted, err := atomicPluginOptions(options, complete)
			if err != nil {
				return nil, err
			}
			copy.Set(key, converted)
		}
	}
	return copy, nil
}

func legacyManualValues(values []jsonx.Value) ([]jsonx.Value, error) {
	if values == nil {
		return nil, nil
	}
	out := make([]jsonx.Value, len(values))
	for i, v := range values {
		model, ok := v.(*jsonx.Object)
		if !ok {
			out[i] = v
			continue
		}
		projected, err := legacyModels([]shared.Model{model})
		if err != nil {
			return nil, err
		}
		out[i] = projected[0]
	}
	return out, nil
}

func legacyManualValue(value jsonx.Value) (jsonx.Value, error) {
	if array, ok := value.(*jsonx.Array); ok {
		values, err := legacyManualValues(array.Items())
		if err != nil {
			return nil, err
		}
		return jsonx.NewArray(values...), nil
	}
	return value, nil
}

// Project only the response types of the explicitly bound upstream repository
// operations, rather than recursively inspecting plugin-defined config values.
func legacyUpstreamRepoValue(value any) (any, error) {
	switch v := value.(type) {
	case *repo.StoredUpstream:
		if v == nil {
			return nil, nil
		}
		record, err := legacyRecord(&v.UpstreamRecord)
		if err != nil {
			return nil, err
		}
		record.Assign(StoredFields(v))
		return record, nil
	case []*repo.StoredUpstream:
		items := make([]any, len(v))
		for i, row := range v {
			converted, err := legacyUpstreamRepoValue(row)
			if err != nil {
				return nil, err
			}
			items[i] = converted
		}
		return items, nil
	case *jsonx.Object:
		models, err := legacyModels([]shared.Model{v})
		if err != nil {
			return nil, err
		}
		return models[0], nil
	case []repo.StoredModelEntry:
		items := make([]any, len(v))
		for i, row := range v {
			model, err := legacyUpstreamRepoValue(row.Model)
			if err != nil {
				return nil, err
			}
			items[i] = object("source", string(row.Source), "model", model)
		}
		return items, nil
	case []*repo.ResolvedModel:
		items := make([]any, len(v))
		for i, row := range v {
			model, err := legacyUpstreamRepoValue(row.Model)
			if err != nil {
				return nil, err
			}
			upstream, err := legacyUpstreamRepoValue(row.Upstream)
			if err != nil {
				return nil, err
			}
			items[i] = object("matchedInputId", row.MatchedInputID, "matchedForm", string(row.MatchedForm), "upstream", upstream, "model", model)
		}
		return items, nil
	case repo.ManualModelValues:
		return legacyManualValues(v)
	case *repo.UpstreamCatalog:
		if v == nil {
			return nil, nil
		}
		models := make(map[string][]jsonx.Value, len(v.ModelsByUpstream))
		for id, values := range v.ModelsByUpstream {
			projected, err := legacyManualValues(values)
			if err != nil {
				return nil, err
			}
			models[id] = projected
		}
		return object("upstreams", repoValue(v.Upstreams), "modelsByUpstream", repoSortedMap(models)), nil
	default:
		return repoValue(value), nil
	}
}

// The external upstream response/export envelope explicitly contains
// manual_models. Convert only each member's top-level option fields.
func rewriteSerializedUpstreamOptions(text string) (string, error) {
	text, err := rewriteLegacyOptionEnvelope(text, legacySerializedOptionEnvelope)
	if err != nil {
		return "", err
	}
	return rewriteJSONMembers(text, func(key string, value json.RawMessage) (string, error) {
		if key != "manual_models" {
			return string(value), nil
		}
		raw := string(value)
		dec := json.NewDecoder(strings.NewReader(raw))
		first, err := dec.Token()
		if err != nil {
			return "", err
		}
		if first != json.Delim('[') {
			return raw, nil
		}
		var result strings.Builder
		previous := 0
		for dec.More() {
			var item json.RawMessage
			if err := dec.Decode(&item); err != nil {
				return "", err
			}
			converted, err := rewriteLegacyOptionEnvelope(string(item), legacyModelOptionEnvelope)
			if err != nil {
				return "", err
			}
			if converted == string(item) {
				continue
			}
			end := int(dec.InputOffset())
			result.WriteString(raw[previous : end-len(item)])
			result.WriteString(converted)
			previous = end
		}
		result.WriteString(raw[previous:])
		return result.String(), nil
	})
}
