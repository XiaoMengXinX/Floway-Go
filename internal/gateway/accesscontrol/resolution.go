package accesscontrol

import (
	"cmp"
	"context"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsregexp"
)

// AccessEvaluation is the context of a decision.
type AccessEvaluation struct {
	// TargetGroups lists the groups of the user that is the target.
	TargetGroups []int64
	// SubjectUserID is the user who wants to do something, if known.
	SubjectUserID *int64
}

// PermissionDecision says whether a record counts for a permission.
type PermissionDecision struct {
	Permission   Permission
	OverriddenBy *AccessRecord // nil if the record is effective
}

// RecordDecisions holds the decisions about one record.
type RecordDecisions struct {
	RecordID    int64
	Permissions []PermissionDecision
}

// AccessResolution is the access to a target and how it comes about.
type AccessResolution struct {
	Values AccessValues // of all permissions of the target
	// Records lists the records that concern the target, even if they do not
	// count, in the order given to [NewAccessResolver].
	Records []*AccessRecord
	// Decisions lists each record ID once in input order. It is empty for administrators.
	Decisions []RecordDecisions
}

// Object returns the JSON form.
func (r AccessResolution) Object() *jsonx.Object {
	records, decisions := jsonx.NewArray(), jsonx.NewArray()
	for _, record := range r.Records {
		records.Append(record.Object())
	}
	for _, decision := range r.Decisions {
		permissions := jsonx.NewObject()
		for _, p := range decision.Permissions {
			state := jsonx.NewObject(jsonx.M("kind", "effective"))
			if p.OverriddenBy != nil {
				state = jsonx.NewObject(jsonx.M("kind", "overridden"), jsonx.M("by", p.OverriddenBy.Object()))
			}
			permissions.Set(p.Permission, state)
		}
		decisions.Append(jsonx.NewObject(jsonx.M("recordId", jsonx.Int(decision.RecordID)), jsonx.M("permissions", permissions)))
	}
	return jsonx.NewObject(jsonx.M("values", r.Values), jsonx.M("records", records), jsonx.M("decisions", decisions))
}

// AccessResolver evaluates a fixed list of records. It is safe for concurrent
// use.
type AccessResolver struct {
	records []*AccessRecord
	buckets map[AccessScope]*bucket
	// upstreams lists the upstreams with records of their own, and
	// modelUpstreams those with records about models, by first occurrence.
	upstreams, modelUpstreams []string
	models                    map[string][]*bucket // by upstream; sorted by precedence
}

// bucket holds the records of one scope.
type bucket struct {
	scope   AccessScope
	pattern *jsregexp.RegExp // of a scope with a regular expression
	rows    []*AccessRecord
	order   float64 // smallest sort order
	id      int64   // smallest record id
}

// NewAccessResolver prepares records, which should be those of one user and its
// groups. They must not be modified afterwards. The error is that of a bad
// pattern.
func NewAccessResolver(records []*AccessRecord) (*AccessResolver, error) {
	r := &AccessResolver{records: records, buckets: map[AccessScope]*bucket{}, models: map[string][]*bucket{}}
	for _, record := range records {
		b := r.buckets[record.Scope]
		if b == nil {
			b = &bucket{scope: record.Scope, order: record.SortOrder, id: record.ID}
			switch record.Scope.Kind {
			case UpstreamModelScope:
				var err error
				if b.pattern, err = compile(record.Scope.Model); err != nil {
					return nil, err
				}
				upstream := record.Scope.UpstreamID
				if r.models[upstream] == nil {
					r.modelUpstreams = append(r.modelUpstreams, upstream)
				}
				r.models[upstream] = append(r.models[upstream], b)
			case UpstreamScope:
				r.upstreams = append(r.upstreams, record.Scope.UpstreamID)
			}
			r.buckets[record.Scope] = b
		}
		b.rows = append(b.rows, record)
		b.order, b.id = min(b.order, record.SortOrder), min(b.id, record.ID)
	}
	for _, buckets := range r.models {
		slices.SortStableFunc(buckets, func(a, b *bucket) int {
			if a.order < b.order {
				return -1
			}
			if a.order > b.order {
				return 1
			}
			return cmp.Compare(a.id, b.id)
		})
	}
	return r, nil
}

