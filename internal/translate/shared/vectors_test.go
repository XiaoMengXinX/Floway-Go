package shared_test

import (
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/protocoltest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

// object returns an argument that is an object, or nil if it is absent.
func object(c *testvec.Case, i int) *jsonx.Object {
	object, _ := c.Arg(i).(*jsonx.Object)
	return object
}

func strings(value any) []string {
	var strings []string
	for name := range translatetest.StringSet(value) {
		strings = append(strings, name)
	}
	return strings
}

func envelope(c *testvec.Case) shared.ErrorEnvelope {
	return shared.ErrorEnvelope{Source: object(c, 0), Details: translatetest.Objects(c.Arg(1))}
}

// optional returns an object that a function may leave out.
func optional(object *jsonx.Object) any {
	if object == nil {
		return jsonx.Undefined
	}
	return object
}

func TestVectors(t *testing.T) {
	t.Parallel()
	markers := translatetest.Markers(testvec.Markers{
		// Keeps members with this value, which the decoder would drop.
		"$undefined": func(d *testvec.Decoder, _ *jsonx.Object) (any, error) {
			if d.Expected {
				return jsonx.Undefined, nil
			}
			return ir.Missing, nil
		},
	})
	testvec.RunWith(t, testvec.Options{Markers: markers, Parallel: true}, testvec.Handlers{
		"TranslateInputException": func(c *testvec.Case) {
			err := shared.NewInputError(testvec.Arg[string](c, 0))
			failure := jsonx.NewObject(jsonx.M("type", "input-error"), jsonx.M("message", err.Message))
			if param, ok := object(c, 1).String("param"); ok {
				err.Param = &param
				failure.Set("param", *err.Param)
			}
			if code, ok := object(c, 1).String("code"); ok {
				err.Code = &code
				failure.Set("code", *err.Code)
			}
			c.Check(jsonx.NewObject(jsonx.M("name", err.ErrorName()), jsonx.M("message", err.Error()), jsonx.M("failure", failure)), nil)
		},

		"isPlainJSONObject": func(c *testvec.Case) {
			_, err := shared.RequireJSONObject(c.Arg(0))
			c.Check(err == nil, nil)
		},
		"requireJSONObject": func(c *testvec.Case) { c.Check(shared.RequireJSONObject(c.Arg(0))) },
		"parseJSONObject":   func(c *testvec.Case) { c.Check(shared.ParseJSONObject(testvec.Arg[string](c, 0), nil)) },
		"isCompleteJSONObject": func(c *testvec.Case) {
			c.Check(shared.IsCompleteJSONObject(testvec.Arg[string](c, 0)))
		},
		"parseJSONObjectUnlessTruncated": func(c *testvec.Case) {
			completion := testvec.Arg[string](c, 1)
			value, err := shared.ParseJSONObjectUnlessTruncated(testvec.Arg[string](c, 0), completion == "truncated", nil)
			result := jsonx.NewObject(jsonx.M("completion", completion))
			if value != nil {
				result.Set("value", value)
			}
			c.Check(result, err)
		},
		"sameJSONValue": func(c *testvec.Case) { c.Check(shared.SameJSONValue(c.Arg(0), c.Arg(1)), nil) },

		"unwrapErrorEnvelope": func(c *testvec.Case) {
			unwrapped := shared.UnwrapErrorEnvelope(object(c, 0), strings(c.Arg(1))...)
			details := append([]*jsonx.Object{}, unwrapped.Details...)
			c.Check(jsonx.NewObject(
				jsonx.M("source", unwrapped.Source), jsonx.M("envelopeDetails", translatetest.ObjectsValue(details)),
			), nil)
		},
		"extractStandardIRError": func(c *testvec.Case) {
			requireMessage, _ := object(c, 2).Bool("requireMessage")
			payload, ok := shared.ExtractStandardError(envelope(c), requireMessage)
			if !ok {
				payload = nil
			}
			c.Check(optional(payload), nil)
		},
		"irErrorFromStandardWire": func(c *testvec.Case) { c.Check(shared.ErrorFromStandardWire(envelope(c)), nil) },
		"mergeErrorExtensions": func(c *testvec.Case) {
			c.Check(optional(shared.MergeErrorExtensions(object(c, 0), strings(c.Arg(1)), translatetest.Objects(c.Arg(2)))), nil)
		},
		"errorDetailsOf": func(c *testvec.Case) {
			c.Check(optional(shared.ErrorDetails(object(c, 0), strings(c.Arg(1))...)), nil)
		},
		"isContextExceededError": func(c *testvec.Case) { c.Check(shared.IsContextExceededError(c.Arg(0)), nil) },

		"isDataURL":           func(c *testvec.Case) { c.Check(shared.IsDataURL(c.Arg(0)), nil) },
		"urlScheme":           func(c *testvec.Case) { c.Check(shared.URLScheme(c.Arg(0)), nil) },
		"dataUrlNeedsUnspill": func(c *testvec.Case) { c.Check(shared.DataURLNeedsUnspill(c.Arg(0)), nil) },
		"toBase64DataURL": func(c *testvec.Case) {
			c.Check(shared.ToBase64DataURL(c.Arg(0), c.Arg(1)))
		},
		"parseDataURL": func(c *testvec.Case) {
			parsed, err := shared.ParseDataURL(c.Arg(0))
			result := jsonx.NewObject()
			if parsed.MediaType != "" {
				result.Set("media_type", parsed.MediaType)
			}
			result.Set("data", parsed.Data)
			c.Check(result, err)
		},

		"DOCUMENT_CLOSE_TAG": func(c *testvec.Case) { c.Check(shared.DocumentCloseTag, nil) },
		"documentOpening": func(c *testvec.Case) {
			result, err := shared.DocumentOpening(object(c, 0))
			c.Check(result, err)
		},
		"documentImage": func(c *testvec.Case) { c.Check(shared.DocumentImage(object(c, 0))) },

		"requireKnownCustomToolFormat": func(c *testvec.Case) {
			c.Check(optional(object(c, 0)), shared.RequireKnownCustomToolFormat(object(c, 0)))
		},
		"buildCustomToolInputSchema": func(c *testvec.Case) { c.Check(shared.CustomToolInputSchema(object(c, 0))) },
		"reasoningEffortForBudget":   func(c *testvec.Case) { c.Check(shared.ReasoningEffortForBudget(c.Arg(0))) },
		"isAllowedToolsMode":         func(c *testvec.Case) { c.Check(shared.IsAllowedToolsMode(c.Arg(0)), nil) },

		"TextCoordinateIndex": testTextCoordinateIndex,
	})
}

func testTextCoordinateIndex(c *testvec.Case) {
	index := map[string]func(string) *shared.TextCoordinateIndex{
		"codePointsToUTF16": shared.CodePointsToUTF16,
		"utf16ToCodePoints": shared.UTF16ToCodePoints,
		"utf16ToUTF8":       shared.UTF16ToUTF8,
		"utf8ToUTF16":       shared.UTF8ToUTF16,
	}[testvec.Arg[string](c, 0)](testvec.Arg[string](c, 1))
	// Positions are integers in Go. Readers report others as invalid themselves,
	// so an invalid integer stands for them.
	position := func(value any) int {
		if position, ok := jsonx.ReadSafeInteger(value); ok {
			return int(position)
		}
		return -1
	}
	converted := func(start, end int, err error) (any, error) {
		return jsonx.NewObject(jsonx.M("start", jsonx.Int(int64(start))), jsonx.M("end", jsonx.Int(int64(end)))), err
	}
	utf16Range := func(r ir.TextRange, err error) (any, error) {
		return jsonx.NewObject(jsonx.M("start", jsonx.Int(int64(r.Start))), jsonx.M("end_exclusive", jsonx.Int(int64(r.EndExclusive)))), err
	}
	textRange := func(value any) ir.TextRange {
		object := value.(*jsonx.Object)
		return ir.TextRange{Start: position(object.Field("start")), EndExclusive: position(object.Field("end_exclusive"))}
	}
	protocoltest.RunOps(c, func(method string, args []any) (any, error) {
		switch method {
		case "append":
			index.Append(args[0].(string))
			return jsonx.Undefined, nil
		case "assertUTF16Length":
			return jsonx.Undefined, index.CheckUTF16Length(position(args[0]))
		case "codePointLength":
			return index.CodePointLength()
		case "utf8Length":
			return index.UTF8Length()
		case "codePointRangeToUTF16":
			return utf16Range(index.CodePointRangeToUTF16(position(args[0]), position(args[1])))
		case "utf8RangeToUTF16":
			return utf16Range(index.UTF8RangeToUTF16(position(args[0]), position(args[1])))
		case "utf16RangeToCodePoints":
			return converted(index.UTF16RangeToCodePoints(textRange(args[0])))
		case "utf16RangeToUTF8":
			return converted(index.UTF16RangeToUTF8(textRange(args[0])))
		}
		return nil, errors.New("unknown method " + method)
	})
}
