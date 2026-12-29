package zodx

import (
	"context"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Nullable accepts null besides the values of schema.
func Nullable(schema Schema) *Type {
	return &Type{optional: schema.Optional(), parse: func(ctx context.Context, input jsonx.Value) (Result, error) {
		if input == nil {
			return Result{}, nil
		}
		return schema.Run(ctx, input)
	}}
}

// Optional allows missing members and preserves inner defaults.
func Optional(schema Schema) *Type {
	return &Type{optional: true, parse: func(ctx context.Context, input jsonx.Value) (Result, error) {
		if input == jsonx.Undefined {
			if schema.Optional() {
				result, err := schema.Run(ctx, input)
				if err != nil || len(result.Issues) == 0 {
					return result, err
				}
			}
			return Result{Value: input}, nil
		}
		return schema.Run(ctx, input)
	}}
}

// ExactOptional makes schema the schema of an object member that may be missing.
// Unlike with [Optional], jsonx.Undefined itself is a value for schema to judge.
func ExactOptional(schema Schema) *Type {
	return &Type{optional: true, skipMissing: true, parse: schema.Run}
}

// Default is [Optional] with a value for the missing member. The value is
// returned as is, without validation or transforms.
func Default(schema Schema, value jsonx.Value) *Type {
	return &Type{optional: true, parse: func(ctx context.Context, input jsonx.Value) (Result, error) {
		if input == jsonx.Undefined {
			return Result{Value: jsonx.Clone(value)}, nil
		}
		return schema.Run(ctx, input)
	}}
}

// Pipe validates with in and passes the result to out, unless in reports
// anything but unrecognized keys.
func Pipe(in, out Schema) *Type {
	return &Type{optional: in.Optional(), parse: func(ctx context.Context, input jsonx.Value) (Result, error) {
		left, err := in.Run(ctx, input)
		if err != nil {
			return Result{}, err
		}
		for _, issue := range left.Issues {
			if issue.Code() != unrecognizedKeysCode {
				return left, nil
			}
		}
		right, err := out.Run(ctx, left.Value)
		right.Issues = append(left.Issues, right.Issues...)
		return right, err
	}}
}

// Transform converts every value. An error becomes an issue with its message.
func Transform(convert func(v jsonx.Value) (jsonx.Value, error)) *Type {
	return &Type{parse: func(_ context.Context, input jsonx.Value) (Result, error) {
		value, err := convert(input)
		if err != nil {
			return Result{Value: input, Issues: []Issue{customIssue(aborting, err.Error())}}, nil
		}
		return Result{Value: value}, nil
	}}
}

// Preprocess converts a value before schema validates it.
func Preprocess(convert func(v jsonx.Value) jsonx.Value, schema Schema) *Type {
	return &Type{optional: schema.Optional(), parse: func(ctx context.Context, input jsonx.Value) (Result, error) {
		return schema.Run(ctx, convert(input))
	}}
}

// Union accepts what any option accepts. The first match wins.
func Union(options ...Schema) *Type {
	return &Type{optional: slices.ContainsFunc(options, Schema.Optional), parse: func(ctx context.Context, input jsonx.Value) (Result, error) {
		results := make([]Result, len(options))
		var closest []Result // those with nothing but failed checks
		for i, option := range options {
			result, err := option.Run(ctx, input)
			if err != nil {
				return Result{}, err
			}
			if len(result.Issues) == 0 {
				return result, nil
			}
			results[i] = result
			if !isAborted(result.Issues) {
				closest = append(closest, result)
			}
		}
		if len(closest) == 1 {
			return closest[0], nil
		}
		errors := jsonx.NewArray()
		for _, result := range results {
			errors.Append(issueObjects(result.Issues))
		}
		return Result{input, []Issue{newIssue(aborting, invalidInput,
			jsonx.M("code", "invalid_union"), jsonx.M("errors", errors))}}, nil
	}}
}

func isAborted(issues []Issue) bool {
	for _, issue := range issues {
		if issue.severity != continuable {
			return true
		}
	}
	return false
}

// ObjectOption is an object schema of this package, possibly with refinements.
type ObjectOption interface {
	Schema
	literalsOf(member string) []jsonx.Value
}

// literalsOf returns the values that the member, a literal or an enum, can have.
func (t *Type) literalsOf(member string) []jsonx.Value {
	for _, field := range t.fields {
		if field.Name == member {
			if literal, ok := field.Schema.(*Type); ok {
				return literal.literals
			}
		}
	}
	return nil
}

// DiscriminatedUnion selects the option by the value of a member. That member
// must be a [Literal] or [Enum] in every option.
func DiscriminatedUnion(discriminator string, options ...ObjectOption) *Type {
	var values []jsonx.Value
	var quoted []string
	optionOf := map[jsonx.Value]Schema{}
	for _, option := range options {
		literals := option.literalsOf(discriminator)
		if len(literals) == 0 {
			panic("zodx: an option has no literal member " + discriminator)
		}
		for _, literal := range literals {
			values = append(values, literal)
			quoted = append(quoted, "'"+StringOf(literal)+"'")
			optionOf[literal] = option
		}
	}
	message := "Invalid discriminator value. Expected " + strings.Join(quoted, " | ")
	return &Type{parse: func(ctx context.Context, input jsonx.Value) (Result, error) {
		object, ok := asObject(input)
		if !ok {
			return Result{input, []Issue{newIssue(aborting, typeMessage("object", input),
				jsonx.M("code", "invalid_type"), jsonx.M("expected", "object"))}}, nil
		}
		for _, value := range values {
			if contains([]jsonx.Value{value}, object.Field(discriminator)) {
				return optionOf[value].Run(ctx, input)
			}
		}
		issue := newIssue(aborting, message, jsonx.M("code", "invalid_union"), jsonx.M("errors", jsonx.NewArray()),
			jsonx.M("note", "No matching discriminator"), jsonx.M("discriminator", discriminator),
			jsonx.M("options", jsonx.NewArray(values...)))
		issue.Path = []any{discriminator}
		return Result{input, []Issue{issue}}, nil
	}}
}
