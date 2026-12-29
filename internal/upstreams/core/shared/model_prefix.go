package shared

import (
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// ModelForm is a way to write the id of a model.
type ModelForm string

const (
	Unprefixed ModelForm = "unprefixed"
	Prefixed   ModelForm = "prefixed"
)

var formOrder = []ModelForm{Unprefixed, Prefixed}

// ModelPrefixConfig puts a prefix before the model ids of an upstream.
type ModelPrefixConfig struct {
	Prefix      string      // ends with a slash
	Addressable []ModelForm // accepted in requests; not empty
	Listed      []ModelForm // shown in model lists; a subset of Addressable
}

// Object returns the JSON form.
func (c *ModelPrefixConfig) Object() *jsonx.Object {
	return jsonx.NewObject(jsonx.M("prefix", c.Prefix),
		jsonx.M("addressable", toArray(c.Addressable)), jsonx.M("listed", toArray(c.Listed)))
}

// ModelPrefixPattern matches valid prefixes, apart from their length.
var ModelPrefixPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+(\/[a-zA-Z0-9._-]+)*\/$`)

// ModelPrefixMaxLength is the maximum length of a prefix.
const ModelPrefixMaxLength = 64

// NormalizeModelPrefix validates the JSON form of a [ModelPrefixConfig]. The
// result is nil if there is none.
func NormalizeModelPrefix(input jsonx.Value) (*ModelPrefixConfig, error) {
	if input == nil || input == jsonx.Undefined {
		return nil, nil
	}
	if typeOf(input) != "object" {
		return nil, errors.New("modelPrefix must be an object or null")
	}
	object, _ := input.(*jsonx.Object) // nil for an array, which has no prefix
	prefix, _ := object.String("prefix")
	if !ModelPrefixPattern.MatchString(prefix) {
		return nil, errors.New("modelPrefix.prefix is invalid")
	}
	if len(prefix) > ModelPrefixMaxLength {
		return nil, fmt.Errorf("modelPrefix.prefix must be at most %d characters", ModelPrefixMaxLength)
	}
	addressable, err := canonicalForms(object.Field("addressable"), "addressable")
	if err != nil {
		return nil, err
	}
	listed, err := canonicalForms(object.Field("listed"), "listed")
	if err != nil {
		return nil, err
	}
	if len(addressable) == 0 {
		return nil, errors.New("modelPrefix.addressable must be non-empty")
	}
	for _, form := range listed {
		if !slices.Contains(addressable, form) {
			return nil, fmt.Errorf("modelPrefix.listed entry '%s' is not in modelPrefix.addressable", form)
		}
	}
	return &ModelPrefixConfig{prefix, addressable, listed}, nil
}

func canonicalForms(input jsonx.Value, field string) ([]ModelForm, error) {
	array, ok := input.(*jsonx.Array)
	if !ok {
		return nil, fmt.Errorf("modelPrefix.%s must be an array", field)
	}
	var given []ModelForm
	for _, item := range array.All() {
		form, ok := oneOf(item, formOrder)
		if !ok {
			return nil, fmt.Errorf("modelPrefix.%s entry must be 'unprefixed' or 'prefixed', got %s", field, stringify(item))
		}
		given = append(given, form)
	}
	return slices.DeleteFunc(slices.Clone(formOrder), func(form ModelForm) bool { return !slices.Contains(given, form) }), nil
}
