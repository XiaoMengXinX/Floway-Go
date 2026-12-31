package pipeline

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Stage is an entry of a pipeline: a *Step, or as the last entry a *Terminal, a
// *BoundBranch or another *Pipeline. Compose rejects a *Branch that has not been
// bound.
type Stage interface {
	Name() string
	// missing reports whether a stage lacks its definition.
	missing() bool
}

// stageNode is what execution needs to know about a step, branch or terminal.
type stageNode struct {
	name             string
	providesServices bool
	// request holds the declared needs of a terminal or branch as well.
	request, response edge
	// shortCircuit is nil if the stage must pass on a downstream response.
	shortCircuit Spec
	terminal     bool
	execute      func(ctx context.Context, req Record, scope *scopeState) (Record, error)
}

func (n *stageNode) Name() string { return n.name }

func stageExecutor[S any](execute func(context.Context, Record, S) (Record, error), scope func(*scopeState) S) func(context.Context, Record, *scopeState) (Record, error) {
	return func(ctx context.Context, req Record, state *scopeState) (Record, error) {
		if execute == nil {
			return Record{}, &TypeError{"stage.execute is not a function"}
		}
		return execute(ctx, req, scope(state))
	}
}

// StepDef defines a stage with exactly one downstream.
type StepDef struct {
	Name     string
	Request  Edge
	Response Edge
	// ShortCircuit, if not nil, allows Execute to return a response of these
	// keys without passing on one from downstream.
	ShortCircuit Spec
	// Services accepts Service() or a ServiceSpec.
	Services any
	Execute  func(ctx context.Context, req Record, scope *StepScope) (Record, error)
}

// Step is a stage that calls the next stage of its pipeline.
type Step struct{ stageNode }

func (s *Step) missing() bool { return s == nil || s.execute == nil }

// DefineStep validates a step.
func DefineStep(def StepDef) (*Step, error) {
	label := fmt.Sprintf(`step "%s"`, def.Name)
	provides, err := normalizeStageServices(def.Services, label+".services")
	if err != nil {
		return nil, err
	}
	request, err := normalizeDirectionEdge(def.Request, label+".request")
	if err != nil {
		return nil, err
	}
	response, err := normalizeDirectionEdge(def.Response, label+".response")
	if err != nil {
		return nil, err
	}
	shortCircuit, err := normalizeShortCircuit(def.ShortCircuit, label)
	if err != nil {
		return nil, err
	}
	return &Step{stageNode{
		name: def.Name, providesServices: provides, request: request, response: response, shortCircuit: shortCircuit,
		execute: stageExecutor(def.Execute, newStepScope),
	}}, nil
}

func normalizeShortCircuit(spec Spec, label string) (Spec, error) {
	if spec == nil {
		return nil, nil
	}
	return normalizeStageSpec(spec, label+".shortCircuit")
}

// TerminalDef defines a stage without a downstream.
type TerminalDef struct {
	Name    string
	Request Spec
	// Response must not be nil.
	Response Spec
	Services any // optional Service() marker
	Execute  func(ctx context.Context, req Record, scope *StageScope) (Record, error)
}

// Terminal is a tail that produces the response itself.
type Terminal struct{ stageNode }

func (t *Terminal) missing() bool { return t == nil || t.execute == nil }

// DefineTerminal validates a terminal.
func DefineTerminal(def TerminalDef) (*Terminal, error) {
	label := fmt.Sprintf(`terminal "%s"`, def.Name)
	if err := validateServiceMarker(def.Services, label+".services"); err != nil {
		return nil, err
	}
	if def.Response == nil {
		return nil, fmt.Errorf(`Terminal "%s" must declare response`, def.Name)
	}
	request, err := normalizeStageSpec(def.Request, label+".request")
	if err != nil {
		return nil, err
	}
	response, err := normalizeStageSpec(def.Response, label+".response")
	if err != nil {
		return nil, err
	}
	return &Terminal{stageNode{
		name: def.Name, request: edge{needs: request}, response: edge{provides: response}, terminal: true,
		execute: stageExecutor(def.Execute, newStageScope),
	}}, nil
}

