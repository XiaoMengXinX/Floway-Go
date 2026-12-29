package accesscontrol

import (
	"math"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestRepeatedRecordID(t *testing.T) {
	scope := AccessScope{Kind: UpstreamsScope}
	r := &AccessRecord{ID: 1, AccessRecordInput: AccessRecordInput{Scope: scope, Values: jsonx.NewObject(jsonx.M(ModelUse, true))}}
	res, err := ResolveAssignments(t.Context(), []*AccessRecord{r, r}, scope, AccessEvaluation{})
	if err != nil || len(res.Records) != 2 || len(res.Decisions) != 1 || len(res.Decisions[0].Permissions) != 1 || res.Values.Field(ModelUse) != true {
		t.Fatal(res, err)
	}
}

func TestRepeatedIDAcrossScopes(t *testing.T) {
	global := AccessScope{Kind: UpstreamsScope}
	a := &AccessRecord{ID: 7, AccessRecordInput: AccessRecordInput{Scope: global, Values: jsonx.NewObject(jsonx.M(ModelUse, true))}}
	b := *a
	b.Scope = AccessScope{Kind: UpstreamScope, UpstreamID: "x"}
	res, err := ResolveAssignments(t.Context(), []*AccessRecord{&b, a}, global, AccessEvaluation{})
	if err != nil || len(res.Records) != 2 || res.Records[0] != &b || res.Records[1] != a || len(res.Decisions) != 1 || len(res.Decisions[0].Permissions) != 1 {
		t.Fatal(res, err)
	}
}

func TestUndefinedModelUse(t *testing.T) {
	specific := AccessScope{Kind: UpstreamScope, UpstreamID: "x"}
	values := jsonx.NewObject()
	values.Define(ModelUse, jsonx.Undefined)
	resolver, err := NewAccessResolver([]*AccessRecord{
		{ID: 1, AccessRecordInput: AccessRecordInput{Scope: AccessScope{Kind: UpstreamsScope}, Values: jsonx.NewObject(jsonx.M(ModelUse, true))}},
		{ID: 2, AccessRecordInput: AccessRecordInput{Scope: specific, Values: values}},
		{ID: 3, AccessRecordInput: AccessRecordInput{Scope: AccessScope{Kind: UpstreamModelScope, UpstreamID: "x", Model: ModelPattern{Kind: ExactPattern, Value: "m"}}, Values: values}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ok, err := resolver.Satisfies(t.Context(), specific, AccessRequirement{Permission: ModelUse}, AccessEvaluation{})
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if plan := resolver.PlanModelUse(AccessEvaluation{}); len(plan.UpstreamsWithModelRules) != 0 {
		t.Fatal(plan)
	}
}
func TestUnorderedModelWeightsUseID(t *testing.T) {
	exact := AccessScope{Kind: UpstreamModelScope, UpstreamID: "x", Model: ModelPattern{Kind: ExactPattern, Value: "m"}}
	regex := exact
	regex.Model = ModelPattern{Kind: RegexPattern, Value: "^m$"}
	r, err := NewAccessResolver([]*AccessRecord{
		{ID: 2, AccessRecordInput: AccessRecordInput{Scope: exact, SortOrder: math.NaN(), Values: jsonx.NewObject(jsonx.M(ModelUse, false))}},
		{ID: 1, AccessRecordInput: AccessRecordInput{Scope: regex, Values: jsonx.NewObject(jsonx.M(ModelUse, true))}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := r.Satisfies(t.Context(), exact, AccessRequirement{Permission: ModelUse}, AccessEvaluation{}); err != nil || !ok {
		t.Fatal(ok, err)
	}
}
