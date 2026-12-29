// Package accesscontrol decides what users may do. An [AccessRecord] gives a user
// or group permissions within a scope, and an [AccessResolver] finds the records
// that count for a target.
package accesscontrol

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsregexp"
)

// Permission is a kind of access.
type Permission = string

const (
	ModelUse       Permission = "Model.Use"
	UpstreamView   Permission = "Upstream.View"
	UpstreamEdit   Permission = "Upstream.Edit"
	UserViewStats  Permission = "User.ViewStats"
	PermissionView Permission = "Permission.View"
)

// AccessPermissions lists the permissions in order.
var AccessPermissions = []Permission{ModelUse, UpstreamView, UpstreamEdit, UserViewStats, PermissionView}

// Levels of [UpstreamEdit]. Other permissions are booleans.
const (
	EditOff    = "off"
	EditModels = "models"
	EditFull   = "full"
)

// upstreamEditLevels lists the levels by rank.
var upstreamEditLevels = []string{EditOff, EditModels, EditFull}

// UpstreamEditLevelRank returns the rank of a level, or -1 for other text.
func UpstreamEditLevelRank(level string) int { return slices.Index(upstreamEditLevels, level) }

// GroupRuleAppliesToMembers reports whether a permission for a group extends to
// each of its members.
func GroupRuleAppliesToMembers(permission Permission) bool { return permission == UserViewStats }

// PrincipalKind is the kind of whom a record is for.
type PrincipalKind string

const (
	UserPrincipal  PrincipalKind = "user"
	GroupPrincipal PrincipalKind = "group"
)

// AccessPrincipal is a user or group.
type AccessPrincipal struct {
	Kind PrincipalKind
	ID   int64
}

// Object returns the JSON form.
func (p AccessPrincipal) Object() *jsonx.Object {
	return jsonx.NewObject(jsonx.M("kind", string(p.Kind)), jsonx.M("id", jsonx.Int(p.ID)))
}

// Kinds of a [ModelPattern].
const (
	ExactPattern = "exact"
	RegexPattern = "regex"
)

// ModelPattern selects models by id: exactly or by a JavaScript regular
// expression that matches anywhere.
type ModelPattern struct{ Kind, Value string }

// ScopeKind is a kind of [AccessScope].
type ScopeKind string

const (
	SelfScope          ScopeKind = "self" // the user of the record; not a target
	UpstreamsScope     ScopeKind = "upstreams"
	UpstreamScope      ScopeKind = "upstream"
	UpstreamModelScope ScopeKind = "upstreamModel"
	UsersScope         ScopeKind = "users"
	UserScope          ScopeKind = "user"
	GroupsScope        ScopeKind = "groups"
	GroupScope         ScopeKind = "group"
)

// AccessScope is what a record applies to, or a target to be checked. Scopes in
// the plural mean all. Fields that the kind does not use are zero, so that equal
// scopes are ==.
type AccessScope struct {
	Kind       ScopeKind
	UpstreamID string       // of UpstreamScope and UpstreamModelScope
	Model      ModelPattern // of UpstreamModelScope
	UserID     int64        // of UserScope
	GroupID    int64        // of GroupScope
}

// ScopeOf converts the JSON form, a value of [AccessScopeSchema]. Members that
// the kind does not have are dropped.
func ScopeOf(object *jsonx.Object) AccessScope {
	kind, _ := object.String("kind")
	scope := AccessScope{Kind: ScopeKind(kind)}
	switch scope.Kind {
	case UpstreamModelScope:
		model, _ := object.Object("model")
		scope.Model.Kind, _ = model.String("kind")
		scope.Model.Value, _ = model.String("value")
		fallthrough
	case UpstreamScope:
		scope.UpstreamID, _ = object.String("upstreamId")
	case UserScope:
		scope.UserID = integer(object, "userId")
	case GroupScope:
		scope.GroupID = integer(object, "groupId")
	}
	return scope
}