// BranchDef defines a stage that chooses among several downstream pipelines.
type BranchDef struct {
	Name    string
	Request Spec
	// ShortCircuit is as in StepDef.
	ShortCircuit Spec
	// Edges declares a fixed set of downstreams by name. A repeated name replaces
	// the earlier declaration.
	Edges []BranchEdge
	// Dynamic, used instead of Edges, declares the one contract shared by
	// downstreams whose names are only known when they are bound. Its Name is
	// not used.
	Dynamic  *BranchEdge
	Services any // see StepDef
	Execute  func(ctx context.Context, req Record, scope *BranchScope) (Record, error)
}

// BranchEdge declares how a branch transforms the records of one downstream.
// Request must not have Needs, which belong to the branch as a whole.
type BranchEdge struct {
	Name              string
	Request, Response Edge
}

type branchEdge struct {
	name              string
	request, response edge
}

// Branch is a branch without its downstream pipelines. It can be bound any
// number of times.
type Branch struct {
	stageNode
	edges   []branchEdge
	dynamic *branchEdge
}

func (b *Branch) missing() bool { return b == nil || b.execute == nil }

// DefineBranch validates a branch.
func DefineBranch(def BranchDef) (*Branch, error) {
	label := fmt.Sprintf(`branch "%s"`, def.Name)
	provides, err := normalizeStageServices(def.Services, label+".services")
	if err != nil {
		return nil, err
	}
	request, err := normalizeStageSpec(def.Request, label+".request")
	if err != nil {
		return nil, err
	}
	shortCircuit, err := normalizeShortCircuit(def.ShortCircuit, label)
	if err != nil {
		return nil, err
	}
	branch := &Branch{stageNode: stageNode{
		name: def.Name, providesServices: provides, request: edge{needs: request}, shortCircuit: shortCircuit,
		execute: stageExecutor(def.Execute, newBranchScope),
	}}
	if def.Dynamic != nil {
		dynamic, err := normalizeBranchEdge(*def.Dynamic, label+".to(dynamic)")
		if err != nil {
			return nil, err
		}
		branch.dynamic = &dynamic
		return branch, nil
	}
	if def.Edges == nil {
		return nil, fmt.Errorf(`Branch "%s" must declare to edges`, def.Name)
	}
	if len(def.Edges) == 0 {
		return nil, fmt.Errorf(`Named branch "%s" must declare at least one edge`, def.Name)
	}
	for _, declared := range objectLiteral(def.Edges, func(e BranchEdge) string { return e.Name }) {
		normalized, err := normalizeBranchEdge(declared, label+".to."+declared.Name)
		if err != nil {
			return nil, err
		}
		branch.edges = append(branch.edges, normalized)
	}
	return branch, nil
}

func normalizeBranchEdge(declared BranchEdge, label string) (branchEdge, error) {
	if declared.Request.Needs != nil {
		return branchEdge{}, fmt.Errorf(`Branch edge "%s.request" must declare request needs at top-level branch.request`, label)
	}
	request, err := normalizeDirectionEdge(declared.Request, label+".request")
	if err != nil {
		return branchEdge{}, err
	}
	response, err := normalizeDirectionEdge(declared.Response, label+".response")
	if err != nil {
		return branchEdge{}, err
	}
	return branchEdge{declared.Name, request, response}, nil
}

func (b *Branch) edgeForTarget(key string) *branchEdge {
	if b.dynamic != nil {
		return b.dynamic
	}
	i := slices.IndexFunc(b.edges, func(e branchEdge) bool { return e.name == key })
	if i < 0 {
		return nil
	}
	return &b.edges[i]
}

// BranchTarget names one downstream pipeline of a branch.
type BranchTarget struct {
	Key      string
	Pipeline *Pipeline
	// Resolve, used instead of Pipeline, is called once per Compile. It allows
	// pipelines to refer to each other.
	Resolve func() *Pipeline
	// ResolveContext receives the current compilation context for reentrant host callbacks.
	ResolveContext func(context.Context) (*Pipeline, error)
}

