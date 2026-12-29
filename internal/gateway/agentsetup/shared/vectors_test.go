package shared_test

import (
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func text(c *testvec.Case, i int) string { return testvec.Arg[string](c, i) }

func safeParse(schema zodx.Schema) func(*testvec.Case) {
	return func(c *testvec.Case) {
		value, err := zodx.Parse(c.Context(), schema, c.Arg(0))
		if err == nil {
			c.Check(jsonx.NewObject(jsonx.M("success", true), jsonx.M("data", value)), nil)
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

// constructed describes an error by its name property, not its class.
func constructed(name string, err error) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("name", name), jsonx.M("message", err.Error()))
}

// class is an endpoint error with the name of its class, which vectors record.
type class struct{ error }

func (class) ErrorName() string { return "InvalidAgentSetupEndpointError" }

func TestVectors(t *testing.T) {
	t.Parallel()
	testvec.RunWith(t, testvec.Options{Parallel: true}, testvec.Handlers{
		"resolveAgentSetupProvider":     func(c *testvec.Case) { c.Check(shared.ResolveAgentSetupProvider(text(c, 0)), nil) },
		"agentSetupProviderSchema":      safeParse(shared.AgentSetupProviderSchema),
		"agentSetupConfigurationSchema": safeParse(shared.AgentSetupConfigurationSchema),
		"defaultAgentSetupConfiguration": func(c *testvec.Case) {
			c.Check(shared.DefaultAgentSetupConfiguration(text(c, 0)), nil)
		},
		"normalizeAgentSetupEndpoint": func(c *testvec.Case) {
			got, err := shared.NormalizeAgentSetupEndpoint(text(c, 0))
			var invalid *shared.InvalidAgentSetupEndpointError
			if errors.As(err, &invalid) {
				if absolute := invalid.Message == "The endpoint must be an absolute URL"; absolute != (invalid.Cause != nil) {
					c.Errorf("got cause %v", invalid.Cause)
				}
				err = class{err}
			}
			c.Check(got, err)
		},
		"piThinkingLevels": func(c *testvec.Case) { c.Check(shared.PiThinkingLevels, nil) },
		"piThinkingLevelMap": func(c *testvec.Case) {
			reasoning, _ := c.Arg(0).(*jsonx.Object)
			levels, ok := shared.PiThinkingLevelMap(reasoning)
			if !ok {
				c.Check(jsonx.NewObject(jsonx.M("supported", false), jsonx.M("message", shared.PiThinkingUnsupported(text(c, 1)))), nil)
				return
			}
			c.Check(jsonx.NewObject(jsonx.M("supported", true), jsonx.M("map", levels)), nil)
		},
		"InvalidAgentSetupEndpointError": func(c *testvec.Case) {
			err := &shared.InvalidAgentSetupEndpointError{Message: text(c, 0)}
			c.Check(constructed(testvec.ErrorName(err), err), nil)
		},
		"AgentSetupTokenCollisionError": func(c *testvec.Case) {
			err := &shared.AgentSetupTokenCollisionError{}
			c.Check(constructed(testvec.ErrorName(err), err), nil)
		},
	})
}
