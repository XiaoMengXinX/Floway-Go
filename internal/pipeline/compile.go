package pipeline

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
)

// Compiled is a checked pipeline together with a snapshot of every branch
// target reachable from it. It is immutable, so executions that started with an
// older snapshot are unaffected by compiling again.
type Compiled struct {
	root    *Pipeline
	targets map[*Pipeline][]resolvedTarget
}

type resolvedTarget struct {
	key      string
	pipeline *Pipeline
}

// Name returns the name of the root pipeline.
func (c *Compiled) Name() string { return c.root.name }

func (c *Compiled) target(p *Pipeline, key string) *Pipeline {
	for _, target := range c.targets[p] {
		if target.key == key {
			return target.pipeline
		}
	}
	return nil
}

// Compile checks that every key a stage relies on is available wherever the
// stage can be reached, on requests and on every path a response can take, for p
// and all pipelines it leads to. Error texts are shown to administrators as
// plugin diagnostics.
func Compile(p *Pipeline) (*Compiled, error) {
	return CompileContext(context.Background(), p)
}

// CompileContext passes ctx to target factories and thunks during resolution.
func CompileContext(ctx context.Context, p *Pipeline) (*Compiled, error) {
	if p.missing() {
		return nil, errors.New("compile expects a Pipeline created by compose")
	}
	compiled := &Compiled{root: p, targets: map[*Pipeline][]resolvedTarget{}}
	queue := []*Pipeline{p}
	seen := map[*Pipeline]bool{p: true}
	enqueue := func(p *Pipeline) {
		if !seen[p] {
			seen[p] = true
			queue = append(queue, p)
		}
	}
	for len(queue) > 0 {
		p, queue = queue[0], queue[1:]
		atTail, err := validateLocalPipeline(p)
		if err != nil {
			return nil, err
		}
		switch tail := p.tail.(type) {
		case *Pipeline:
			for _, slot := range tail.request {
				if actual := atTail.state.get(slot.Key); slot.Presence == Required && actual != Required {
					return nil, fmt.Errorf(`Pipeline tail "%s" in pipeline "%s" requires request key "%s", but it is %s`,
						tail.name, p.name, slot.Key, presenceLabel(actual))
				}
			}
			enqueue(tail)
			origin := fmt.Sprintf(`pipeline tail "%s"`, tail.name)
			if err := validateUpwardArm(p, origin, newKeyFlow(tail.response), len(p.steps)); err != nil {
				return nil, err
			}
		case *BoundBranch:
			targets, err := tail.resolve(ctx, p)
			if err != nil {
				return nil, err
			}
			for _, target := range targets {
				if err := validateBranchTarget(p, tail.Branch, target, atTail); err != nil {
					return nil, err
				}
				enqueue(target.pipeline)
			}
			compiled.targets[p] = targets
		}
	}
	return compiled, nil
}

func (b *BoundBranch) resolve(ctx context.Context, p *Pipeline) ([]resolvedTarget, error) {
	targets := b.targets
	if b.factory != nil {
		var err error
		targets, err = b.factory(ctx)
		if err != nil {
			return nil, err
		}
		if targets == nil {
			return nil, fmt.Errorf(`Dynamic branch "%s" in pipeline "%s" target factory did not return a targets object`, b.name, p.name)
		}
	}
	resolved := make([]resolvedTarget, 0, len(targets))
	for _, target := range targets.unique() {
		pipeline := target.Pipeline
		if pipeline.missing() && target.ResolveContext != nil {
			var err error
			pipeline, err = target.ResolveContext(ctx)
			if err != nil {
				return nil, err
			}
		} else if pipeline.missing() && target.Resolve != nil {
			pipeline = target.Resolve()
		}
		if pipeline.missing() {
			return nil, fmt.Errorf(`Branch target "%s" on branch "%s" in pipeline "%s" did not resolve to a Pipeline`, target.Key, b.name, p.name)
		}
		resolved = append(resolved, resolvedTarget{target.Key, pipeline})
	}
	if b.dynamic != nil && len(resolved) == 0 && b.shortCircuit == nil {
		return nil, fmt.Errorf(`Dynamic branch "%s" in pipeline "%s" has no targets and no shortCircuit declaration`, b.name, p.name)
	}
	return resolved, nil
}

func validateBranchTarget(p *Pipeline, branch *Branch, target resolvedTarget, atTail *keyFlow) error {
	declared := branch.edgeForTarget(target.key)
	request := atTail.clone()
	label := fmt.Sprintf(`Pipeline "%s" branch "%s" (request on target "%s")`, p.name, branch.name, target.key)
	transform := edge{branch.request.needs, declared.request.provides, declared.request.consumes}
	if err := request.applyConsumeProvide(label, transform); err != nil {
		return err
	}
	for _, slot := range target.pipeline.request {
		if actual := request.state.get(slot.Key); slot.Presence == Required && actual != Required {
			return fmt.Errorf(`Branch target "%s" ("%s") on branch "%s" in pipeline "%s" requires request key "%s", but it is %s`,
				target.key, target.pipeline.name, branch.name, p.name, slot.Key, presenceLabel(actual))
		}
	}
	response := newKeyFlow(target.pipeline.response)
	path := fmt.Sprintf(` on branch target "%s" ("%s")`, target.key, target.pipeline.name)
	if err := response.applyDirectionStep(p.name, branch.name, "response", path, declared.response); err != nil {
		return err
	}
	origin := fmt.Sprintf(`branch target "%s" of branch "%s"`, target.key, branch.name)
	return validateUpwardArm(p, origin, response, len(p.steps))
}

