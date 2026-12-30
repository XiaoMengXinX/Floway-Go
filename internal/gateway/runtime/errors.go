package gwruntime

import (
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"runtime/debug"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/logcapture"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func WriteJSON(w http.ResponseWriter, r *http.Request, status int, value jsonx.Value) error {
	body, err := jsonx.Encode(value)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return nil
	}
	_, err = w.Write(body)
	return err
}

func WriteError(w http.ResponseWriter, r *http.Request, status int, message string) error {
	return WriteJSON(w, r, status, jsonx.NewObject(jsonx.M("error", message)))
}

func serializeErrorCause(cause any, stack string) jsonx.Value {
	switch v := cause.(type) {
	case error:
		return describeError(jsonx.NewObject(), v, stack)
	case *jsonx.Object, *jsonx.Array, *big.Int:
		if _, err := jsonx.Encode(v); err != nil {
			return causeString(v, make(map[*jsonx.Array]bool))
		}
	}
	return cause
}

// Array.join leaves an empty element when a nested array refers to an ancestor.
func causeString(value jsonx.Value, joining map[*jsonx.Array]bool) string {
	switch v := value.(type) {
	case *big.Int:
		return v.String()
	case *jsonx.Array:
		if joining[v] {
			return ""
		}
		joining[v] = true
		parts := make([]string, v.Len())
		for i, item := range v.All() {
			if item != nil && item != jsonx.Undefined {
				parts[i] = causeString(item, joining)
			}
		}
		delete(joining, v)
		return strings.Join(parts, ",")
	default:
		return zodx.StringOf(v)
	}
}

func describeError(out *jsonx.Object, err error, stack string) *jsonx.Object {
	name := "Error"
	if typed, ok := err.(interface{ ErrorName() string }); ok {
		name = typed.ErrorName()
	}
	out.Set("name", name)
	out.Set("message", err.Error())
	out.Set("stack", stack)
	if withValue, ok := err.(interface{ CauseValue() jsonx.Value }); ok {
		out.Set("cause", serializeErrorCause(withValue.CauseValue(), stack))
	} else if cause := errors.Unwrap(err); cause != nil {
		out.Set("cause", serializeErrorCause(cause, stack))
	}
	return out
}

func logInternalError(err error) {
	if !logcapture.Record("error", err) {
		fmt.Fprintln(os.Stderr, err)
	}
}

// WriteResponseStream reports errors after the status has been committed.
// Only a connection abort can signal an incomplete body at this point.
func WriteResponseStream(w http.ResponseWriter, write func(http.ResponseWriter) error) {
	if err := write(w); err != nil {
		logInternalError(err)
		panic(http.ErrAbortHandler)
	}
}

// InternalErrorResponse writes the error to stderr before returning its wire description.
func InternalErrorResponse(w http.ResponseWriter, r *http.Request, err error) error {
	logInternalError(err)
	detail := describeError(jsonx.NewObject(jsonx.M("type", "internal_error")), err, string(debug.Stack()))
	detail.Set("method", r.Method)
	detail.Set("path", RequestPath(r))
	return WriteJSON(w, r, http.StatusInternalServerError, jsonx.NewObject(jsonx.M("error", detail)))
}
