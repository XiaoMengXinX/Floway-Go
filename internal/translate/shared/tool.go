package shared

import (
	"math"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/lowering"
)

// RequireKnownCustomToolFormat returns an error if an IR custom tool format,
// which may be nil, is one that its source could not interpret.
func RequireKnownCustomToolFormat(format *jsonx.Object) error {
	if kind, _ := format.String("type"); kind == "unrecognized" {
		return NewInputError("Cannot translate an unrecognized custom tool format.")
	}
	return nil
}

// CustomToolInputSchema returns the parameters of the function tool that stands
// for a custom tool with the given IR format, which may be nil.
func CustomToolInputSchema(format *jsonx.Object) (*jsonx.Object, error) {
	if err := RequireKnownCustomToolFormat(format); err != nil {
		return nil, err
	}
	return lowering.CustomToolInputSchema(format), nil
}

// ReasoningEffortForBudget converts a reasoning_budget to a reasoning_effort.
func ReasoningEffortForBudget(budget jsonx.Value) (string, error) {
	number, ok := budget.(jsonx.Number)
	tokens := number.Float64()
	switch {
	case !ok || math.IsNaN(tokens):
		return "", jsonx.RangeErrorf("reasoning_budget must be a JSON number")
	case tokens <= 0:
		return "none", nil
	case tokens <= 2048:
		return "low", nil
	case tokens <= 8192:
		return "medium", nil
	}
	return "high", nil
}

// IsAllowedToolsMode reports whether mode is one that allowed_tools can have.
func IsAllowedToolsMode(mode jsonx.Value) bool { return mode == any("auto") || mode == any("required") }
