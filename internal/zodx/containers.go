package zodx

import (
	"context"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// ArrayType is a schema for arrays.
type ArrayType struct{ *Type }

// Array accepts arrays whose elements match element.
func Array(element Schema) ArrayType {
	return ArrayType{&Type{parse: func(ctx context.Context, input jsonx.Value) (Result, error) {
		array, ok := input.(*jsonx.Array)
		if !ok {
			return invalidType("array", input), nil
		}
		return runElements(ctx, array, func(int) Schema { return element }, array.Len())
	}}}
}

// runElements validates the first n elements.
func runElements(ctx context.Context, array *jsonx.Array, schema func(i int) Schema, n int) (Result, error) {
	items := make([]jsonx.Value, n)
	var issues []Issue
	for i := range items {
		element, err := schema(i).Run(ctx, array.At(i))
		if err != nil {
			return Result{}, err
		}
		items[i] = element.Value
		issues = append(issues, under(i, element.Issues)...)
	}
	return Result{jsonx.NewArray(items...), issues}, nil
}

// Message is [Type.Message].
func (t ArrayType) Message(message string) ArrayType { return ArrayType{t.Type.Message(message)} }

// Min requires a number of elements.
func (t ArrayType) Min(length int, message ...string) ArrayType {
	return ArrayType{t.with(minLength(length, message))}
}

// Max limits the number of elements.
func (t ArrayType) Max(length int, message ...string) ArrayType {
	return ArrayType{t.with(maxLength(length, message))}
}

// NonEmpty is Min(1).
func (t ArrayType) NonEmpty(message ...string) ArrayType { return t.Min(1, message...) }

// Tuple accepts arrays with exactly one element per item.
func Tuple(items ...Schema) *Type {
	size := func(code, member string) Issue {
		limit := float64(len(items))
		return newIssue(aborting, boundMessage(code, "array", limit, true, "items"),
			jsonx.M("code", code), jsonx.M(member, jsonx.Float(limit)), jsonx.M("inclusive", true), jsonx.M("origin", "array"))
	}
	return &Type{parse: func(ctx context.Context, input jsonx.Value) (Result, error) {
		array, ok := input.(*jsonx.Array)
		if !ok {
			return invalidType("tuple", input), nil
		}
		if array.Len() < len(items) {
			return Result{input, []Issue{size("too_small", "minimum")}}, nil
		}
		result, err := runElements(ctx, array, func(i int) Schema { return items[i] }, len(items))
		if array.Len() > len(items) {
			result.Issues = append([]Issue{size("too_big", "maximum")}, result.Issues...)
		}
		return result, err
	}}
}

// asObject returns v as an object. A raw number is one with the member rawJSON.
func asObject(v jsonx.Value) (*jsonx.Object, bool) {
	if number, ok := v.(jsonx.Number); ok && number.IsRaw() {
		return jsonx.NewObject(jsonx.M("rawJSON", number.String())), true
	}
	object, ok := v.(*jsonx.Object)
	return object, ok
}

// protoKey never becomes a member of a result.
const protoKey = "__proto__"

// Field is a member of an object schema.
type Field struct {
	Name   string
	Schema Schema
}

// F is shorthand for a Field literal.
func F(name string, schema Schema) Field { return Field{name, schema} }

// A foreign object parser may distinguish an absent key from an explicit undefined.
type missingParser interface {
	RunMissing(context.Context) (Result, error)
}

func (f Field) parse(ctx context.Context, value jsonx.Value, present bool) (Result, error) {
	if !present {
		if parser, ok := f.Schema.(missingParser); ok {
			return parser.RunMissing(ctx)
		}
		value = jsonx.Undefined
	}
	return f.Schema.Run(ctx, value)
}

type unknownKeys uint8

const (
	dropUnknown unknownKeys = iota
	rejectUnknown
	keepUnknown
)

// ObjectType is a schema for objects.
type ObjectType struct {
	*Type
	unknown unknownKeys
}

// Object accepts objects with the given members and drops all others. Members
// are validated and returned in the order of fields.
func Object(fields ...Field) ObjectType { return newObject(dropUnknown, fields) }

// StrictObject is [Object] but rejects other members.
func StrictObject(fields ...Field) ObjectType { return newObject(rejectUnknown, fields) }

// LooseObject is [Object] but keeps other members, after those of fields.
func LooseObject(fields ...Field) ObjectType { return newObject(keepUnknown, fields) }

func newObject(unknown unknownKeys, fields []Field) ObjectType {
	// A shape enumerates in Object.keys order, including integer keys added by Extend.
	known := jsonx.NewObject()
	for _, field := range fields {
		known.Set(field.Name, field.Schema)
	}
	fields = make([]Field, 0, known.Len())
	for name, schema := range known.All() {
		fields = append(fields, F(name, schema.(Schema)))
	}
	return ObjectType{unknown: unknown, Type: &Type{fields: fields, parse: func(ctx context.Context, input jsonx.Value) (Result, error) {
		object, ok := asObject(input)
		if !ok {
			return invalidType("object", input), nil
		}
		output := jsonx.NewObject()
		var issues []Issue
		for _, field := range fields {
			value, present := object.Get(field.Name)
			if !present {
				if t, ok := field.Schema.(*Type); ok && t.skipMissing {
					continue
				}
			}
			member, err := field.parse(ctx, value, present)
			if err != nil {
				return Result{}, err
			}
			if !present && !field.Schema.Optional() {
				if len(member.Issues) == 0 {
					member.Issues = []Issue{{
						Message:  typeMessage("nonoptional", jsonx.Undefined),
						fields:   missingMember,
						severity: aborting,
					}}
				}
				member.Value = jsonx.Undefined
			}
			if present || member.Value != jsonx.Undefined {
				output.Define(field.Name, member.Value)
			}
			issues = append(issues, under(field.Name, member.Issues)...)
		}
		if unknown == dropUnknown {
			return Result{output, issues}, nil
		}
		var rejected []string
		for key, value := range object.All() {
			switch {
			case known.Has(key):
			case unknown == rejectUnknown:
				rejected = append(rejected, key)
			case key != protoKey:
				output.Define(key, value)
			}
		}
		if rejected != nil {
			issues = append(issues, unrecognizedKeys(rejected))
		}
		return Result{output, issues}, nil
	}}}
}

var missingMember = jsonx.NewObject(
	jsonx.M("code", "invalid_type"), jsonx.M("expected", "nonoptional"), jsonx.M("path", nil), jsonx.M("message", nil))

const unrecognizedKeysCode = "unrecognized_keys"

func unrecognizedKeys(keys []string) Issue {
	values := jsonx.NewArray()
	for _, key := range keys {
		values.Append(key)
	}
	message := "Unrecognized key: "
	if len(keys) > 1 {
		message = "Unrecognized keys: "
	}
	return newIssue(continuable, message+`"`+strings.Join(keys, `", "`)+`"`,
		jsonx.M("code", unrecognizedKeysCode), jsonx.M("keys", values))
}

// Message is [Type.Message].
func (t ObjectType) Message(message string) ObjectType {
	t.Type = t.Type.Message(message)
	return t
}

// Extend returns a schema with additional members. A field of the same name is
// replaced in place. Checks and message are not carried over.
func (t ObjectType) Extend(fields ...Field) ObjectType {
	extended := slices.Clone(t.fields)
	for _, field := range fields {
		at := slices.IndexFunc(extended, func(f Field) bool { return f.Name == field.Name })
		if at >= 0 {
			extended[at] = field
		} else {
			extended = append(extended, field)
		}
	}
	return newObject(t.unknown, extended)
}

// Omit returns a schema without the named members. Checks and message are not
// carried over.
func (t ObjectType) Omit(names ...string) ObjectType {
	return newObject(t.unknown, slices.DeleteFunc(slices.Clone(t.fields), func(f Field) bool {
		return slices.Contains(names, f.Name)
	}))
}

// Fields returns the members in order. The slice must not be modified.
func (t ObjectType) Fields() []Field { return t.fields }

// Record accepts objects with arbitrary keys that match key, a schema for
// strings, and values that match value.
func Record(key, value Schema) *Type {
	return &Type{parse: func(ctx context.Context, input jsonx.Value) (Result, error) {
		object, ok := asObject(input)
		if !ok {
			return invalidType("record", input), nil
		}
		output := jsonx.NewObject()
		var issues []Issue
		for name, member := range object.All() {
			if name == protoKey {
				continue
			}
			parsedKey, err := key.Run(ctx, name)
			if err != nil {
				return Result{}, err
			}
			if len(parsedKey.Issues) > 0 {
				issue := newIssue(aborting, "Invalid key in record", jsonx.M("code", "invalid_key"),
					jsonx.M("origin", "record"), jsonx.M("issues", issueObjects(parsedKey.Issues)))
				issue.Path = []any{name}
				issues = append(issues, issue)
				continue
			}
			parsed, err := value.Run(ctx, member)
			if err != nil {
				return Result{}, err
			}
			output.Define(parsedKey.Value.(string), parsed.Value)
			issues = append(issues, under(name, parsed.Issues)...)
		}
		return Result{output, issues}, nil
	}}
}