func integer(object *jsonx.Object, key string) int64 {
	number, _ := object.Number(key)
	return int64(number.Float64())
}

// Object returns the canonical JSON form.
func (s AccessScope) Object() *jsonx.Object {
	object := jsonx.NewObject(jsonx.M("kind", string(s.Kind)))
	switch s.Kind {
	case UpstreamScope:
		object.Set("upstreamId", s.UpstreamID)
	case UpstreamModelScope:
		object.Set("upstreamId", s.UpstreamID)
		object.Set("model", jsonx.NewObject(jsonx.M("kind", s.Model.Kind), jsonx.M("value", s.Model.Value)))
	case UserScope:
		object.Set("userId", jsonx.Int(s.UserID))
	case GroupScope:
		object.Set("groupId", jsonx.Int(s.GroupID))
	}
	return object
}

// Key returns a text that identifies the scope.
func (s AccessScope) Key() string {
	key := jsonx.NewArray(string(s.Kind))
	switch s.Kind {
	case UpstreamScope:
		key.Append(s.UpstreamID)
	case UpstreamModelScope:
		key.Append(s.UpstreamID, s.Model.Kind, s.Model.Value)
	case UserScope:
		key.Append(jsonx.Int(s.UserID))
	case GroupScope:
		key.Append(jsonx.Int(s.GroupID))
	default:
		return string(s.Kind)
	}
	encoded, _ := jsonx.Encode(key) // strings and integers always encode
	return string(encoded)
}

// Depth returns how specific the scope is, from 1 to 4.
func (s AccessScope) Depth() int {
	switch s.Kind {
	case SelfScope:
		return 4
	case UpstreamModelScope:
		return 3
	case UpstreamScope, UserScope, GroupScope:
		return 2
	}
	return 1
}

// OrderGroup names the scopes that share a sort order with this one.
func (s AccessScope) OrderGroup() string {
	switch s.Kind {
	case UpstreamsScope, UpstreamScope:
		return "upstream"
	case UpstreamModelScope:
		return "upstream:" + s.UpstreamID
	case UsersScope, UserScope:
		return "user"
	case GroupsScope, GroupScope:
		return "group"
	}
	return string(s.Kind)
}

// Permissions lists the permissions that exist in the scope.
func (s AccessScope) Permissions() []Permission {
	switch s.Kind {
	case UpstreamsScope, UpstreamScope:
		return []Permission{ModelUse, UpstreamView, UpstreamEdit}
	case UpstreamModelScope:
		return []Permission{ModelUse}
	case UsersScope, UserScope, GroupScope:
		return []Permission{UserViewStats, PermissionView}
	}
	return []Permission{PermissionView}
}

// AccessValues maps permissions to true, false or a level of [UpstreamEdit].
type AccessValues = *jsonx.Object

// AdministratorAccessValues returns full access to the scope.
func AdministratorAccessValues(scope AccessScope) AccessValues {
	values := jsonx.NewObject()
	for _, permission := range scope.Permissions() {
		if permission == UpstreamEdit {
			values.Set(permission, EditFull)
		} else {
			values.Set(permission, true)
		}
	}
	return values
}

// AccessRequirement is the access that an action needs.
type AccessRequirement struct {
	Permission Permission
	Level      string // EditModels or EditFull, for UpstreamEdit
}

// AccessCheck is a requirement for a target: an upstream, a model of one, a user
// or a group.
type AccessCheck struct {
	Target      AccessScope
	Requirement AccessRequirement
}

// AccessValueSatisfied reports whether value, jsonx.Undefined if not set, meets
// a requirement.
func AccessValueSatisfied(value jsonx.Value, requirement AccessRequirement) bool {
	if requirement.Permission == UpstreamEdit {
		level, ok := value.(string)
		return ok && UpstreamEditLevelRank(level) >= UpstreamEditLevelRank(requirement.Level)
	}
	return value == true
}

