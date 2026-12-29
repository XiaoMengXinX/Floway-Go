package zodx_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func TestVectors(t *testing.T) {
	t.Parallel()
	handlers := testvec.Handlers{"httpEnvelope": checkEnvelope, "parse": func(c *testvec.Case) {
		value, err := zodx.Parse(c.Context(), schemaOf(c, c.Arg(0)), c.Arg(1))
		if err != nil {
			err = testvec.WithErrorFields(err, jsonx.M("nameProperty", testvec.ErrorName(err)))
		}
		c.Check(value, err)
	}}
	for _, construct := range []string{
		"string", "url", "number", "scalars", "literal", "enum", "custom", "array", "tuple", "object", "optionality",
		"record", "union", "discriminatedUnion", "refine", "superRefine", "transform", "pipe", "preprocess",
	} {
		handlers[construct] = checkSafeParse
	}
	testvec.RunWith(t, testvec.Options{Parallel: true}, handlers)
}

func checkSafeParse(c *testvec.Case) {
	got := safeParse(c, schemaOf(c, c.Arg(0)), c.Arg(1))
	args, _ := c.Raw.Array("args")
	if holdsUndefined(args.At(1)) {
		// The value model has no such members. The outcome is that of the vector
		// for a missing member, or of this one where both agree.
		if testvec.Diff(c.Expect(c.Raw.Field("result")), got) == "" {
			return
		}
		schema := args.At(0).(*jsonx.Object)
		shape, _ := schema.Object("shape")
		input := c.Arg(1).(*jsonx.Object)
		for name := range shape.All() {
			if !input.Has(name) && !missingIsReported(c, shape.Field(name), name, got) {
				c.Errorf("member %s: unexpected outcome %s", name, encode(c, got))
			}
		}
		return
	}
	c.Diff("result", c.Raw.Field("result"), got)
}

func holdsUndefined(raw any) bool {
	object, _ := raw.(*jsonx.Object)
	for _, member := range object.All() {
		if marker, ok := member.(*jsonx.Object); ok && marker.Has("$undefined") {
			return true
		}
	}
	return false
}

// missingIsReported checks the outcome for a missing member by the table in the
// specification: optional members are accepted and all others are reported.
func missingIsReported(c *testvec.Case, schema any, name string, got *jsonx.Object) bool {
	kind, _ := schema.(string)
	if object, ok := schema.(*jsonx.Object); ok {
		kind, _ = object.String("type")
	}
	issues, _ := got.Array("issues")
	reported := slices.ContainsFunc(issues.Items(), func(issue any) bool {
		path, _ := issue.(*jsonx.Object).Array("path")
		return path.Len() > 0 && path.At(0) == name
	})
	return reported != slices.Contains([]string{"exactOptional", "optional", "nullish", "default"}, kind)
}

func safeParse(c *testvec.Case, schema zodx.Schema, input any) *jsonx.Object {
	c.Helper()
	value, err := zodx.Parse(c.Context(), schema, input)
	if err == nil {
		return jsonx.NewObject(jsonx.M("success", true), jsonx.M("data", value))
	}
	var rejected *zodx.Error
	if !errors.As(err, &rejected) {
		c.Fatal(err)
	}
	issues := jsonx.NewArray()
	for _, issue := range rejected.Issues {
		issues.Append(issue.Object())
	}
	return jsonx.NewObject(jsonx.M("success", false), jsonx.M("issues", issues), jsonx.M("errorMessage", rejected.Error()))
}

func encode(c *testvec.Case, v any) string {
	c.Helper()
	encoded, err := jsonx.Encode(v)
	if err != nil {
		c.Fatal(err)
	}
	return string(encoded)
}

func checkEnvelope(c *testvec.Case) {
	schema := schemaOf(c, c.Field("schema"))
	request := testvec.Field[*jsonx.Object](c, "request")
	response := testvec.Field[*jsonx.Object](c, "response")

	status, body := http.StatusBadRequest, any(nil)
	input, err := requestValue(c, request)
	var malformed *zodx.RequestError
	var rejected *zodx.Error
	if err == nil {
		input, err = zodx.Parse(c.Context(), schema, input)
	}
	switch {
	case err == nil:
		status, body = http.StatusOK, jsonx.NewObject(jsonx.M("valid", input))
	case errors.As(err, &malformed):
		status = malformed.Status
		body = jsonx.NewObject(jsonx.M("onError", jsonx.NewObject(jsonx.M("name", malformed.ErrorName()),
			jsonx.M("status", jsonx.Int(int64(malformed.Status))), jsonx.M("message", malformed.Error()))))
	case !errors.As(err, &rejected):
		c.Fatal(err)
	case c.Field("mode") == "full-result":
		body = rejected.SafeParseFailure()
	default:
		body = jsonx.NewObject(jsonx.M("error", rejected.FirstMessage()))
	}
	c.Diff("status", response.Field("status"), status)
	c.Diff("body", response.Field("body"), encode(c, body))
}

