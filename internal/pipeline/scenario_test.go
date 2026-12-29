package pipeline

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// runScenario interprets the program of a runtime, custody or stream vector in
// both modes. synctest turns a deadlock and a goroutine left behind into a
// failure.
func runScenario(c *testvec.Case) {
	for _, mode := range []AssertionMode{AssertNever, AssertAlways} {
		label, want := "production", c.Raw.Field("expect")
		if mode == AssertAlways {
			label = "assertions"
			if other, ok := c.Raw.Get("expectAssertions"); ok {
				want = other
			}
		}
		synctest.Test(c.TB.(*testing.T), func(*testing.T) {
			s := &scenario{
				c: c, lanes: map[string][]any{}, counts: map[string]int{}, gates: map[string]chan struct{}{},
				errors: map[string]error{}, names: map[*resource]string{}, resources: map[string]*resource{},
				signals: map[string][]context.Context{},
			}
			s.run(mode)
			s.compare(label, want.(*jsonx.Object))
		})
	}
}

type scenario struct {
	c        *testvec.Case
	host     *Host
	abort    context.CancelCauseFunc
	compiled map[string]*Compiled

	mu         sync.Mutex
	lanes      map[string][]any
	timeline   []string // tags of all events
	counts     map[string]int
	gates      map[string]chan struct{}
	errors     map[string]error
	names      map[*resource]string
	resources  map[string]*resource
	signals    map[string][]context.Context // by tag of onAbort
	background []any
	logs       []any
	tasks      []*Task
	offered    int
	hostError  error
}

func (s *scenario) run(mode AssertionMode) {
	raw, _ := s.c.Raw.Object("graph")
	g, failure := buildGraph(raw, s.executeStage)
	if failure != nil {
		s.c.Fatal(failure)
	}
	s.compiled = map[string]*Compiled{}
	for id, p := range g.pipelines {
		compiled, err := Compile(p)
		if err != nil {
			s.c.Fatal(err)
		}
		s.compiled[id] = compiled
	}

	external, abort := context.WithCancelCause(context.Background())
	defer abort(nil)
	s.abort = abort
	main := &body{s: s, lane: "host", vars: &variables{values: map[string]any{}}}
	if reasons, ok := s.c.Raw.Array("preAborted"); ok {
		s.abort(thrown(must(main.eval(reasons.At(0)))))
	}
	throwsAt, _ := jsonx.ReadSafeInteger(s.c.Raw.Field("waitUntilThrows"))
	rethrows := s.c.Raw.Field("onBackgroundErrorRethrows") == true
	s.host = NewHost(external, HostOptions{
		Assertions: mode,
		WaitUntil: func(task *Task) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.offered++; s.offered == int(throwsAt) {
				return s.errorCalled("waitUntil-closed")
			}
			s.tasks = append(s.tasks, task)
			return nil
		},
		OnBackgroundError: func(err error, source BackgroundErrorSource) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.background = append(s.background, jsonx.NewObject(jsonx.M("source", string(source)), jsonx.M("error", s.export(err))))
			if rethrows {
				return err
			}
			return nil
		},
	})
	// Runtime scenarios observe the core logger before host redaction.
	s.host.state.host.sink = func(entry LogEntry) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.logs = append(s.logs, entryObject(entry))
	}
	main.scope = &s.host.Scope
	program, _ := s.c.Raw.Array("host")
	_, s.hostError = main.exec(program)
	s.host.DrainBackground()
	synctest.Wait() // for callbacks of onAbort
}

// executeStage runs the program of a stage in a lane of its own.
func (s *scenario) executeStage(id string, program any, req Record, scope interpreterScope) (Record, error) {
	lane := ""
	keys, _ := s.c.Raw.Object("laneKeys")
	if key, ok := keys.String(id); ok {
		value, _ := req.Get(key)
		lane = fmt.Sprintf("%s@%v", id, value)
	} else {
		lane = s.numbered(id)
	}
	b := &body{s: s, lane: lane, scope: scope, vars: &variables{values: map[string]any{
		"req": objectOf(req), "services": scope.(interface{ Services() any }).Services(),
	}}}
	done, err := b.exec(program.(*jsonx.Array))
	if err != nil {
		return Record{}, err
	}
	return recordOf(done.value), nil
}