// validateLocalPipeline checks p without looking into other pipelines, and
// returns the request keys as they reach the tail.
func validateLocalPipeline(p *Pipeline) (*keyFlow, error) {
	flow := newKeyFlow(p.request)
	for _, step := range p.steps {
		if err := flow.applyDirectionStep(p.name, step.name, "request", "", step.request); err != nil {
			return nil, err
		}
	}
	switch tail := p.tail.(type) {
	case *BoundBranch:
		if err := flow.checkNeeds(p.name, tail.name, "request", "", tail.request.needs); err != nil {
			return nil, err
		}
		if err := flow.checkBranchConsumes(p.name, tail.Branch); err != nil {
			return nil, err
		}
		if tail.shortCircuit != nil {
			origin := fmt.Sprintf(`shortCircuit of branch "%s"`, tail.name)
			if err := validateUpwardArm(p, origin, newKeyFlow(tail.shortCircuit), len(p.steps)); err != nil {
				return nil, err
			}
		}
	case *Terminal:
		if err := flow.checkNeeds(p.name, tail.name, "request", "", tail.request.needs); err != nil {
			return nil, err
		}
		origin := fmt.Sprintf(`terminal "%s"`, tail.name)
		if err := validateUpwardArm(p, origin, newKeyFlow(tail.response.provides), len(p.steps)); err != nil {
			return nil, err
		}
	}
	for i, step := range p.steps {
		if step.shortCircuit != nil {
			origin := fmt.Sprintf(`shortCircuit of step "%s"`, step.name)
			if err := validateUpwardArm(p, origin, newKeyFlow(step.shortCircuit), i); err != nil {
				return nil, err
			}
		}
	}
	return flow, nil
}

// validateUpwardArm follows a response outwards through the first `outer` steps
// of p and checks that what arrives is what p declares.
func validateUpwardArm(p *Pipeline, origin string, flow *keyFlow, outer int) error {
	for _, step := range slices.Backward(p.steps[:outer]) {
		if err := flow.applyDirectionStep(p.name, step.name, "response", " on path from "+origin, step.response); err != nil {
			return err
		}
	}
	for _, slot := range p.response {
		if actual := flow.state.get(slot.Key); slot.Presence == Required && actual != Required {
			return fmt.Errorf(`Pipeline "%s" response path from %s does not satisfy required response key "%s" (got %s)`,
				p.name, origin, slot.Key, presenceLabel(actual))
		}
	}
	for _, slot := range flow.state {
		if !p.response.get(slot.Key).valid() {
			return fmt.Errorf(`Pipeline "%s" response path from %s produces undeclared response key "%s"`, p.name, origin, slot.Key)
		}
	}
	return nil
}

// keyFlow is what is known about the keys of a record at one point of a graph.
type keyFlow struct {
	state Spec
	// consumed holds the keys that were removed and not provided again.
	consumed map[string]bool
}

func newKeyFlow(spec Spec) *keyFlow {
	return &keyFlow{slices.Clone(spec), map[string]bool{}}
}

func (f *keyFlow) clone() *keyFlow {
	return &keyFlow{slices.Clone(f.state), maps.Clone(f.consumed)}
}

func (f *keyFlow) applyDirectionStep(pipeline, stage, direction, path string, e edge) error {
	if err := f.checkNeeds(pipeline, stage, direction, path, e.needs); err != nil {
		return err
	}
	return f.applyConsumeProvide(fmt.Sprintf(`Pipeline "%s" stage "%s" (%s%s)`, pipeline, stage, direction, path), e)
}

func (f *keyFlow) checkNeeds(pipeline, stage, direction, path string, needs Spec) error {
	for _, slot := range needs {
		actual := f.state.get(slot.Key)
		switch {
		case slot.Presence == Required && actual != Required:
			return fmt.Errorf(`Pipeline "%s" stage "%s" requires %s key "%s"%s, but it is %s`,
				pipeline, stage, direction, slot.Key, path, presenceLabel(actual))
		case slot.Presence == Optional && f.consumed[slot.Key]:
			return fmt.Errorf(`Pipeline "%s" stage "%s" needs optional %s key "%s"%s, but it was consumed and not re-provided`,
				pipeline, stage, direction, slot.Key, path)
		}
	}
	return nil
}

func (f *keyFlow) checkConsumes(label string, needs Spec, consumes []string) error {
	for _, key := range consumes {
		if f.consumed[key] {
			return fmt.Errorf(`%s consumes key "%s", which was already consumed and not re-provided`, label, key)
		}
		if !f.state.get(key).valid() && needs.get(key) != Optional {
			return fmt.Errorf(`%s consumes key "%s", which is unavailable`, label, key)
		}
	}
	return nil
}

func (f *keyFlow) checkBranchConsumes(pipeline string, b *Branch) error {
	if b.dynamic != nil {
		label := fmt.Sprintf(`Pipeline "%s" dynamic branch "%s" (request)`, pipeline, b.name)
		return f.checkConsumes(label, b.request.needs, b.dynamic.request.consumes)
	}
	for _, declared := range b.edges {
		label := fmt.Sprintf(`Pipeline "%s" branch "%s" (request on edge "%s")`, pipeline, b.name, declared.name)
		if err := f.checkConsumes(label, b.request.needs, declared.request.consumes); err != nil {
			return err
		}
	}
	return nil
}

func (f *keyFlow) applyConsumeProvide(label string, e edge) error {
	if err := f.checkConsumes(label, e.needs, e.consumes); err != nil {
		return err
	}
	for _, key := range e.consumes {
		f.state.remove(key)
		f.consumed[key] = true
	}
	for _, slot := range e.provides {
		delete(f.consumed, slot.Key)
		if slot.Presence == Required || f.state.get(slot.Key) != Required {
			f.state.set(slot.Key, slot.Presence)
		}
	}
	return nil
}