func requestValue(c *testvec.Case, request *jsonx.Object) (any, error) {
	if c.Field("target") == "query" {
		query, _ := request.String("query")
		return zodx.QueryValues(strings.TrimPrefix(query, "?")), nil
	}
	body, _ := request.String("body")
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	if contentType, ok := request.String("contentType"); ok {
		r.Header.Set("Content-Type", contentType)
	}
	return zodx.ReadJSONBody(r)
}

// schemaOf builds the schema that a vector describes.
func schemaOf(c *testvec.Case, description any) zodx.Schema {
	c.Helper()
	if name, ok := description.(string); ok {
		description = jsonx.NewObject(jsonx.M("type", name))
	}
	d := description.(*jsonx.Object)
	inner := func(key string) zodx.Schema { return schemaOf(c, d.Field(key)) }
	list := func(key string) []zodx.Schema {
		array, _ := d.Array(key)
		var schemas []zodx.Schema
		for _, item := range array.All() {
			schemas = append(schemas, schemaOf(c, item))
		}
		return schemas
	}
	message, _ := d.String("error")
	checks, _ := d.Array("checks")
	var schema *zodx.Type
	switch kind := d.Field("type"); kind {
	case "string":
		text := zodx.String()
		if message != "" {
			text = text.Message(message)
		}
		return withChecks(c, text, checks)
	case "number":
		number := zodx.Number()
		if message != "" {
			number = number.Message(message)
		}
		return withChecks(c, number, checks)
	case "array":
		array := zodx.Array(inner("element"))
		if message != "" {
			array = array.Message(message)
		}
		return withChecks(c, array, checks)
	case "url":
		schema = zodx.WebURL()
	case "boolean":
		schema = zodx.Boolean()
	case "null":
		schema = zodx.Null()
	case "unknown":
		schema = zodx.Unknown()
	case "never":
		schema = zodx.Never()
	case "literal":
		schema = zodx.Literal(d.Field("value"))
	case "enum":
		array, _ := d.Array("values")
		var values []string
		for _, value := range array.All() {
			values = append(values, value.(string))
		}
		schema = zodx.Enum(values...)
	case "custom":
		text, _ := d.String("message")
		schema = zodx.Custom(predicate(c, d.Field("fn")), text)
	case "tuple":
		schema = zodx.Tuple(list("items")...)
	case "object":
		schema = objectOf(c, d).Type
	case "record":
		schema = zodx.Record(inner("key"), inner("value"))
	case "union":
		schema = zodx.Union(list("options")...)
	case "or":
		schema = zodx.Union(inner("left"), inner("right"))
	case "discriminatedUnion":
		var options []zodx.ObjectOption
		for _, option := range list("options") {
			options = append(options, option.(zodx.ObjectOption))
		}
		discriminator, _ := d.String("discriminator")
		schema = zodx.DiscriminatedUnion(discriminator, options...)
	case "nullable":
		schema = zodx.Nullable(inner("inner"))
	case "optional":
		schema = zodx.Optional(inner("inner"))
	case "exactOptional":
		schema = zodx.ExactOptional(inner("inner"))
	case "nullish":
		schema = zodx.Optional(zodx.Nullable(inner("inner")))
	case "default":
		schema = zodx.Default(inner("inner"), d.Field("value"))
	case "pipe":
		schema = zodx.Pipe(inner("in"), inner("out"))
	case "preprocess":
		schema = zodx.Preprocess(func(v any) any { return convert(c, d.Field("fn"), v) }, inner("inner"))
	default:
		c.Fatalf("unknown schema type %v", kind)
	}
	if message != "" {
		schema = schema.Message(message)
	}
	return withChecks(c, schema, checks)
}

func objectOf(c *testvec.Case, d *jsonx.Object) zodx.ObjectType {
	fields := func(key string) []zodx.Field {
		shape, _ := d.Object(key)
		var fields []zodx.Field
		for name, schema := range shape.All() {
			fields = append(fields, zodx.F(name, schemaOf(c, schema)))
		}
		return fields
	}
	build := zodx.Object
	switch d.Field("unknownKeys") {
	case "strict":
		build = zodx.StrictObject
	case "loose":
		build = zodx.LooseObject
	}
	object := build(fields("shape")...)
	if message, ok := d.String("error"); ok {
		object = object.Message(message)
	}
	if d.Has("extend") {
		object = object.Extend(fields("extend")...)
	}
	if omit, ok := d.Array("omit"); ok {
		var names []string
		for _, name := range omit.All() {
			names = append(names, name.(string))
		}
		object = object.Omit(names...)
	}
	return object
}

type refinable interface {
	zodx.Schema
	Refine(accept func(v any) bool, message string, path ...any) *zodx.Type
	SuperRefine(inspect func(v any, r *zodx.Refinement)) *zodx.Type
	Transform(convert func(v any) (any, error)) *zodx.Type
}