func (s *scenario) numbered(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.counts[name]++
	return fmt.Sprintf("%s#%d", name, s.counts[name])
}

func (s *scenario) record(lane, tag string, values ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	event := []any{tag}
	for _, value := range values {
		event = append(event, s.export(value))
	}
	pairs, _ := s.c.Raw.Array("abortedBefore")
	for _, item := range pairs.All() {
		pair := item.(*jsonx.Array)
		if pair.At(1) != tag {
			continue
		}
		signals := s.signals[pair.At(0).(string)]
		if len(signals) == 0 {
			s.c.Errorf("%s happened before the signal of %v existed", tag, pair.At(0))
		}
		for _, ctx := range signals {
			if ctx.Err() == nil {
				s.c.Errorf("%s happened before the abort seen by %v", tag, pair.At(0))
			}
		}
	}
	s.lanes[lane] = append(s.lanes[lane], event)
	s.timeline = append(s.timeline, tag)
}

func (s *scenario) gate(name string) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gates[name] == nil {
		s.gates[name] = make(chan struct{})
	}
	return s.gates[name]
}

// errorCalled returns the one error of a scenario that has the given text. s.mu
// must be held.
func (s *scenario) errorCalled(text string) error {
	if s.errors[text] == nil {
		s.errors[text] = errors.New(text)
	}
	return s.errors[text]
}

// export converts an interpreter value for comparison. s.mu must be held.
func (s *scenario) export(v any) any {
	if r := resourceOf(v); r != nil {
		return resourceRef{s.names[r]}
	}
	switch v := v.(type) {
	case *object:
		exported := jsonx.NewObject()
		for key, value := range v.All() {
			exported.Set(key, s.export(value))
		}
		return exported
	case []any:
		items := make([]any, len(v))
		for i, item := range v {
			items[i] = s.export(item)
		}
		return items
	case *Thrown:
		return s.export(v.Value)
	}
	return v
}

func (s *scenario) compare(mode string, want *jsonx.Object) {
	c := s.c
	c.Helper()
	statuses := []any{}
	for _, task := range s.tasks {
		if task.Err() == nil {
			statuses = append(statuses, "fulfilled")
		} else {
			statuses = append(statuses, "rejected")
		}
	}
	failed := c.Failed()
	lanes, _ := want.Object("lanes")
	for name, events := range lanes.All() {
		c.Diff(mode+": lane "+name, events, s.lanes[name])
	}
	for name, events := range s.lanes {
		if !lanes.Has(name) {
			c.Errorf("%s: unexpected lane %s: %v", mode, name, events)
		}
	}
	c.Diff(mode+": logs", want.Field("logs"), s.logs)
	s.compareMultiset(mode+": background", want.Field("background"), s.background)
	s.compareMultiset(mode+": waitUntil", want.Field("waitUntil"), statuses)
	if wantError, ok := want.Get("hostError"); ok {
		c.Diff(mode+": hostError", wantError, s.hostError)
	} else if s.hostError != nil {
		c.Errorf("%s: host program failed: %v", mode, s.hostError)
	}
	order, _ := c.Raw.Array("before")
	for _, item := range order.All() {
		pair := item.(*jsonx.Array)
		first, second := slices.Index(s.timeline, pair.At(0).(string)), slices.Index(s.timeline, pair.At(1).(string))
		if first < 0 || second < first {
			c.Errorf("%s: want %v before %v", mode, pair.At(0), pair.At(1))
		}
	}
	if !failed && c.Failed() {
		c.Logf("%s: events in order: %s", mode, strings.Join(s.timeline, ", "))
	}
}

func (s *scenario) compareMultiset(label string, raw any, got []any) {
	s.c.Helper()
	want := raw.(*jsonx.Array)
	rest := slices.Clone(got)
	for _, item := range want.All() {
		i := slices.IndexFunc(rest, func(candidate any) bool { return testvec.Diff(s.c.Expect(item), candidate) == "" })
		if i < 0 {
			s.c.Errorf("%s: got %v, missing %v", label, got, item)
			return
		}
		rest = slices.Delete(rest, i, i+1)
	}
	if len(rest) > 0 {
		s.c.Errorf("%s: unexpected %v", label, rest)
	}
}