// Targets lists the downstream pipelines of a branch in order. A repeated key
// replaces the earlier target.
type Targets []BranchTarget

func (t Targets) unique() Targets {
	return objectLiteral(t, func(target BranchTarget) string { return target.Key })
}

// objectLiteral returns items as they enumerate after having been written into
// a JavaScript object: each name once, with its last item.
func objectLiteral[T any](items []T, name func(T) string) []T {
	object := jsonx.NewObject()
	for _, item := range items {
		object.Set(name(item), item)
	}
	unique := make([]T, 0, object.Len())
	for _, item := range object.All() {
		unique = append(unique, item.(T))
	}
	return unique
}

// BoundBranch is a branch with its downstream pipelines, usable as a tail.
type BoundBranch struct {
	*Branch
	targets Targets
	factory func(context.Context) (Targets, error)
}

func (b *BoundBranch) missing() bool {
	return b == nil || b.Branch.missing() || b.targets == nil && b.factory == nil
}

// Bind connects the branch to its downstream pipelines. A branch with Edges
// needs exactly one target for each.
func (b *Branch) Bind(targets Targets) (*BoundBranch, error) {
	if targets == nil {
		return nil, fmt.Errorf(`Branch "%s".to() requires a targets object`, b.name)
	}
	targets = targets.unique()
	if b.dynamic == nil {
		for _, declared := range b.edges {
			if !slices.ContainsFunc(targets, func(t BranchTarget) bool { return t.Key == declared.name }) {
				return nil, fmt.Errorf(`Missing target for branch edge "%s" on branch "%s"`, declared.name, b.name)
			}
		}
		for _, target := range targets {
			if b.edgeForTarget(target.Key) == nil {
				return nil, fmt.Errorf(`Unexpected target "%s" not declared on branch "%s"`, target.Key, b.name)
			}
		}
	}
	for _, target := range targets {
		if target.Pipeline.missing() && target.Resolve == nil && target.ResolveContext == nil {
			return nil, fmt.Errorf(`Target "%s" on branch "%s" must be a Pipeline or a thunk returning a Pipeline`, target.Key, b.name)
		}
	}
	// Assigning this key to an ordinary JS object invokes the prototype setter.
	targets = slices.DeleteFunc(targets, func(t BranchTarget) bool { return t.Key == "__proto__" })
	return &BoundBranch{Branch: b, targets: targets}, nil
}

// BindFactory connects a dynamic branch to the targets that factory returns. It
// is called once per Compile, and must not return nil.
func (b *Branch) BindFactory(factory func() Targets) (*BoundBranch, error) {
	if factory == nil {
		return b.Bind(nil)
	}
	return b.BindFactoryContext(func(context.Context) (Targets, error) { return factory(), nil })
}

// BindFactoryContext defers a host factory to the compilation that needs its targets.
func (b *Branch) BindFactoryContext(factory func(context.Context) (Targets, error)) (*BoundBranch, error) {
	if factory == nil {
		return b.Bind(nil)
	}
	if b.dynamic == nil {
		return nil, fmt.Errorf(`Named branch "%s".to() requires a targets object`, b.name)
	}
	return &BoundBranch{Branch: b, factory: factory}, nil
}

// MustStep is [DefineStep] for static definitions; it panics on error, like the
// other Must functions.
func MustStep(def StepDef) *Step { return must(DefineStep(def)) }

// MustTerminal is [DefineTerminal] for static definitions.
func MustTerminal(def TerminalDef) *Terminal { return must(DefineTerminal(def)) }

// MustBranch is [DefineBranch] for static definitions.
func MustBranch(def BranchDef) *Branch { return must(DefineBranch(def)) }

// MustBind is [Branch.Bind] for static definitions.
func (b *Branch) MustBind(targets Targets) *BoundBranch { return must(b.Bind(targets)) }

// MustBindFactory is [Branch.BindFactory] for static definitions.
func (b *Branch) MustBindFactory(factory func() Targets) *BoundBranch {
	return must(b.BindFactory(factory))
}

// MustCompose is [Compose] for static definitions.
func MustCompose(def PipelineDef) *Pipeline { return must(Compose(def)) }

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

