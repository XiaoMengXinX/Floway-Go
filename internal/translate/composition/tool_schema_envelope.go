package composition

import (
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

// Some upstreams reject or mishandle tool schemas with a combinator such as
// anyOf at the root. The whole schema is then moved to a property, and the
// arguments of calls are wrapped and unwrapped accordingly.

const (
	envelopeKey     = "arguments"
	envelopePointer = "#/properties/" + envelopeKey
)

var (
	rootCombinators      = []string{"oneOf", "anyOf", "allOf"}
	unionCombinators     = []string{"oneOf", "anyOf"}
	dynamicRecursionKeys = []string{"$recursiveRef", "$recursiveAnchor", "$dynamicRef", "$dynamicAnchor"}

	// Keywords whose value is a map of schemas, an array of schemas or a schema.
	schemaMapKeywords   = []string{"$defs", "definitions", "dependencies", "dependentSchemas", "patternProperties", "properties"}
	schemaArrayKeywords = []string{"oneOf", "anyOf", "allOf", "items", "prefixItems"}
	schemaValueKeywords = []string{
		"additionalItems", "additionalProperties", "contains", "contentSchema", "else", "if", "items", "not",
		"propertyNames", "then", "unevaluatedItems", "unevaluatedProperties",
	}
)

// NameSet holds tool names as they are on the wire, where a missing name or
// one that is not a string is a name like any other.
type NameSet map[jsonx.Value]bool

func nameSetKey(value jsonx.Value) (jsonx.Value, bool) {
	if value == nil || value == jsonx.Undefined || reflect.TypeOf(value).Comparable() {
		return value, true
	}
	return nil, false
}

// Add records value if it is not already present.
func (s *NameSet) Add(value jsonx.Value) {
	if *s == nil {
		*s = NameSet{}
	}
	if key, ok := nameSetKey(value); ok {
		(*s)[key] = true
	}
}

// Has reports whether value is present.
func (s NameSet) Has(value jsonx.Value) bool {
	key, ok := nameSetKey(value)
	if !ok {
		return false
	}
	return s[key]
}

// EnvelopeRootToolSchemas wraps the parameters of functions that have a root
// combinator, and the arguments of earlier calls of them. names holds those
// functions as written. It is applied after [AllocateToolNames].
func EnvelopeRootToolSchemas(request ir.Header, turns []ir.Turn) (_ ir.Header, _ []ir.Turn, names NameSet, err error) {
	names = NameSet{}
	for _, tool := range request.Tools {
		value := tool.Field("parameters")
		if tool.Field("type") != "function" || value == jsonx.Undefined {
			continue
		}
		parameters, err := common.ReadableObject(value, rootCombinators[0])
		if err != nil {
			return ir.Header{}, nil, nil, err
		}
		if hasRootCombinator(parameters) {
			names.Add(tool.Field("name"))
		}
	}
	if len(names) == 0 {
		return request, turns, names, nil
	}
	tools := slices.Clone(request.Tools)
	for i, tool := range tools {
		if tool.Field("type") != "function" || !names.Has(tool.Field("name")) {
			continue
		}
		parameters, err := common.ReadableObject(tool.Field("parameters"), "type")
		if err != nil {
			return ir.Header{}, nil, nil, err
		}
		enveloped, err := envelopeSchema(parameters)
		if err != nil {
			return ir.Header{}, nil, nil, err
		}
		tools[i] = tool.ShallowCopy()
		tools[i].Set("parameters", enveloped)
	}
	request.Tools = tools

	turns = slices.Clone(turns)
	for i, turn := range turns {
		if turn.Kind != ir.AssistantTurn {
			continue
		}
		turns[i].Items = slices.Clone(turn.Items)
		for j, item := range turn.Items {
			kind, _ := item.String("type")
			if kind == "function_call" && names.Has(item.Field("name")) {
				turns[i].Items[j] = item.ShallowCopy()
				turns[i].Items[j].Set("arguments", wrapToolArguments(item.Field("arguments")))
			}
		}
	}
	return request, turns, names, nil
}

// wrapToolArguments wraps the arguments of an earlier call, which may be missing
// or not be an object.
func wrapToolArguments(arguments jsonx.Value) string {
	value := jsonx.NewObject()
	if arguments != jsonx.Undefined {
		if text, ok := arguments.(string); ok {
			parsed, _ := jsonx.Parse(text)
			value, ok = parsed.(*jsonx.Object)
			if !ok {
				value = jsonx.NewObject(jsonx.M("raw_arguments", text))
			}
		} else {
			value = jsonx.NewObject(jsonx.M("raw_arguments", arguments))
		}
	}
	return common.JSONText(jsonx.NewObject(jsonx.M(envelopeKey, value)))
}

// UnwrapToolArguments returns the arguments of a function in names as the client
// expects them. isObject is false if they are not a JSON object; arguments
// without the envelope are returned as they are.
func UnwrapToolArguments(wrapped string) (arguments string, isObject bool) {
	value, err := jsonx.Parse(wrapped)
	object, _ := value.(*jsonx.Object)
	inner, ok := object.Get(envelopeKey)
	if err != nil || !ok {
		return wrapped, false
	}
	_, isObject = inner.(*jsonx.Object)
	return common.JSONText(inner), isObject
}

func hasRootCombinator(schema *jsonx.Object) bool {
	return slices.ContainsFunc(rootCombinators, func(key string) bool {
		_, ok := schema.Array(key)
		return ok
	})
}

func envelopeSchema(schema *jsonx.Object) (*jsonx.Object, error) {
	normalized, err := normalizeEnveloped(schema)
	if err != nil {
		return nil, err
	}
	return jsonx.NewObject(
		jsonx.M("type", "object"),
		jsonx.M("properties", jsonx.NewObject(jsonx.M(envelopeKey, normalized))),
		jsonx.M("required", jsonx.NewArray(envelopeKey)),
		jsonx.M("additionalProperties", false),
	), nil
}

// mapReferences replaces every $ref in a schema that is resolved against the
// root of the schema. Unchanged parts are shared with the result.
func mapReferences(schema *jsonx.Object, replace func(ref string) string) (*jsonx.Object, error) {
	for _, key := range dynamicRecursionKeys {
		if schema.Has(key) {
			return nil, shared.NewInputError("Cannot translate a tool schema with a root combinator and dynamic recursive references.")
		}
	}
	if _, ok := schema.String("$id"); ok {
		// References inside are relative to the new base. The check above still
		// applies to everything inside.
		replace = nil
	}
	mapped := schema
	set := func(key string, value jsonx.Value) {
		if mapped == schema {
			mapped = schema.ShallowCopy()
		}
		mapped.Set(key, value)
	}
	mapSchema := func(value jsonx.Value) (jsonx.Value, error) {
		schema, ok := value.(*jsonx.Object)
		if !ok {
			return value, nil
		}
		return mapReferences(schema, replace)
	}
	for key, value := range schema.All() {
		var result jsonx.Value
		var err error
		switch value := value.(type) {
		case string:
			if key != "$ref" || replace == nil {
				continue
			}
			result = replace(value)
		case *jsonx.Array:
			if !slices.Contains(schemaArrayKeywords, key) {
				continue
			}
			result, err = mapSchemaArray(value, mapSchema)
		case *jsonx.Object:
			switch {
			case slices.Contains(schemaMapKeywords, key):
				result, err = mapSchemaMap(value, mapSchema)
			case slices.Contains(schemaValueKeywords, key):
				result, err = mapSchema(value)
			default:
				continue
			}
		default:
			continue
		}
		if err != nil {
			return nil, err
		}
		if result != value {
			set(key, result)
		}
	}
	return mapped, nil
}

func mapSchemaArray(schemas *jsonx.Array, mapSchema func(jsonx.Value) (jsonx.Value, error)) (jsonx.Value, error) {
	mapped := schemas
	for i, item := range schemas.All() {
		result, err := mapSchema(item)
		if err != nil {
			return nil, err
		}
		if result != item {
			if mapped == schemas {
				mapped = schemas.ShallowCopy()
			}
			mapped.Set(i, result)
		}
	}
	return mapped, nil
}

// A spread creates an ordinary object even for a map with custom key order.
func spreadSchemaMap(source *jsonx.Object) *jsonx.Object {
	result := jsonx.NewObject()
	result.Assign(source)
	return result
}

func mapSchemaMap(schemas *jsonx.Object, mapSchema func(jsonx.Value) (jsonx.Value, error)) (jsonx.Value, error) {
	mapped := schemas
	for key, item := range schemas.All() {
		result, err := mapSchema(item)
		if err != nil {
			return nil, err
		}
		if result != item {
			if mapped == schemas {
				mapped = spreadSchemaMap(schemas)
			}
			mapped.Set(key, result)
		}
	}
	return mapped, nil
}

// rewriteLocalReference adapts a reference to the new position of the schema.
func rewriteLocalReference(ref string) string {
	if ref == "#" || strings.HasPrefix(ref, "#/") {
		return envelopePointer + ref[1:]
	}
	return ref
}

// stringList returns an array of strings, or nil for anything else.
func stringList(value jsonx.Value) (list []string, ok bool) {
	array, ok := value.(*jsonx.Array)
	if !ok {
		return nil, false
	}
	for _, item := range array.All() {
		text, ok := item.(string)
		if !ok {
			return nil, false
		}
		list = append(list, text)
	}
	return list, true
}

// normalizeEnveloped returns the schema for its place in the envelope. Object
// constraints beside a root combinator, which some upstreams do not accept,
// are moved into the branches of the combinator where that is equivalent.
func normalizeEnveloped(schema *jsonx.Object) (*jsonx.Object, error) {
	kind, _ := schema.String("type")
	isObject := kind == "object"
	properties, hasProperties := schema.Object("properties")
	required, hasRequired := stringList(schema.Field("required"))
	hasAdditional := schema.Has("additionalProperties")
	isSubstantive := properties.Len() > 0 || len(required) > 0 || hasAdditional
	_, hasAllOf := schema.Array("allOf")
	union := ""
	for _, key := range unionCombinators {
		if branches, _ := schema.Array(key); branches.Len() > 0 {
			union = key
			break
		}
	}
	canNormalize := (isObject || hasProperties || hasRequired || hasAdditional) && (!isSubstantive || hasAllOf || union != "")

	// References to the root's properties continue to work through a copy of the
	// constraints in $defs.
	definitions, _ := schema.Object("$defs")
	definition := ""
	if canNormalize && properties.Len() > 0 {
		definition = allocateDefinition(definitions)
	}
	isReferenced := false
	rewritten, err := mapReferences(schema, func(ref string) string {
		if definition != "" && (ref == "#/properties" || strings.HasPrefix(ref, "#/properties/")) {
			isReferenced = true
			return envelopePointer + "/$defs/" + definition + ref[1:]
		}
		return rewriteLocalReference(ref)
	})
	if err != nil || !canNormalize {
		return rewritten, err
	}

	constraints := jsonx.NewObject(jsonx.M("type", "object"))
	if properties.Len() > 0 {
		constraints.Set("properties", rewritten.Field("properties"))
	}
	if len(required) > 0 {
		constraints.Set("required", rewritten.Field("required"))
	}
	if hasAdditional {
		constraints.Set("additionalProperties", rewritten.Field("additionalProperties"))
	}
	normalized := rewritten.ShallowCopy()
	// Assigning to __proto__ on an ordinary object creates no own property.
	normalized.Delete("__proto__")
	for _, moved := range []struct {
		key string
		is  bool
	}{
		{"type", isObject}, {"properties", hasProperties}, {"required", hasRequired}, {"additionalProperties", hasAdditional},
	} {
		if moved.is {
			normalized.Delete(moved.key)
		}
	}
	if isReferenced {
		definitions, _ := rewritten.Object("$defs")
		definitions = definitions.ShallowCopy()
		definitions.Set(definition, constraints)
		normalized.Set("$defs", definitions)
	}

	target := union
	if hasAllOf {
		target = "allOf"
	}
	if target == "" {
		return normalized, nil
	}
	old, _ := normalized.Array(target)
	branches := jsonx.NewArray()
	if hasAllOf && isSubstantive {
		branches.Append(constraints)
	}
	for _, branch := range old.All() {
		switch {
		case !hasAllOf && isSubstantive:
			branch = constrainBranch(branch, constraints)
		case isObject:
			branch = ensureObjectType(branch)
		}
		branches.Append(branch)
	}
	normalized.Set(target, branches)
	return normalized, nil
}

func allocateDefinition(definitions *jsonx.Object) string {
	const base = "envelopedRootObject"
	name := base
	for n := 2; definitions.Has(name); n++ {
		name = base + "_" + strconv.Itoa(n)
	}
	return name
}

// ensureObjectType adds the type to a branch that does not say what it accepts.
func ensureObjectType(value jsonx.Value) jsonx.Value {
	branch, ok := value.(*jsonx.Object)
	if _, isReference := branch.String("$ref"); !ok || isReference || branch.Has("type") || hasRootCombinator(branch) {
		return value
	}
	typed := jsonx.NewObject(jsonx.M("type", "object"))
	typed.Assign(branch)
	return typed
}

// constrainBranch returns a schema for what both branch and constraints accept.
func constrainBranch(value jsonx.Value, constraints *jsonx.Object) jsonx.Value {
	if value == any(true) {
		return constraints
	}
	branch, ok := value.(*jsonx.Object)
	if !ok {
		return value
	}
	_, isReference := branch.String("$ref")
	if kind, hasType := branch.Get("type"); isReference || hasRootCombinator(branch) || hasType && kind != any("object") {
		return bothOf(constraints, branch)
	}

	merged := branch.ShallowCopy()
	merged.Set("type", "object")
	if properties, ok := constraints.Object("properties"); ok {
		properties = spreadSchemaMap(properties)
		own, _ := branch.Object("properties")
		for name, schema := range own.All() {
			if inherited, ok := properties.Get(name); ok {
				if shared.SameJSONValue(inherited, schema) {
					continue
				}
				schema = bothOf(inherited, schema)
			} else if name == "__proto__" {
				continue
			}
			properties.Set(name, schema)
		}
		merged.Set("properties", properties)
	}
	inherited, _ := stringList(constraints.Field("required"))
	own, hasOwn := stringList(branch.Field("required"))
	if len(inherited) > 0 || hasOwn {
		required := jsonx.NewArray()
		seen := map[string]bool{}
		for _, name := range slices.Concat(inherited, own) {
			if !seen[name] {
				seen[name] = true
				required.Append(name)
			}
		}
		merged.Set("required", required)
	}
	merged.Set("additionalProperties",
		mergeAdditionalProperties(constraints.Field("additionalProperties"), branch.Field("additionalProperties")))
	return merged
}

func bothOf(first, second jsonx.Value) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("allOf", jsonx.NewArray(first, second)))
}

// mergeAdditionalProperties combines two values, either of which may be missing.
func mergeAdditionalProperties(parent, child jsonx.Value) jsonx.Value {
	switch {
	case parent == jsonx.Undefined:
		return child
	case child == jsonx.Undefined:
		return parent
	case parent == any(false) || child == any(false):
		return false
	case parent == any(true):
		return child
	case child == any(true) || shared.SameJSONValue(parent, child):
		return parent
	}
	return bothOf(parent, child)
}