func precedenceDepth(scope AccessScope) int {
	if scope.Kind == UserScope {
		return 3
	}
	return scope.Depth()
}

func isSelfUserScope(scope AccessScope, subjectUserID *int64) bool {
	return scope.Kind == UserScope && subjectUserID != nil && scope.UserID == *subjectUserID
}

func (b *bucket) matches(ctx context.Context, target AccessScope) (bool, error) {
	if b.pattern == nil || target.Model.Kind != ExactPattern {
		return b.scope == target, nil
	}
	return b.pattern.Test(ctx, target.Model.Value)
}

// candidates returns the records about target, those with precedence first.
func (r *AccessResolver) candidates(ctx context.Context, target AccessScope, evaluation AccessEvaluation) ([]*bucket, error) {
	if target.Kind != UpstreamModelScope {
		return r.unconditional(target, evaluation), nil
	}
	var found []*bucket
	for _, b := range r.models[target.UpstreamID] {
		matched, err := b.matches(ctx, target)
		if err != nil {
			return nil, err
		}
		if matched {
			found = append(found, b)
		}
	}
	return append(found, r.unconditional(AccessScope{Kind: UpstreamScope, UpstreamID: target.UpstreamID}, evaluation)...), nil
}

// unconditional is candidates for a target other than a model, for which no
// pattern has to be matched.
func (r *AccessResolver) unconditional(target AccessScope, evaluation AccessEvaluation) []*bucket {
	scopes := []AccessScope{target}
	switch target.Kind {
	case UpstreamScope:
		scopes = append(scopes, AccessScope{Kind: UpstreamsScope})
	case GroupScope:
		scopes = append(scopes, AccessScope{Kind: GroupsScope})
	case UserScope:
		if isSelfUserScope(target, evaluation.SubjectUserID) {
			scopes = append(scopes, AccessScope{Kind: SelfScope})
		}
		groups := slices.Clone(evaluation.TargetGroups)
		slices.Sort(groups)
		for _, group := range slices.Compact(groups) {
			scopes = append(scopes, AccessScope{Kind: GroupScope, GroupID: group})
		}
		scopes = append(scopes, AccessScope{Kind: UsersScope})
		slices.SortStableFunc(scopes, func(a, b AccessScope) int { return precedenceDepth(b) - precedenceDepth(a) })
	}
	var found []*bucket
	for _, scope := range scopes {
		if b := r.buckets[scope]; b != nil {
			found = append(found, b)
		}
	}
	return found
}

// applies reports whether a record sets a permission for target.
func applies(record *AccessRecord, target AccessScope, permission Permission, targetGroups []int64) bool {
	if record.Values.Field(permission) == jsonx.Undefined {
		return false
	}
	return target.Kind != UserScope || record.Scope.Kind != GroupScope ||
		GroupRuleAppliesToMembers(permission) && len(targetGroups) > 0
}

func (b *bucket) eligibleRows(target AccessScope, permission Permission, targetGroups []int64) []*AccessRecord {
	return slices.DeleteFunc(slices.Clone(b.rows), func(r *AccessRecord) bool { return !applies(r, target, permission, targetGroups) })
}

// valueRank orders the values of a permission.
func valueRank(value jsonx.Value) int {
	if level, ok := value.(string); ok {
		return UpstreamEditLevelRank(level)
	}
	if value == true {
		return 1
	}
	return 0
}

// selection holds the records that count for a permission and the one of them
// whose value applies.
type selection struct {
	retained       []*AccessRecord
	representative *AccessRecord
}

