package pipeline

import (
	"context"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// graph builds the definitions of a scenario vector.
type graph struct {
	steps     map[string]*Step
	terminals map[string]*Terminal
	branches  map[string]*Branch
	pipelines map[string]*Pipeline
	order     []string // of pipelines
	spaces    map[any]*Space
}

// graphError says where in a graph a definition was rejected.
type graphError struct {
	phase, ref string
	err        error
}

func (e *graphError) Error() string { return e.phase + " " + e.ref + ": " + e.err.Error() }

// programs supplies the behavior of stages. It is called with the id and the
// program of the stage that is executed.
type programs func(id string, program any, req Record, scope interpreterScope) (Record, error)

func buildGraph(raw *jsonx.Object, execute programs) (*graph, *graphError) {
	g := &graph{map[string]*Step{}, map[string]*Terminal{}, map[string]*Branch{}, map[string]*Pipeline{}, nil, map[any]*Space{}}
	each := func(kind string, define func(id, name string, def *jsonx.Object) error) *graphError {
		defs, _ := raw.Object(kind)
		for id, value := range defs.All() {
			def := value.(*jsonx.Object)
			name := id
			if given, ok := def.Get("name"); ok {
				name, _ = given.(string)
			}
			if err := define(id, name, def); err != nil {
				if located, ok := err.(*graphError); ok {
					return located
				}
				if kind == "pipelines" {
					return &graphError{"compose", "pipeline:" + id, err}
				}
				return &graphError{"define", map[string]string{"steps": "step:", "terminals": "terminal:", "branches": "branch:"}[kind] + id, err}
			}
		}
		return nil
	}
	if err := each("steps", func(id, name string, def *jsonx.Object) (err error) {
		g.steps[id], err = DefineStep(StepDef{
			Name: name, Services: servicesOf(def),
			Request: edgeOf(def.Field("request")), Response: edgeOf(def.Field("response")),
			ShortCircuit: specOf(def.Field("shortCircuit")),
			Execute: func(_ context.Context, req Record, scope *StepScope) (Record, error) {
				return execute(id, def.Field("program"), req, scope)
			},
		})
		return err
	}); err != nil {
		return g, err
	}
	if err := each("terminals", func(id, name string, def *jsonx.Object) (err error) {
		g.terminals[id], err = DefineTerminal(TerminalDef{
			Name: name, Services: servicesOf(def),
			Request: specOf(def.Field("request")), Response: specOf(def.Field("response")),
			Execute: func(_ context.Context, req Record, scope *StageScope) (Record, error) {
				return execute(id, def.Field("program"), req, scope)
			},
		})
		return err
	}); err != nil {
		return g, err
	}
	if err := each("branches", func(id, name string, def *jsonx.Object) (err error) {
		branch := BranchDef{
			Name: name, Services: servicesOf(def),
			Request: specOf(def.Field("request")), ShortCircuit: specOf(def.Field("shortCircuit")),
			Execute: func(_ context.Context, req Record, scope *BranchScope) (Record, error) {
				return execute(id, def.Field("program"), req, scope)
			},
		}
		switch to := def.Field("to").(type) {
		case *jsonx.Array:
			branch.Edges = []BranchEdge{}
			for _, item := range to.All() {
				pair := item.(*jsonx.Array)
				branch.Edges = append(branch.Edges, branchEdgeOf(pair.At(0).(string), pair.At(1)))
			}
		case *jsonx.Object:
			dynamic := branchEdgeOf("", to.Field("$dynamic"))
			branch.Dynamic = &dynamic
		}
		g.branches[id], err = DefineBranch(branch)
		return err
	}); err != nil {
		return g, err
	}
	return g, each("pipelines", func(id, name string, def *jsonx.Object) error {
		stages, _ := def.Array("stages")
		var entries []Stage
		for _, raw := range stages.All() {
			stage, err := g.stage(raw)
			if err != nil {
				return &graphError{"bind", "pipeline:" + id + "/branch:" + raw.(*jsonx.Object).Field("branch").(string), err}
			}
			entries = append(entries, stage)
		}
		p, err := Compose(PipelineDef{
			Name: name, Spaces: g.spacesOf(def), Stages: entries,
			Request: specOf(def.Field("request")), Response: specOf(def.Field("response")),
		})
		if err != nil {
			return err
		}
		g.pipelines[id] = p
		g.order = append(g.order, id)
		return nil
	})
}

func servicesOf(def *jsonx.Object) any {
	marker, _ := def.Get("services")
	return marker
}

func edgeOf(raw any) Edge {
	object, _ := raw.(*jsonx.Object)
	return Edge{specOf(object.Field("needs")), specOf(object.Field("provides")), keysOf(object.Field("consumes"))}
}

func branchEdgeOf(name string, raw any) BranchEdge {
	object := raw.(*jsonx.Object)
	return BranchEdge{name, edgeOf(object.Field("request")), edgeOf(object.Field("response"))}
}

func (g *graph) spacesOf(def *jsonx.Object) []*Space {
	ids, ok := def.Array("spaces")
	if !ok {
		return []*Space{DefineSpace()}
	}
	spaces := []*Space{}
	for _, id := range ids.All() {
		if _, invalid := id.(string); !invalid && g.spaces[id] == nil {
			g.spaces[id] = DefineSpace()
		}
		spaces = append(spaces, g.spaces[id])
	}
	return spaces
}

// stage resolves an entry of a pipeline. Anything unknown gives nil.
func (g *graph) stage(raw any) (Stage, error) {
	if bound, ok := raw.(*jsonx.Object); ok {
		branch := g.branches[bound.Field("branch").(string)]
		if to, ok := bound.Object("to"); ok {
			return branch.BindFactory(func() Targets { return g.targets(to.Field("$factory")) })
		}
		return branch.Bind(g.targets(bound.Field("to")))
	}
	kind, id, _ := strings.Cut(raw.(string), ":")
	switch kind {
	case "step":
		return g.steps[id], nil
	case "terminal":
		return g.terminals[id], nil
	case "branch":
		return g.branches[id], nil
	case "pipeline":
		return g.pipelines[id], nil
	}
	return nil, nil
}

func (g *graph) targets(raw any) Targets {
	list, ok := raw.(*jsonx.Array)
	if !ok {
		return nil
	}
	targets := Targets{}
	for _, item := range list.All() {
		pair := item.(*jsonx.Array)
		target := BranchTarget{Key: pair.At(0).(string)}
		switch value := pair.At(1).(type) {
		case string:
			target.Pipeline = g.pipelines[value]
		case *jsonx.Object:
			if id, ok := value.String("$thunk"); ok {
				target.Resolve = func() *Pipeline { return g.pipelines[id] }
			}
		}
		targets = append(targets, target)
	}
	return targets
}

func checkGraphScenario(c *testvec.Case) {
	raw, _ := c.Raw.Object("graph")
	g, failure := buildGraph(raw, nil)
	id, compiles := c.Raw.String("compile")
	var result any
	if failure == nil {
		if compiles {
			compiled, err := Compile(g.pipelines[id])
			if err != nil {
				failure = &graphError{"compile", id, err}
			} else {
				result = jsonx.NewObject(jsonx.M("name", compiled.Name()), jsonx.M("resolvedTargets", resolvedTargets(compiled)))
			}
		} else {
			result = jsonx.NewObject(jsonx.M("composed", g.order))
		}
	}
	if failure == nil {
		c.Check(result, nil)
		return
	}
	c.CheckError(testvec.WithErrorFields(failure.err, jsonx.M("phase", failure.phase), jsonx.M("ref", failure.ref)))
}

// resolvedTargets lists the snapshot in the order in which Compile visits it.
func resolvedTargets(c *Compiled) []any {
	list := []any{}
	queue, seen := []*Pipeline{c.root}, map[*Pipeline]bool{c.root: true}
	visit := func(p *Pipeline) {
		if !seen[p] {
			seen[p] = true
			queue = append(queue, p)
		}
	}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		if tail, ok := p.tail.(*Pipeline); ok {
			visit(tail)
		}
		if targets, ok := c.targets[p]; ok {
			pairs := []any{}
			for _, target := range targets {
				pairs = append(pairs, []any{target.key, target.pipeline.name})
				visit(target.pipeline)
			}
			list = append(list, []any{p.name, pairs})
		}
	}
	return list
}
