package zodx

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// severity is the continue flag of a Zod issue. It decides what still runs
// after the issue was added.
type severity uint8

const (
	aborting    severity = iota // unset: only length checks still run
	fatal                       // false: nothing runs
	continuable                 // true: everything runs
)

// Issue is one problem with a value.
type Issue struct {
	// Path leads from the validated value to the problem. Its elements are
	// strings and ints.
	Path    []any
	Message string

	// fields holds all members in output order. The values of path and message
	// are placeholders for the fields above.
	fields   *jsonx.Object
	severity severity
	fallback string // the message if neither check nor schema has one
}

// NewIssue returns an issue with the members of fields, which may include path
// and message. If continues is set, later checks and refinements of enclosing
// schemas still run. It is meant for implementations of [Schema].
func NewIssue(fields *jsonx.Object, continues bool) Issue {
	issue := Issue{fields: fields.ShallowCopy()}
	if continues {
		issue.severity = continuable
	}
	issue.Message, _ = fields.String("message")
	path, _ := fields.Array("path")
	for _, element := range path.All() {
		if index, ok := jsonx.ReadSafeInteger(element); ok {
			element = int(index)
		}
		issue.Path = append(issue.Path, element)
	}
	issue.completeFields()
	return issue
}

func newIssue(severity severity, fallback string, fields ...jsonx.Member) Issue {
	issue := Issue{fields: jsonx.NewObject(fields...), severity: severity, fallback: fallback}
	issue.completeFields()
	return issue
}

func (i *Issue) completeFields() {
	for _, key := range []string{"path", "message"} {
		if !i.fields.Has(key) {
			i.fields.Set(key, nil)
		}
	}
}

// Code returns the kind of issue, such as "invalid_type".
func (i Issue) Code() string {
	code, _ := i.fields.String("code")
	return code
}

// Object returns the issue as Zod reports it.
func (i Issue) Object() *jsonx.Object {
	path := jsonx.NewArray()
	for _, element := range i.Path {
		if index, ok := element.(int); ok {
			element = jsonx.Int(int64(index))
		}
		path.Append(element)
	}
	object := i.fields.ShallowCopy()
	object.Set("path", path)
	object.Set("message", i.Message)
	return object
}

// under returns the issues as seen from a container that holds the validated
// value at key.
func under(key any, issues []Issue) []Issue {
	for n := range issues {
		issues[n].Path = slices.Concat([]any{key}, issues[n].Path)
	}
	return issues
}

func issueObjects(issues []Issue) *jsonx.Array {
	objects := jsonx.NewArray()
	for _, issue := range issues {
		objects.Append(issue.Object())
	}
	return objects
}

// Error is a ZodError: the non-empty list of issues of a rejected value.
type Error struct {
	Issues []Issue
}

// Error returns the issues as indented JSON.
func (e *Error) Error() string {
	encoded, err := jsonx.Encode(issueObjects(e.Issues))
	if err != nil {
		panic(err)
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, encoded, "", "  "); err != nil {
		panic(err)
	}
	return indented.String()
}

// ErrorName returns "ZodError".
func (e *Error) ErrorName() string { return "ZodError" }
