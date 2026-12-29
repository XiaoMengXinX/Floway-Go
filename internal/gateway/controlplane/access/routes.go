package access

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/schemas"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type Deps struct{ Repo *repo.Repo }

func Register(m *routing.Mux, d Deps) {
	m.Auth("GET", "/api/permissions", d.getPermissionsData)
	m.Auth("GET", "/api/access-records", d.listAccessRecords)
	m.Auth("POST", "/api/access-resolve", routing.JSON(schemas.ResolveAccessBody, d.resolveAccess))
	m.Admin("GET", "/api/groups", d.listGroups)
	m.Admin("POST", "/api/groups", routing.JSON(schemas.CreateGroupBody, d.createGroup))
	m.Admin("PATCH", "/api/groups/:id", routing.JSON(schemas.UpdateGroupBody, d.updateGroup))
	m.Admin("DELETE", "/api/groups/:id", d.deleteGroup)
	m.Admin("POST", "/api/access-records", routing.JSON(schemas.AccessRecordBody, d.createAccessRecord))
	m.Admin("POST", "/api/access-records/reorder", routing.JSON(schemas.ReorderAccessRecordsBody, d.reorderAccessRecords))
	m.Admin("PUT", "/api/access-records/:id", routing.JSON(schemas.AccessRecordBody, d.updateAccessRecord))
	m.Admin("DELETE", "/api/access-records/:id", d.deleteAccessRecord)
	m.Admin("PUT", "/api/groups/:id/members/:userId", d.setGroupMember(true))
	m.Admin("DELETE", "/api/groups/:id/members/:userId", d.setGroupMember(false))
}

func ok(w http.ResponseWriter, r *http.Request) error {
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("ok", true)))
}

// Dashboard records place sortOrder before values, also in an overridden decision.
func recordWire(record *ac.AccessRecord) *j.Object {
	return j.NewObject(j.M("id", j.Int(record.ID)), j.M("principal", record.Principal.Object()), j.M("scope", record.Scope.Object()), j.M("sortOrder", j.Float(record.SortOrder)), j.M("values", record.Values), j.M("createdAt", record.CreatedAt), j.M("updatedAt", record.UpdatedAt))
}

func recordsWire(records []*ac.AccessRecord) *j.Array {
	result := j.NewArray()
	for _, record := range records {
		result.Append(recordWire(record))
	}
	return result
}

func resolutionWire(result ac.AccessResolution) *j.Object {
	decisions := j.NewArray()
	for _, d := range result.Decisions {
		perms := j.NewObject()
		for _, p := range d.Permissions {
			if p.OverriddenBy == nil {
				perms.Set(p.Permission, j.NewObject(j.M("kind", "effective")))
			} else {
				perms.Set(p.Permission, j.NewObject(j.M("kind", "overridden"), j.M("by", recordWire(p.OverriddenBy))))
			}
		}
		decisions.Append(j.NewObject(j.M("recordId", j.Int(d.RecordID)), j.M("permissions", perms)))
	}
	return j.NewObject(j.M("values", result.Values), j.M("records", recordsWire(result.Records)), j.M("decisions", decisions))
}

func (d Deps) principal(ctx context.Context, p ac.AccessPrincipal) (exists, admin bool, err error) {
	if p.Kind == ac.UserPrincipal {
		user, err := d.Repo.Users.GetByID(ctx, p.ID)
		return user != nil, user != nil && user.IsAdmin, err
	}
	group, err := d.Repo.Groups.GetByID(ctx, p.ID)
	return group != nil, false, err
}

func (d Deps) principalError(ctx context.Context, p ac.AccessPrincipal) (string, error) {
	exists, _, err := d.principal(ctx, p)
	if err != nil || exists {
		return "", err
	}
	return fmt.Sprintf("Unknown %s principal %d", p.Kind, p.ID), nil
}

const (
	invalidRule = "Invalid permission rule ID"
	missingRule = "Permission rule not found"
)

func (d Deps) createAccessRecord(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	return d.writeAccessRecord(w, r, 0, ac.RecordInputOf(body))
}