// PipelineDef defines a pipeline.
type PipelineDef struct {
	Name string
	// Spaces are the vocabularies that the keys of the pipeline belong to.
	Spaces []*Space
	// Request and Response are the contract with the caller.
	Request, Response Spec
	// Stages runs from the outermost to the tail.
	Stages []Stage
}

// Pipeline is a composed but not yet checked pipeline.
type Pipeline struct {
	spaces            []*Space
	name              string
	request, response Spec
	steps             []*Step
	tail              Stage // *Terminal, *BoundBranch or *Pipeline
}

func (p *Pipeline) Name() string  { return p.name }
func (p *Pipeline) missing() bool { return p == nil || p.tail == nil }

// Compose validates the structure of a pipeline. Whether its stages fit
// together is checked by [Compile].
func Compose(def PipelineDef) (*Pipeline, error) {
	if jsonx.Trim(def.Name) == "" {
		return nil, errors.New("compose requires a non-empty pipeline name")
	}
	if err := validateSpaces(def.Name, def.Spaces); err != nil {
		return nil, err
	}
	request, err := normalizeComposeSpec(def.Request, fmt.Sprintf(`pipeline "%s".request`, def.Name))
	if err != nil {
		return nil, err
	}
	response, err := normalizeComposeSpec(def.Response, fmt.Sprintf(`pipeline "%s".response`, def.Name))
	if err != nil {
		return nil, err
	}
	if len(def.Stages) == 0 {
		return nil, fmt.Errorf(`Pipeline "%s" stages must be a non-empty array ending with a terminal, bound branch, or pipeline`, def.Name)
	}
	p := &Pipeline{name: def.Name, spaces: slices.Clone(def.Spaces), request: request, response: response}
	last := len(def.Stages) - 1
	for i, stage := range def.Stages[:last] {
		switch stage := present(stage).(type) {
		case *Step:
			p.steps = append(p.steps, stage)
		case *Terminal, *BoundBranch:
			return nil, fmt.Errorf(`Tail stage "%s" in pipeline "%s" must be the final entry in stages`, stage.Name(), p.name)
		case *Branch:
			return nil, fmt.Errorf(`Branch "%s" in pipeline "%s" must be bound with .to(targets) as the final entry in stages`, stage.name, p.name)
		case *Pipeline:
			return nil, fmt.Errorf(`Pipeline "%s" in pipeline "%s" must be the final entry in stages`, stage.name, p.name)
		default:
			return nil, fmt.Errorf(`Pipeline "%s" stages[%d] is not a valid step stage`, p.name, i)
		}
	}
	switch stage := present(def.Stages[last]).(type) {
	case *Terminal, *BoundBranch, *Pipeline:
		p.tail = stage
	case *Branch:
		return nil, fmt.Errorf(`Branch "%s" in pipeline "%s" must be bound with .to(targets)`, stage.name, p.name)
	case *Step:
		return nil, fmt.Errorf(`Final stage "%s" in pipeline "%s" must be a terminal, bound branch, or pipeline`, stage.name, p.name)
	default:
		return nil, fmt.Errorf(`Pipeline "%s" final stage must be a valid terminal, bound branch, or pipeline`, p.name)
	}
	return p, nil
}

func present(stage Stage) Stage {
	switch stage.(type) {
	case *Step, *Terminal, *Branch, *BoundBranch, *Pipeline:
		if !stage.missing() {
			return stage
		}
	}
	return nil
}

func validateSpaces(pipeline string, spaces []*Space) error {
	if len(spaces) == 0 {
		return fmt.Errorf(`Pipeline "%s" spaces must be a non-empty array of Space tokens`, pipeline)
	}
	for i, space := range spaces {
		if space == nil || !space.defined {
			return fmt.Errorf(`Pipeline "%s" spaces[%d] is not a valid Space created by defineSpace`, pipeline, i)
		}
		if slices.Contains(spaces[:i], space) {
			return fmt.Errorf(`Pipeline "%s" passes the same Space more than once in spaces`, pipeline)
		}
	}
	return nil
}