// AccessRecordInput is a record without what storage adds.
type AccessRecordInput struct {
	Principal AccessPrincipal
	Scope     AccessScope
	SortOrder float64 // lower ones come first among the models of an upstream
	Values    AccessValues
}

// RecordInputOf converts the JSON form, a value of [AccessRecordInputSchema].
func RecordInputOf(object *jsonx.Object) AccessRecordInput {
	principal, _ := object.Object("principal")
	kind, _ := principal.String("kind")
	scope, _ := object.Object("scope")
	sortOrder, _ := object.Number("sortOrder")
	values, _ := object.Object("values")
	return AccessRecordInput{
		Principal: AccessPrincipal{PrincipalKind(kind), integer(principal, "id")},
		Scope:     ScopeOf(scope),
		SortOrder: sortOrder.Float64(),
		Values:    values,
	}
}

// AccessRecord is a stored record.
type AccessRecord struct {
	ID int64
	AccessRecordInput
	CreatedAt string
	UpdatedAt string
}

// Object returns the JSON form.
func (r *AccessRecord) Object() *jsonx.Object {
	return jsonx.NewObject(
		jsonx.M("id", jsonx.Int(r.ID)),
		jsonx.M("principal", r.Principal.Object()),
		jsonx.M("scope", r.Scope.Object()),
		jsonx.M("values", r.Values),
		jsonx.M("sortOrder", jsonx.Float(r.SortOrder)),
		jsonx.M("createdAt", r.CreatedAt),
		jsonx.M("updatedAt", r.UpdatedAt),
	)
}

// AccessRecordConflictError reports a record that contradicts another one.
type AccessRecordConflictError struct{ Message string }

func (e *AccessRecordConflictError) Error() string { return e.Message }

// ErrorName returns "AccessRecordConflictError".
func (e *AccessRecordConflictError) ErrorName() string { return "AccessRecordConflictError" }

// SameModelOrderBoundary reports whether two records order models of the same
// upstream for the same principal.
func SameModelOrderBoundary(left, right AccessRecordInput) bool {
	return left.Scope.Kind == UpstreamModelScope && right.Scope.Kind == UpstreamModelScope &&
		left.Scope.UpstreamID == right.Scope.UpstreamID && left.Principal == right.Principal
}

// ValidateAccessRecordInput checks what the types do not guarantee. The error
// for a bad pattern is a [*jsregexp.SyntaxError].
func ValidateAccessRecordInput(input AccessRecordInput) error {
	if !(input.SortOrder >= 0) || input.SortOrder != math.Trunc(input.SortOrder) || math.IsInf(input.SortOrder, 0) {
		return errors.New("Access record sortOrder must be a nonnegative integer")
	}
	if input.Values.Len() == 0 {
		return errors.New("Access record must set at least one permission")
	}
	for permission, value := range input.Values.All() {
		if !slices.Contains(input.Scope.Permissions(), permission) {
			return fmt.Errorf("%s is not valid for %s", permission, input.Scope.Kind)
		}
		if permission == UpstreamEdit {
			if level, _ := value.(string); UpstreamEditLevelRank(level) < 0 {
				return errors.New("Upstream.Edit must be off, models, or full")
			}
		} else if _, ok := value.(bool); !ok {
			return fmt.Errorf("%s must be a boolean", permission)
		}
	}
	if input.Scope.Kind == UpstreamModelScope {
		if input.Scope.Model.Value == "" {
			return errors.New("Model pattern must not be empty")
		}
		if _, err := compile(input.Scope.Model); err != nil {
			return err
		}
	}
	return nil
}

// compile returns nil for an exact pattern.
func compile(pattern ModelPattern) (*jsregexp.RegExp, error) {
	if pattern.Kind != RegexPattern {
		return nil, nil
	}
	return jsregexp.Compile(pattern.Value, "")
}