func (d Deps) updateAccessRecord(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	id := shared.ParseID(r.PathValue("id"))
	if id == 0 {
		return gwruntime.WriteError(w, r, 400, invalidRule)
	}
	return d.writeAccessRecord(w, r, id, ac.RecordInputOf(body))
}

func (d Deps) writeAccessRecord(w http.ResponseWriter, r *http.Request, id int64, input ac.AccessRecordInput) error {
	ctx := r.Context()
	msg, err := d.principalError(ctx, input.Principal)
	if err != nil {
		return err
	}
	if msg != "" {
		return gwruntime.WriteError(w, r, 400, msg)
	}
	var record *ac.AccessRecord
	status := 200
	if id == 0 {
		status = 201
		record, err = d.Repo.AccessRecords.Save(ctx, input)
	} else {
		record, err = d.Repo.AccessRecords.Replace(ctx, id, input)
	}
	var conflict *ac.AccessRecordConflictError
	if errors.As(err, &conflict) {
		return gwruntime.WriteError(w, r, 409, conflict.Error())
	}
	if err != nil {
		return err
	}
	if record == nil {
		return gwruntime.WriteError(w, r, 404, missingRule)
	}
	return gwruntime.WriteJSON(w, r, status, recordWire(record))
}

func (d Deps) deleteAccessRecord(w http.ResponseWriter, r *http.Request) error {
	id := shared.ParseID(r.PathValue("id"))
	if id == 0 {
		return gwruntime.WriteError(w, r, 400, invalidRule)
	}
	deleted, err := d.Repo.AccessRecords.Delete(r.Context(), id)
	if err != nil {
		return err
	}
	if !deleted {
		return gwruntime.WriteError(w, r, 404, missingRule)
	}
	return ok(w, r)
}

func (d Deps) reorderAccessRecords(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	ctx := r.Context()
	expected := shared.IDs(body, "expectedIds")
	first, err := d.Repo.AccessRecords.GetByID(ctx, expected[0])
	if err != nil {
		return err
	}
	if first == nil || first.Scope.Kind != ac.UpstreamModelScope {
		return gwruntime.WriteError(w, r, 409, "Only model-level rules within the same upstream can be reordered.")
	}
	records, err := d.Repo.AccessRecords.ReorderModel(ctx, first.Scope.UpstreamID, expected, shared.IDs(body, "ids"))
	if err != nil {
		return err
	}
	if records == nil {
		return gwruntime.WriteError(w, r, 409, "Rules changed since last load. Refresh and try reordering again.")
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("records", recordsWire(records))))
}

func (d Deps) resolveAccess(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	ctx := r.Context()
	user, err := gwruntime.UserFromContext(ctx)
	if err != nil {
		return err
	}
	input := ac.RecordInputOf(body)
	p := input.Principal
	allowed, err := CanViewPrincipal(ctx, d.Repo, user, p)
	if err != nil {
		return err
	}
	if !allowed {
		return gwruntime.WriteError(w, r, 404, "Principal not found")
	}
	exists, admin, err := d.principal(ctx, p)
	if err != nil {
		return err
	}
	if !exists {
		return gwruntime.WriteError(w, r, 404, string(p.Kind)+" not found")
	}
	principals := []ac.AccessPrincipal{p}
	var eval ac.AccessEvaluation
	if p.Kind == ac.UserPrincipal {
		groups, err := d.Repo.Groups.ListIDsByUserID(ctx, p.ID)
		if err != nil {
			return err
		}
		principals = userPrincipals(p.ID, groups)
		eval.SubjectUserID = &p.ID
		if input.Scope.Kind == ac.UserScope && input.Scope.UserID == p.ID {
			eval.TargetGroups = groups
		}
	}
	records, err := d.Repo.AccessRecords.ListByPrincipals(ctx, principals)
	if err != nil {
		return err
	}
	if excluded, set := j.ReadSafeInteger(body.Field("excludeRecordId")); set {
		records = slices.DeleteFunc(records, func(r *ac.AccessRecord) bool { return r.ID == excluded })
	}
	result, err := ac.ResolveEffectiveAssignments(ctx, records, input.Scope, eval, admin)
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, resolutionWire(result))
}
