package lowering

import (
	"log/slog"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// A custom tool takes free text. It is lowered to a function tool with that
// text as its only parameter, "input".

const maxLoweredCustomToolNameLength = 64

// CustomToolInputSchema returns the parameters of the function tool. format may
// be nil or {type, definition, syntax}; a grammar is stated in the description.
func CustomToolInputSchema(format *jsonx.Object) *jsonx.Object {
	input := jsonx.NewObject(jsonx.M("type", "string"))
	kind, _ := format.String("type")
	if definition, _ := format.String("definition"); kind == "grammar" && definition != "" {
		syntax, _ := format.String("syntax")
		label := "Grammar (" + syntax + ")"
		switch syntax {
		case "lark":
			label = "Lark grammar"
		case "regex":
			label = "Regex"
		case "":
			label = "Grammar"
		}
		input.Set("description", label+": "+definition)
	}
	return jsonx.NewObject(
		jsonx.M("type", "object"),
		jsonx.M("additionalProperties", false),
		jsonx.M("required", jsonx.NewArray("input")),
		jsonx.M("properties", jsonx.NewObject(jsonx.M("input", input))),
	)
}

// WrapCustomToolInput returns the arguments of the function call that stands for
// a custom tool call.
func WrapCustomToolInput(input jsonx.Value) string {
	return common.JSONText(jsonx.NewObject(jsonx.M("input", input)))
}

// UnwrapCustomToolInput is the inverse of [WrapCustomToolInput]. Arguments of
// any other form, which models do produce, are returned as they are.
func UnwrapCustomToolInput(arguments string, logger *slog.Logger) string {
	if arguments == "" {
		return ""
	}
	value, err := jsonx.Parse(arguments)
	if err != nil {
		return arguments
	}
	object, _ := value.(*jsonx.Object)
	input, ok := object.String("input")
	if !ok {
		if logger == nil {
			logger = slog.Default()
		}
		logger.Warn("Custom tool wrapper has no string input; returning the entire JSON value as freeform input.")
		return arguments
	}
	return input
}

// nameSet holds names as they are on the wire, where a missing name or one that
// is not a string is a name like any other.
type nameSet map[jsonx.Value]bool

// allocateLoweredCustomToolName returns the name of the function tool for a
// custom tool, avoiding those of other functions, and adds it to taken.
func allocateLoweredCustomToolName(name jsonx.Value, functionNames, taken nameSet) (jsonx.Value, error) {
	lowered := name
	if functionNames[name] {
		text, ok := name.(string)
		if !ok {
			if _, err := common.ReadableObject(name, "slice"); err != nil {
				return nil, err
			}
			return nil, jsonx.TypeErrorf("name.slice is not a function")
		}
		for n := 2; taken[lowered] || n == 2; n++ {
			suffix := "_" + strconv.Itoa(n)
			lowered = jsonx.Concat(jsonx.Slice(text, 0, maxLoweredCustomToolNameLength-len(suffix)), suffix)
		}
	}
	taken[lowered] = true
	return lowered, nil
}

func undeclaredSelectorError(name, param string) error {
	return &RequestError{
		Message: "Cannot lower undeclared custom tool selector '" + name + "' because a function tool with the same name is declared.",
		Param:   param,
	}
}

func formatTypeError(path string) error {
	return &RequestError{Message: "Invalid type for '" + path + "': expected an object.", Param: path}
}

// parseFormat checks the wire format of a custom tool and returns what
// CustomToolInputSchema needs to know. grammarOf finds the object with syntax
// and definition.
func parseFormat(format jsonx.Value, path string, grammarOf func(*jsonx.Object) *jsonx.Object) (*jsonx.Object, error) {
	if format == nil || format == jsonx.Undefined {
		return nil, nil
	}
	object, ok := format.(*jsonx.Object)
	if !ok {
		return nil, formatTypeError(path)
	}
	switch kind, _ := object.String("type"); kind {
	case "text":
		return object, nil
	case "grammar":
		grammar := grammarOf(object)
		syntax, ok1 := grammar.String("syntax")
		definition, ok2 := grammar.String("definition")
		if ok1 && ok2 {
			return jsonx.NewObject(jsonx.M("type", kind), jsonx.M("definition", definition), jsonx.M("syntax", syntax)), nil
		}
	}
	return nil, &RequestError{Message: "Cannot lower an unrecognized custom tool format at '" + path + "'.", Param: path}
}

func typeOf(object *jsonx.Object) string {
	kind, _ := object.String("type")
	return kind
}

// objects yields the elements of an array that are objects, with their index.
func objects(array *jsonx.Array) func(yield func(int, *jsonx.Object) bool) {
	return func(yield func(int, *jsonx.Object) bool) {
		for i, item := range array.All() {
			if object, ok := item.(*jsonx.Object); ok && !yield(i, object) {
				return
			}
		}
	}
}

func hasType(array *jsonx.Array, kind string) bool {
	for _, object := range objects(array) {
		if typeOf(object) == kind {
			return true
		}
	}
	return false
}

// eachElement visits the elements of an array whose given property is read. It
// fails for null; elements that are neither null nor an object are nil objects.
func eachElement(array *jsonx.Array, property string, visit func(element *jsonx.Object) error) error {
	for _, value := range array.All() {
		element, err := common.ReadableObject(value, property)
		if err == nil {
			err = visit(element)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// containsType is hasType for arrays in which null is an error, unless it comes
// after the match.
func containsType(array *jsonx.Array, kind string) (bool, error) {
	for _, value := range array.All() {
		element, err := common.ReadableObject(value, "type")
		if err != nil {
			return false, err
		}
		if typeOf(element) == kind {
			return true, nil
		}
	}
	return false, nil
}

// mapElements is mapObjects for arrays in which null is an error.
func mapElements(array *jsonx.Array, transform func(i int, object *jsonx.Object) (*jsonx.Object, error)) (*jsonx.Array, error) {
	mapped := array.ShallowCopy()
	for i, value := range array.All() {
		element, err := common.ReadableObject(value, "type")
		if err != nil {
			return nil, err
		}
		if element == nil {
			continue
		}
		replacement, err := transform(i, element)
		if err != nil {
			return nil, err
		}
		mapped.Set(i, replacement)
	}
	return mapped, nil
}

// mapObjects returns a copy of array with its objects replaced. Other elements
// stay as they are.
func mapObjects(array *jsonx.Array, transform func(i int, object *jsonx.Object) (*jsonx.Object, error)) (*jsonx.Array, error) {
	mapped := array.ShallowCopy()
	for i, object := range objects(array) {
		replacement, err := transform(i, object)
		if err != nil {
			return nil, err
		}
		mapped.Set(i, replacement)
	}
	return mapped, nil
}

// with returns a copy of object with members set.
func with(object *jsonx.Object, members ...jsonx.Member) *jsonx.Object {
	copied := object.ShallowCopy()
	for _, m := range members {
		copied.Set(m.Key, m.Value)
	}
	return copied
}

// without returns a copy of object with members removed.
func without(object *jsonx.Object, keys ...string) *jsonx.Object {
	copied := object.ShallowCopy()
	for _, key := range keys {
		copied.Delete(key)
	}
	return copied
}
