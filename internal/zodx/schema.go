package zodx

import (
	"context"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Schema validates a value and may convert it.
type Schema interface {
	// Run validates input, which is jsonx.Undefined for a missing value. The
	// error is for failures of the validator itself; it ends the whole parse.
	Run(ctx context.Context, input jsonx.Value) (Result, error)
	// Optional reports whether an object may lack a member of this schema. If
	// so, Run still gets jsonx.Undefined and may provide a value.
	Optional() bool
}

// Result is the outcome of [Schema.Run].
type Result struct {
	// Value is the converted value. If there are issues, it is what the
	// refinements of enclosing schemas see.
	Value jsonx.Value
	// Issues is empty if the value is valid. It belongs to the receiver.
	Issues []Issue
}

// Parse validates input and returns the converted value. Issues are returned as
// an [*Error].
func Parse(ctx context.Context, schema Schema, input jsonx.Value) (jsonx.Value, error) {
	result, err := schema.Run(ctx, input)
	if err != nil {
		return nil, err
	}
	if len(result.Issues) > 0 {
		return nil, &Error{result.Issues}
	}
	return result.Value, nil
}

// Type is a schema of this package.
type Type struct {
	parse    func(ctx context.Context, input jsonx.Value) (Result, error)
	optional bool
	checks   []check
	message  string

	skipMissing bool // objects do not run the schema for a missing member

	literals []jsonx.Value // accepted values of a literal or an enum
	fields   []Field       // of an object
}

// Run implements [Schema].
func (t *Type) Run(ctx context.Context, input jsonx.Value) (Result, error) {
	result, err := t.parse(ctx, input)
	if err != nil {
		return Result{}, err
	}
	aborted, stopped := false, false
	note := func(issues []Issue) {
		for _, issue := range issues {
			aborted = aborted || issue.severity != continuable
			stopped = stopped || issue.severity == fatal
		}
	}
	note(result.Issues)
	for _, check := range t.checks {
		if check.ofLength && (stopped || !hasLength(result.Value)) || !check.ofLength && aborted {
			continue
		}
		before := len(result.Issues)
		check.run(&result)
		note(result.Issues[before:])
	}
	for i := range result.Issues {
		issue := &result.Issues[i]
		if issue.Message == "" {
			issue.Message = t.message
		}
		if issue.Message == "" {
			issue.Message = issue.fallback
		}
	}
	return result, nil
}

// Optional implements [Schema].
func (t *Type) Optional() bool { return t.optional }

// Message sets the message of all issues that this schema itself reports and
// that have no message of their own. Members and elements are not affected.
func (t *Type) Message(message string) *Type {
	changed := *t
	changed.message = message
	return &changed
}

func (t *Type) with(c check) *Type {
	changed := *t
	changed.checks = slices.Concat(t.checks, []check{c})
	return &changed
}

// Nullable is [Nullable](t).
func (t *Type) Nullable() *Type { return Nullable(t) }

// OrUndefined is [Optional](t).
func (t *Type) OrUndefined() *Type { return Optional(t) }

// ExactOptional is [ExactOptional](t).
func (t *Type) ExactOptional() *Type { return ExactOptional(t) }

// Nullish is Optional(Nullable(t)).
func (t *Type) Nullish() *Type { return Optional(Nullable(t)) }

// Default is [Default](t, value).
func (t *Type) Default(value jsonx.Value) *Type { return Default(t, value) }

// Pipe is [Pipe](t, out).
func (t *Type) Pipe(out Schema) *Type { return Pipe(t, out) }

// Transform is [Pipe](t, [Transform](convert)).
func (t *Type) Transform(convert func(v jsonx.Value) (jsonx.Value, error)) *Type {
	return Pipe(t, Transform(convert))
}

// Refine adds a check that accept returns true. The issue is reported for the
// given path below the value.
func (t *Type) Refine(accept func(v jsonx.Value) bool, message string, path ...any) *Type {
	return t.with(check{run: func(r *Result) {
		if !accept(r.Value) {
			(&Refinement{result: r}).AddIssueAt(message, path...)
		}
	}})
}

// SuperRefine adds a check that can report any number of issues.
func (t *Type) SuperRefine(inspect func(v jsonx.Value, r *Refinement)) *Type {
	return t.with(check{run: func(r *Result) {
		inspect(r.Value, &Refinement{result: r})
	}})
}

// Refinement collects the issues of a [Type.SuperRefine] check.
type Refinement struct{ result *Result }

// AddIssue reports an issue, like ctx.addIssue. Later checks still run.
func (r *Refinement) AddIssue(message string, path ...any) {
	r.add(continuable, message, path)
}

// AddIssueAt reports a custom issue with path before message in its wire form.
func (r *Refinement) AddIssueAt(message string, path ...any) {
	issue := newIssue(continuable, invalidInput, jsonx.M("code", "custom"))
	issue.Message, issue.Path = message, path
	r.result.Issues = append(r.result.Issues, issue)
}

// AddFinalIssue reports an issue, like ctx.issues.push. Later refinements of
// this and of enclosing schemas do not run.
func (r *Refinement) AddFinalIssue(message string, path ...any) {
	r.add(aborting, message, path)
}

func (r *Refinement) add(severity severity, message string, path []any) {
	issue := customIssue(severity, message)
	issue.Path = path
	r.result.Issues = append(r.result.Issues, issue)
}

const invalidInput = "Invalid input"

func customIssue(severity severity, message string) Issue {
	issue := newIssue(severity, invalidInput, jsonx.M("code", "custom"), jsonx.M("message", nil))
	issue.Message = message
	return issue
}