// selectRepresentative prefers records of users to those of groups, and then
// higher values.
func selectRepresentative(rows []*AccessRecord, permission Permission) selection {
	personal := slices.DeleteFunc(slices.Clone(rows), func(r *AccessRecord) bool { return r.Principal.Kind != UserPrincipal })
	if len(personal) > 0 {
		rows = personal
	}
	best := rows[0]
	for _, r := range rows[1:] {
		if valueRank(r.Values.Field(permission)) > valueRank(best.Values.Field(permission)) {
			best = r
		}
	}
	return selection{rows, best}
}

// winningSelection returns nil if no record sets the permission.
func winningSelection(buckets []*bucket, target AccessScope, permission Permission, targetGroups []int64) *selection {
	for _, b := range buckets {
		if rows := b.eligibleRows(target, permission, targetGroups); len(rows) > 0 {
			return new(selectRepresentative(rows, permission))
		}
	}
	return nil
}

// Resolve returns the access to target. The error is that of ctx or of matching
// a pattern.
func (r *AccessResolver) Resolve(ctx context.Context, target AccessScope, evaluation AccessEvaluation) (AccessResolution, error) {
	buckets, err := r.candidates(ctx, target, evaluation)
	if err != nil {
		return AccessResolution{}, err
	}
	return resolveBuckets(r.records, buckets, target, evaluation.TargetGroups), nil
}

func resolveBuckets(records []*AccessRecord, buckets []*bucket, target AccessScope, targetGroups []int64) AccessResolution {
	indices := make(map[int64]int)
	for _, b := range buckets {
		for _, record := range b.rows {
			indices[record.ID] = -1
		}
	}
	resolution := AccessResolution{Values: jsonx.NewObject()}
	for _, record := range records {
		i, matched := indices[record.ID]
		if !matched {
			continue
		}
		resolution.Records = append(resolution.Records, record)
		if i < 0 {
			indices[record.ID] = len(resolution.Decisions)
			resolution.Decisions = append(resolution.Decisions, RecordDecisions{RecordID: record.ID})
		}
	}
	for _, permission := range target.Permissions() {
		winner := winningSelection(buckets, target, permission, targetGroups)
		if winner == nil {
			if permission == UpstreamEdit {
				resolution.Values.Set(permission, EditOff)
			} else {
				resolution.Values.Set(permission, false)
			}
			continue
		}
		resolution.Values.Set(permission, winner.representative.Values.Field(permission))
		for _, r := range resolution.Records {
			i := indices[r.ID]
			if !applies(r, target, permission, targetGroups) {
				continue
			}
			permissions := resolution.Decisions[i].Permissions
			if len(permissions) > 0 && permissions[len(permissions)-1].Permission == permission {
				continue
			}
			decision := PermissionDecision{Permission: permission}
			if !slices.ContainsFunc(winner.retained, func(w *AccessRecord) bool { return w.ID == r.ID }) {
				decision.OverriddenBy = winner.representative
			}
			resolution.Decisions[i].Permissions = append(permissions, decision)
		}
	}
	return resolution
}

// Satisfies reports whether the access to target meets a requirement.
func (r *AccessResolver) Satisfies(ctx context.Context, target AccessScope, requirement AccessRequirement, evaluation AccessEvaluation) (bool, error) {
	buckets, err := r.candidates(ctx, target, evaluation)
	if err != nil {
		return false, err
	}
	return satisfied(buckets, target, requirement, evaluation.TargetGroups), nil
}

func satisfied(buckets []*bucket, target AccessScope, requirement AccessRequirement, targetGroups []int64) bool {
	winner := winningSelection(buckets, target, requirement.Permission, targetGroups)
	return winner != nil && AccessValueSatisfied(winner.representative.Values.Field(requirement.Permission), requirement)
}

