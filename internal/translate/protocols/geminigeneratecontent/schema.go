package geminigeneratecontent

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

var schemaTypes = map[string]string{
	"STRING": "string", "NUMBER": "number", "INTEGER": "integer", "BOOLEAN": "boolean", "ARRAY": "array", "OBJECT": "object", "NULL": "null",
}

var integerConstraints = []string{"minItems", "maxItems", "minLength", "maxLength", "minProperties", "maxProperties"}
var digits = regexp.MustCompile(`^[0-9]+$`)

func convertSchema(value jsonx.Value) (*jsonx.Object, error) {
	if value == nil || value == jsonx.Undefined {
		return nil, jsonx.TypeErrorf("Cannot destructure property 'type' of 'schema' as it is %s.", common.StringOf(value))
	}
	return SchemaToJSONSchema(enumerableObject(value))
}

// SchemaToJSONSchema converts a Gemini Schema, preserving unknown keywords.
func SchemaToJSONSchema(schema *jsonx.Object) (*jsonx.Object, error) {
	out := jsonx.NewObject()
	for k, v := range schema.All() {
		switch k {
		case "type", "nullable", "properties", "items", "anyOf", "propertyOrdering":
			continue
		}
		out.Set(k, v)
	}
	var properties *jsonx.Object
	if value := schema.Field("properties"); value != jsonx.Undefined {
		var err error
		properties, err = schemaProperties(value, schema.Field("propertyOrdering"))
		if err != nil {
			return nil, err
		}
	}
	typ := schema.Field("type")
	name, err := common.ToString(typ)
	if err != nil {
		return nil, err
	}
	if mapped, ok := schemaTypes[name]; ok {
		typ = mapped
	}
	// A missing type is still an own property for tool envelope object spread.
	out.Define("type", typ)
	if properties != nil {
		out.Set("properties", properties)
	}
	if item := schema.Field("items"); item != jsonx.Undefined {
		sub, err := convertSchema(item)
		if err != nil {
			return nil, err
		}
		out.Set("items", sub)
	}
	if schema.Field("anyOf") == nil {
		return nil, jsonx.TypeErrorf("Cannot read properties of null (reading 'map')")
	}
	if options, ok := schema.Array("anyOf"); ok {
		arr := jsonx.NewArray()
		for _, v := range options.All() {
			sub, err := convertSchema(v)
			if err != nil {
				return nil, err
			}
			arr.Append(sub)
		}
		out.Set("anyOf", arr)
	} else if schema.Field("anyOf") != jsonx.Undefined {
		return nil, jsonx.TypeErrorf("anyOf.map is not a function")
	}
	for _, key := range integerConstraints {
		v := schema.Field(key)
		if v == jsonx.Undefined {
			continue
		}
		s, err := common.ToString(v)
		if err != nil {
			return nil, err
		}
		if !digits.MatchString(s) {
			return nil, shared.NewInputError(fmt.Sprintf("Gemini Schema %s must be a non-negative integer.", key))
		}
		s = strings.TrimLeft(s, "0")
		if s == "" {
			s = "0"
		}
		if n, err := strconv.ParseUint(s, 10, 53); err == nil {
			out.Set(key, jsonx.Int(int64(n)))
		} else {
			raw, err := jsonx.RawNumber(s)
			if err != nil {
				return nil, err
			}
			out.Set(key, raw)
		}
	}
	if schema.Field("nullable") == true {
		return jsonx.NewObject(jsonx.M("anyOf", jsonx.NewArray(out, jsonx.NewObject(jsonx.M("type", "null"))))), nil
	}
	return out, nil
}

func schemaProperties(value, ordering jsonx.Value) (*jsonx.Object, error) {
	order, err := iterable(ordering, "(propertyOrdering ?? [])")
	if err != nil {
		return nil, err
	}
	if value == nil {
		return nil, jsonx.TypeErrorf("Cannot convert undefined or null to object")
	}
	props := enumerableObject(value)
	keys := make([]string, 0, order.Len()+props.Len())
	var keyError error
	for _, v := range order.All() {
		key, err := common.ToString(v)
		if err != nil {
			return nil, err
		}
		if a, ok := value.(*jsonx.Array); ok && key == "length" {
			props.Set(key, jsonx.Int(int64(a.Len())))
		}
		if _, ok := v.(string); !ok && props.Has(key) && keyError == nil {
			// Proxy ownKeys validates names only when the result is enumerated.
			keyError = jsonx.TypeErrorf("%s is not a valid property name", key)
		}
		keys = append(keys, key)
	}
	for key := range props.All() {
		keys = append(keys, key)
	}
	var converted *jsonx.Object
	if order.Len() > 0 {
		converted = jsonx.NewInsertionOrderedObjectWithError(keyError)
	} else {
		converted = jsonx.NewObject()
	}
	for _, key := range keys {
		value, ok := props.Get(key)
		if !ok || converted.Has(key) {
			continue
		}
		sub, err := convertSchema(value)
		if err != nil {
			return nil, err
		}
		converted.Set(key, sub)
	}
	return converted, nil
}

func jsonSchemaObject(v jsonx.Value) (*jsonx.Object, error) {
	switch x := v.(type) {
	case *jsonx.Object:
		return x, nil
	case bool:
		if x {
			return jsonx.NewObject(), nil
		}
		return jsonx.NewObject(jsonx.M("not", jsonx.NewObject())), nil
	}
	return nil, shared.NewInputError("The target protocol requires an object JSON Schema.")
}

func readSchema(o *jsonx.Object, google, standard string) (*jsonx.Object, error) {
	schema := nonNull(o, google)
	if v := o.Field(standard); v != jsonx.Undefined {
		if schema != jsonx.Undefined {
			return nil, shared.NewInputError(fmt.Sprintf("Gemini %s and %s are mutually exclusive.", google, standard))
		}
		return jsonSchemaObject(v)
	}
	if schema == jsonx.Undefined {
		return nil, nil
	}
	return convertSchema(schema)
}

func FunctionParameters(declaration *jsonx.Object) (*jsonx.Object, error) {
	return readSchema(declaration, "parameters", "parametersJsonSchema")
}

func ResponseSchema(config *jsonx.Object) (*jsonx.Object, error) {
	return readSchema(config, "responseSchema", "responseJsonSchema")
}
