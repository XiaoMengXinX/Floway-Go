package accesscontrol_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func object(v any) *jsonx.Object {
	o, _ := v.(*jsonx.Object)
	return o
}

func records(v any) []*accesscontrol.AccessRecord {
	var list []*accesscontrol.AccessRecord
	for _, raw := range v.(*jsonx.Array).All() {
		o := object(raw)
		record := &accesscontrol.AccessRecord{AccessRecordInput: accesscontrol.RecordInputOf(o)}
		record.ID, _ = jsonx.ReadSafeInteger(o.Field("id"))
		record.CreatedAt, _ = o.String("createdAt")
		record.UpdatedAt, _ = o.String("updatedAt")
		list = append(list, record)
	}
	return list
}

func evaluation(o *jsonx.Object) accesscontrol.AccessEvaluation {
	var e accesscontrol.AccessEvaluation
	for _, group := range o.Field("targetGroups").(*testvec.Set).Items {
		id, _ := jsonx.ReadSafeInteger(group)
		e.TargetGroups = append(e.TargetGroups, id)
	}
	if id, ok := jsonx.ReadSafeInteger(o.Field("subjectUserId")); ok {
		e.SubjectUserID = &id
	}
	return e
}

func requirement(o *jsonx.Object) accesscontrol.AccessRequirement {
	permission, _ := o.String("permission")
	level, _ := o.String("level")
	return accesscontrol.AccessRequirement{Permission: permission, Level: level}
}

func set(ids []string) *testvec.Set {
	items := make([]any, len(ids))
	for i, id := range ids {
		items[i] = id
	}
	return &testvec.Set{Items: items}
}

// holdsUndefined reports whether the vector has values with an undefined member,
// which the value model represents as a missing one.
func holdsUndefined(raw any) bool {
	for _, member := range object(raw).All() {
		if o := object(member); o.Has("$undefined") || holdsUndefined(o) {
			return true
		}
	}
	return false
}

// holdsUndefinedPermission is holdsUndefined for permissions only, which are
// optional.
func holdsUndefinedPermission(raw any) bool {
	values := object(raw)
	if values.Has("values") {
		values = object(values.Field("values"))
	}
	for _, permission := range accesscontrol.AccessPermissions {
		if object(values.Field(permission)).Has("$undefined") {
			return true
		}
	}
	return false
}