// ModelUsePlan tells for which upstreams the use of a model has to be checked.
type ModelUsePlan struct {
	// GlobalAllowed is set if models can be used unless a record forbids it.
	GlobalAllowed bool
	// UpstreamsWithModelRules lists the upstreams with records about models, and
	// UpstreamsWithModelGrants those where one of them allows something.
	UpstreamsWithModelRules  []string
	UpstreamsWithModelGrants []string
	// CandidateUpstreamIDs lists the upstreams that may have models to use, if
	// not GlobalAllowed.
	CandidateUpstreamIDs []string
	// DeniedUpstreamIDs lists the upstreams without any, if GlobalAllowed.
	DeniedUpstreamIDs []string
}

// PlanModelUse prepares checks of [ModelUse] for many models. The lists are upper
// bounds, as they do not consider which records have precedence.
func (r *AccessResolver) PlanModelUse(evaluation AccessEvaluation) ModelUsePlan {
	allowed := func(target AccessScope) bool {
		return satisfied(r.unconditional(target, evaluation), target, AccessRequirement{Permission: ModelUse}, evaluation.TargetGroups)
	}
	plan := ModelUsePlan{GlobalAllowed: allowed(AccessScope{Kind: UpstreamsScope})}
	for _, upstream := range r.modelUpstreams {
		sets, grants := false, false
		for _, b := range r.models[upstream] {
			for _, row := range b.rows {
				value := row.Values.Field(ModelUse)
				sets, grants = sets || value != jsonx.Undefined, grants || value == true
			}
		}
		if sets {
			plan.UpstreamsWithModelRules = append(plan.UpstreamsWithModelRules, upstream)
		}
		if grants {
			plan.UpstreamsWithModelGrants = append(plan.UpstreamsWithModelGrants, upstream)
		}
	}
	for _, upstream := range r.upstreams {
		ok := allowed(AccessScope{Kind: UpstreamScope, UpstreamID: upstream})
		if ok && !plan.GlobalAllowed {
			plan.CandidateUpstreamIDs = append(plan.CandidateUpstreamIDs, upstream)
		}
		if !ok && plan.GlobalAllowed && !slices.Contains(plan.UpstreamsWithModelGrants, upstream) {
			plan.DeniedUpstreamIDs = append(plan.DeniedUpstreamIDs, upstream)
		}
	}
	if !plan.GlobalAllowed {
		for _, upstream := range plan.UpstreamsWithModelGrants {
			if !slices.Contains(plan.CandidateUpstreamIDs, upstream) {
				plan.CandidateUpstreamIDs = append(plan.CandidateUpstreamIDs, upstream)
			}
		}
	}
	return plan
}

// ResolveAssignments is [AccessResolver.Resolve] for a single target.
func ResolveAssignments(ctx context.Context, records []*AccessRecord, target AccessScope, evaluation AccessEvaluation) (AccessResolution, error) {
	resolver, err := NewAccessResolver(records)
	if err != nil {
		return AccessResolution{}, err
	}
	return resolver.Resolve(ctx, target, evaluation)
}

// ResolveEffectiveAssignments is [ResolveAssignments] with what holds regardless
// of records: administrators may do everything, and users see their own
// statistics.
func ResolveEffectiveAssignments(ctx context.Context, records []*AccessRecord, target AccessScope, evaluation AccessEvaluation, isAdmin bool) (AccessResolution, error) {
	resolution, err := ResolveAssignments(ctx, records, target, evaluation)
	switch {
	case err != nil:
		return AccessResolution{}, err
	case isAdmin:
		resolution.Values, resolution.Decisions = AdministratorAccessValues(target), nil
	case isSelfUserScope(target, evaluation.SubjectUserID):
		resolution.Values.Set(UserViewStats, true)
		for i := range resolution.Decisions {
			decisions := &resolution.Decisions[i]
			decisions.Permissions = slices.DeleteFunc(decisions.Permissions, func(d PermissionDecision) bool { return d.Permission == UserViewStats })
		}
	}
	return resolution, nil
}