func withChecks(c *testvec.Case, schema refinable, checks *jsonx.Array) zodx.Schema {
	c.Helper()
	for _, raw := range checks.All() {
		check := raw.(*jsonx.Object)
		if specific := specificCheck(schema, check); specific != nil {
			schema = specific
			continue
		}
		switch name := check.Field("check"); name {
		case "refine":
			path, _ := check.Array("path")
			var elements []any
			for _, element := range path.All() {
				if index, ok := jsonx.ReadSafeInteger(element); ok {
					element = int(index)
				}
				elements = append(elements, element)
			}
			schema = schema.Refine(predicate(c, check.Field("fn")), strings.Join(messageOf(check), ""), elements...)
		case "superRefine":
			issues, _ := check.Array("issues")
			schema = schema.SuperRefine(func(_ any, r *zodx.Refinement) {
				for _, raw := range issues.All() {
					issue := raw.(*jsonx.Object)
					message, _ := issue.String("message")
					path, _ := issue.Array("path")
					if check.Field("via") == "push" {
						r.AddFinalIssue(message, path.Items()...)
					} else {
						r.AddIssue(message, path.Items()...)
					}
				}
			})
		case "transform":
			schema = schema.Transform(func(v any) (any, error) { return convert(c, check.Field("fn"), v), nil })
		case "transformFail":
			message, _ := check.String("issue")
			schema = schema.Transform(func(any) (any, error) { return nil, errors.New(message) })
		default:
			c.Fatalf("unknown check %v for %T", name, schema)
		}
	}
	return schema
}

func messageOf(check *jsonx.Object) []string {
	for _, key := range []string{"message", "error"} {
		if text, ok := check.String(key); ok {
			return []string{text}
		}
	}
	return nil
}

// specificCheck applies a check that only the type of schema has, or returns nil.
func specificCheck(schema refinable, check *jsonx.Object) refinable {
	message := messageOf(check)
	value, _ := check.Number("value")
	limit := value.Float64()
	name, _ := check.String("check")
	switch schema := schema.(type) {
	case zodx.StringType:
		switch name {
		case "min":
			return schema.Min(int(limit), message...)
		case "max":
			return schema.Max(int(limit), message...)
		case "trim":
			return schema.Trim()
		case "regex":
			source, _ := check.String("source")
			return schema.Regex(regexp.MustCompile(source), message...)
		}
	case zodx.ArrayType:
		switch name {
		case "min":
			return schema.Min(int(limit), message...)
		case "max":
			return schema.Max(int(limit), message...)
		case "nonempty":
			return schema.NonEmpty(message...)
		}
	case zodx.NumberType:
		switch name {
		case "min":
			return schema.Min(limit, message...)
		case "max":
			return schema.Max(limit, message...)
		case "int":
			return schema.Int(message...)
		case "positive":
			return schema.Positive(message...)
		case "nonnegative":
			return schema.NonNegative(message...)
		case "multipleOf":
			return schema.MultipleOf(limit, message...)
		case "finite": // every number schema is
			return schema
		}
	}
	return nil
}

func predicate(c *testvec.Case, name any) func(v any) bool {
	c.Helper()
	switch name {
	case "fail":
		return func(any) bool { return false }
	case "pass":
		return func(any) bool { return true }
	case "defined":
		return func(v any) bool { return v != jsonx.Undefined }
	case "notBlank":
		return func(v any) bool { return jsonx.Trim(v.(string)) != "" }
	case "isNumber":
		return func(v any) bool { return jsonx.IsNumber(v) && !jsonx.IsRawNumber(v) }
	case "unique":
		return func(v any) bool { return unique(v.(*jsonx.Array)).Len() == v.(*jsonx.Array).Len() }
	case "endAfterStart":
		return func(v any) bool {
			start, end := v.(*jsonx.Object).Field("start"), v.(*jsonx.Object).Field("end")
			startText, ok1 := start.(string)
			endText, ok2 := end.(string)
			if ok1 && ok2 {
				return jsonx.Compare(endText, startText) > 0
			}
			return zodx.ToNumber(end) > zodx.ToNumber(start)
		}
	}
	c.Fatalf("unknown predicate %v", name)
	return nil
}

func unique(array *jsonx.Array) *jsonx.Array {
	result := jsonx.NewArray()
	for _, item := range array.All() {
		if !slices.ContainsFunc(result.Items(), func(other any) bool { return jsonx.Equal(item, other) }) {
			result.Append(item)
		}
	}
	return result
}

func convert(c *testvec.Case, name, v any) any {
	c.Helper()
	switch name {
	case "trim":
		return jsonx.Trim(v.(string))
	case "trimToNull":
		text, _ := v.(string)
		if text = jsonx.Trim(text); text == "" {
			return nil
		}
		return text
	case "number":
		return jsonx.Float(zodx.ToNumber(v))
	case "numberUnlessUndefined":
		if v == jsonx.Undefined {
			return v
		}
		return jsonx.Float(zodx.ToNumber(v))
	case "unique":
		return unique(v.(*jsonx.Array))
	case "compactList":
		array, ok := v.(*jsonx.Array)
		if !ok {
			array = jsonx.NewArray(v)
		}
		return jsonx.NewArray(slices.DeleteFunc(slices.Clone(array.Items()), func(item any) bool { return item == "" })...)
	case "tag":
		return jsonx.NewObject(jsonx.M("tagged", v))
	}
	c.Fatalf("unknown transform %v", name)
	return nil
}
