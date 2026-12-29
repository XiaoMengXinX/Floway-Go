// Package zodtest runs schema vectors against zodx validators.
package zodtest

import (
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

// SafeParse compares the parsed data or the complete ordered issue list.
func SafeParse(schema zodx.Schema) func(*testvec.Case) {
	return func(c *testvec.Case) {
		value, err := zodx.Parse(c.Context(), schema, c.JSArg(0))
		if err == nil {
			c.CheckJS(jsonx.NewObject(jsonx.M("success", true), jsonx.M("data", value)))
			return
		}
		var rejected *zodx.Error
		if !errors.As(err, &rejected) {
			c.Fatal(err)
		}
		issues := jsonx.NewArray()
		for _, issue := range rejected.Issues {
			issues.Append(issue.Object())
		}
		c.Check(jsonx.NewObject(jsonx.M("success", false), jsonx.M("issues", issues), jsonx.M("errorMessage", rejected.Error())), nil)
	}
}