func safeParse(schema zodx.Schema) func(*testvec.Case) {
	return func(c *testvec.Case) {
		value, err := zodx.Parse(c.Context(), schema, c.Arg(0))
		if args, _ := c.Raw.Array("args"); holdsUndefinedPermission(args.At(0)) {
			if object(c.Arg(0)).Has("scope") {
				if err == nil || !strings.Contains(err.Error(), "Access record must set at least one permission") {
					c.Error(err)
				}
			} else if err != nil {
				c.Error(err)
			}
			return
		}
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

func constant(c *testvec.Case) any {
	switch c.Raw.Field("name") {
	case "ACCESS_PERMISSIONS":
		return accesscontrol.AccessPermissions
	case "upstreamEditLevelRank":
		ranks := jsonx.NewObject()
		for _, level := range []string{accesscontrol.EditOff, accesscontrol.EditModels, accesscontrol.EditFull} {
			ranks.Set(level, jsonx.Int(int64(accesscontrol.UpstreamEditLevelRank(level))))
		}
		return ranks
	case "groupRuleAppliesToMembers":
		applies := jsonx.NewObject()
		for _, permission := range accesscontrol.AccessPermissions {
			applies.Set(permission, accesscontrol.GroupRuleAppliesToMembers(permission))
		}
		return applies
	}
	c.Fatal("unknown constant")
	return nil
}

func TestVectors(t *testing.T) {
	t.Parallel()
	scoped := func(f func(accesscontrol.AccessScope) any) func(*testvec.Case) {
		return func(c *testvec.Case) { c.Check(f(accesscontrol.ScopeOf(object(c.Arg(0)))), nil) }
	}
	testvec.RunWith(t, testvec.Options{Parallel: true}, testvec.Handlers{
		"constants":            func(c *testvec.Case) { c.Check(constant(c), nil) },
		"accessScopeKey":       scoped(func(s accesscontrol.AccessScope) any { return s.Key() }),
		"canonicalAccessScope": scoped(func(s accesscontrol.AccessScope) any { return s.Object() }),
		"accessScopeDepth":     scoped(func(s accesscontrol.AccessScope) any { return s.Depth() }),
		"accessScopeOrderGroup": scoped(func(s accesscontrol.AccessScope) any {
			return s.OrderGroup()
		}),
		"permissionsForScope": scoped(func(s accesscontrol.AccessScope) any { return s.Permissions() }),
		"administratorAccessValues": scoped(func(s accesscontrol.AccessScope) any {
			return accesscontrol.AdministratorAccessValues(s)
		}),
		"accessValueSatisfied": func(c *testvec.Case) {
			c.Check(accesscontrol.AccessValueSatisfied(c.Arg(0), requirement(object(c.Arg(1)))), nil)
		},
		"AccessRecordConflictError": func(c *testvec.Case) {
			err := &accesscontrol.AccessRecordConflictError{Message: testvec.Arg[string](c, 0)}
			c.Check(jsonx.NewObject(jsonx.M("name", testvec.ErrorName(err)), jsonx.M("message", err.Error())), nil)
		},
		"sameModelOrderBoundary": func(c *testvec.Case) {
			c.Check(accesscontrol.SameModelOrderBoundary(
				accesscontrol.RecordInputOf(object(c.Arg(0))), accesscontrol.RecordInputOf(object(c.Arg(1)))), nil)
		},
		"validateAccessRecordInput": func(c *testvec.Case) {
			err := accesscontrol.ValidateAccessRecordInput(accesscontrol.RecordInputOf(object(c.Arg(0))))
			if args, _ := c.Raw.Array("args"); holdsUndefined(args.At(0)) {
				if err == nil || err.Error() != "Access record must set at least one permission" {
					c.Error(err)
				}
				return
			}
			c.Check(jsonx.Undefined, err)
		},

		"accessPrincipalSchema":   safeParse(accesscontrol.AccessPrincipalSchema),
		"modelPatternSchema":      safeParse(accesscontrol.ModelPatternSchema),
		"accessScopeSchema":       safeParse(accesscontrol.AccessScopeSchema),
		"accessTargetScopeSchema": safeParse(accesscontrol.AccessTargetScopeSchema),
		"accessValuesSchema":      safeParse(accesscontrol.AccessValuesSchema),
		"accessRecordInputSchema": safeParse(accesscontrol.AccessRecordInputSchema),

		"resolveAssignments": func(c *testvec.Case) {
			got, err := accesscontrol.ResolveAssignments(c.Context(), records(c.Arg(0)),
				accesscontrol.ScopeOf(object(c.Arg(1))), evaluation(object(c.Arg(2))))
			c.Check(got.Object(), err)
		},
		"resolveEffectiveAssignments": func(c *testvec.Case) {
			input := object(c.Arg(0))
			isAdmin, _ := input.Bool("isAdmin")
			got, err := accesscontrol.ResolveEffectiveAssignments(c.Context(), records(input.Field("records")),
				accesscontrol.ScopeOf(object(input.Field("scope"))), evaluation(input), isAdmin)
			c.Check(got.Object(), err)
		},
		"createAccessResolver": func(c *testvec.Case) {
			resolver, err := accesscontrol.NewAccessResolver(records(c.Arg(0)))
			if err != nil {
				c.CheckError(err)
				return
			}
			steps, _ := c.Raw.Array("steps")
			for i, raw := range steps.All() {
				step := &testvec.Case{TB: c.TB, Raw: object(raw)}
				switch step.Raw.Field("op") {
				case "planModelUse":
					plan := resolver.PlanModelUse(evaluation(object(step.Arg(0))))
					step.Check(jsonx.NewObject(
						jsonx.M("globalAllowed", plan.GlobalAllowed),
						jsonx.M("candidateUpstreamIds", set(plan.CandidateUpstreamIDs)),
						jsonx.M("deniedUpstreamIds", set(plan.DeniedUpstreamIDs)),
						jsonx.M("upstreamsWithModelRules", set(plan.UpstreamsWithModelRules)),
						jsonx.M("upstreamsWithModelGrants", set(plan.UpstreamsWithModelGrants))), nil)
				case "satisfies":
					step.Check(resolver.Satisfies(c.Context(), accesscontrol.ScopeOf(object(step.Arg(0))),
						requirement(object(step.Arg(1))), evaluation(object(step.Arg(2)))))
				default:
					c.Fatalf("step %d: unknown operation", i)
				}
			}
		},
	})
}

func modelRecord(id int64, pattern accesscontrol.ModelPattern) *accesscontrol.AccessRecord {
	return &accesscontrol.AccessRecord{ID: id, AccessRecordInput: accesscontrol.AccessRecordInput{
		Principal: accesscontrol.AccessPrincipal{Kind: accesscontrol.UserPrincipal, ID: 2},
		Scope:     accesscontrol.AccessScope{Kind: accesscontrol.UpstreamModelScope, UpstreamID: "u", Model: pattern},
		SortOrder: float64(id),
		Values:    jsonx.NewObject(jsonx.M(accesscontrol.ModelUse, true)),
	}}
}

func TestResolverConcurrent(t *testing.T) {
	t.Parallel()
	resolver, err := accesscontrol.NewAccessResolver([]*accesscontrol.AccessRecord{
		modelRecord(1, accesscontrol.ModelPattern{Kind: accesscontrol.RegexPattern, Value: `^gpt-(\d)\1$`}),
	})
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for i := range 32 {
		group.Go(func() {
			target := accesscontrol.AccessScope{Kind: accesscontrol.UpstreamModelScope, UpstreamID: "u",
				Model: accesscontrol.ModelPattern{Kind: accesscontrol.ExactPattern, Value: fmt.Sprintf("gpt-%02d", i)}}
			allowed, err := resolver.Satisfies(t.Context(), target,
				accesscontrol.AccessRequirement{Permission: accesscontrol.ModelUse}, accesscontrol.AccessEvaluation{})
			if err != nil || allowed != (i%11 == 0) {
				t.Errorf("%s: got %v, %v", target.Model.Value, allowed, err)
			}
		})
	}
	group.Wait()
}

func TestResolverCanceled(t *testing.T) {
	t.Parallel()
	resolver, err := accesscontrol.NewAccessResolver([]*accesscontrol.AccessRecord{
		modelRecord(1, accesscontrol.ModelPattern{Kind: accesscontrol.RegexPattern, Value: `^(a|aa)+\1?(?=$)`}),
	})
	if err != nil {
		t.Fatal(err)
	}
	cause := errors.New("client is gone")
	ctx, cancel := context.WithTimeoutCause(t.Context(), 50*time.Millisecond, cause)
	defer cancel()
	target := accesscontrol.AccessScope{Kind: accesscontrol.UpstreamModelScope, UpstreamID: "u",
		Model: accesscontrol.ModelPattern{Kind: accesscontrol.ExactPattern, Value: strings.Repeat("a", 60) + "!"}}
	if _, err := resolver.Resolve(ctx, target, accesscontrol.AccessEvaluation{}); !errors.Is(err, cause) {
		t.Errorf("got error %v", err)
	}
}
