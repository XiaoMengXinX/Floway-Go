// Package shared contains data plane error and metering primitives.
package shared

import (
	"errors"
	"runtime/debug"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func InternalDebugErrorFields(detail *jsonx.Object) *jsonx.Object {
	fields := jsonx.NewObject(jsonx.M("name", detail.Field("name")), jsonx.M("stack", detail.Field("stack")))
	fields.Define("cause", detail.Field("cause"))
	return fields
}

func serializeCause(cause any, stack string) jsonx.Value {
	err, ok := cause.(error)
	if !ok {
		return cause
	}
	name := "Error"
	if named, ok := err.(interface{ ErrorName() string }); ok {
		name = named.ErrorName()
	}
	detail := jsonx.NewObject(jsonx.M("name", name), jsonx.M("message", err.Error()), jsonx.M("stack", stack))
	nested := jsonx.Undefined
	if v, ok := err.(interface{ CauseValue() jsonx.Value }); ok {
		nested = v.CauseValue()
	} else if e := errors.Unwrap(err); e != nil {
		nested = e
	}
	detail.Define("cause", serializeCause(nested, stack))
	return detail
}

func ToInternalDebugError(value any) *jsonx.Object {
	err, ok := value.(error)
	if !ok {
		message, conversionErr := common.ToString(value)
		if conversionErr != nil {
			panic(conversionErr)
		}
		err = errors.New(message)
	}
	out := jsonx.NewObject(jsonx.M("type", "internal_error"))
	out.Assign(serializeCause(err, string(debug.Stack())).(*jsonx.Object))
	return out
}
