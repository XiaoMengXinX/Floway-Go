package access

import (
	"context"
	"net/http"
	"slices"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const (
	groupNameTaken = "That group name is already taken (names are case-insensitive)."
	invalidGroup   = "Invalid group ID"
	missingGroup   = "Group not found"
)

func (d Deps) unknownMembersError(ctx context.Context, ids []int64) (string, error) {
	users, err := d.Repo.Users.List(ctx)
	if err != nil {
		return "", err
	}
	known := make(map[int64]bool, len(users))
	for _, u := range users {
		known[u.ID] = true
	}
	return shared.UnknownIDsError(ids, known, "user"), nil
}

func groupWithMembers(group *repo.Group, members []int64) *j.Object {
	obj := shared.GroupObject(group)
	obj.Set("memberIds", shared.IDArray(members))
	return obj
}

func (d Deps) groupWire(w http.ResponseWriter, r *http.Request, status int, group *repo.Group) error {
	members, err := d.Repo.Groups.ListMemberIDs(r.Context(), group.ID)
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, status, groupWithMembers(group, members))
}

func (d Deps) listGroups(w http.ResponseWriter, r *http.Request) error {
	var groups []*repo.Group
	var memberships map[int64][]int64
	err := shared.Parallel(
		func() error { var err error; groups, err = d.Repo.Groups.List(r.Context()); return err },
		func() error { var err error; memberships, err = d.Repo.Groups.ListMemberships(r.Context()); return err },
	)
	if err != nil {
		return err
	}
	result := j.NewArray()
	for _, group := range groups {
		result.Append(groupWithMembers(group, memberships[group.ID]))
	}
	return gwruntime.WriteJSON(w, r, 200, result)
}

func (d Deps) createGroup(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	ctx := r.Context()
	name, _ := body.String("name")
	existing, err := d.Repo.Groups.FindByName(ctx, name)
	if err != nil {
		return err
	}
	if existing != nil {
		return gwruntime.WriteError(w, r, 400, groupNameTaken)
	}
	members := shared.IDs(body, "memberIds")
	msg, err := d.unknownMembersError(ctx, members)
	if err != nil {
		return err
	}
	if msg != "" {
		return gwruntime.WriteError(w, r, 400, msg)
	}
	hue, _ := j.ReadSafeInteger(body.Field("hue"))
	group, err := d.Repo.Groups.Create(ctx, name, hue)
	if err != nil {
		return err
	}
	if err := d.Repo.Groups.ReplaceMembers(ctx, group.ID, members); err != nil {
		return err
	}
	return d.groupWire(w, r, 201, group)
}

func (d Deps) updateGroup(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	ctx := r.Context()
	id := shared.ParseID(r.PathValue("id"))
	if id == 0 {
		return gwruntime.WriteError(w, r, 400, invalidGroup)
	}
	group, err := d.Repo.Groups.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if group == nil {
		return gwruntime.WriteError(w, r, 404, missingGroup)
	}
	if name, set := body.String("name"); set && name != group.Name {
		existing, err := d.Repo.Groups.FindByName(ctx, name)
		if err != nil {
			return err
		}
		if existing != nil && existing.ID != id {
			return gwruntime.WriteError(w, r, 400, groupNameTaken)
		}
		group.Name = name
	}
	if hue, set := j.ReadSafeInteger(body.Field("hue")); set {
		group.Hue = hue
	}
	members := shared.IDs(body, "memberIds")
	if members != nil {
		msg, err := d.unknownMembersError(ctx, members)
		if err != nil {
			return err
		}
		if msg != "" {
			return gwruntime.WriteError(w, r, 400, msg)
		}
	}
	if err := d.Repo.Groups.Save(ctx, group); err != nil {
		return err
	}
	if members != nil {
		if err := d.Repo.Groups.ReplaceMembers(ctx, id, members); err != nil {
			return err
		}
	}
	return d.groupWire(w, r, 200, group)
}

func (d Deps) deleteGroup(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	id := shared.ParseID(r.PathValue("id"))
	if id == 0 {
		return gwruntime.WriteError(w, r, 400, invalidGroup)
	}
	group, err := d.Repo.Groups.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if group == nil {
		return gwruntime.WriteError(w, r, 404, missingGroup)
	}
	settings, err := d.Repo.SingleSignOn.Get(ctx)
	if err != nil {
		return err
	}
	if settings.Enabled && slices.Contains(settings.DefaultGroupIDs, id) {
		return gwruntime.WriteError(w, r, 409, "Users who sign in through single sign-on join this group. Remove it from default groups in Site settings first.")
	}
	if _, err := d.Repo.AccessRecords.DeleteByPrincipal(ctx, ac.AccessPrincipal{Kind: ac.GroupPrincipal, ID: id}); err != nil {
		return err
	}
	if _, err := d.Repo.Groups.SoftDelete(ctx, id); err != nil {
		return err
	}
	return ok(w, r)
}

func (d Deps) setGroupMember(included bool) gwruntime.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		id, userID := shared.ParseID(r.PathValue("id")), shared.ParseID(r.PathValue("userId"))
		if id == 0 || userID == 0 {
			return gwruntime.WriteError(w, r, 400, "Invalid group or user ID")
		}
		group, err := d.Repo.Groups.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if group == nil {
			return gwruntime.WriteError(w, r, 404, missingGroup)
		}
		user, err := d.Repo.Users.GetByID(ctx, userID)
		if err != nil {
			return err
		}
		if user == nil {
			return gwruntime.WriteError(w, r, 404, "User not found")
		}
		if err := d.Repo.Groups.SetMember(ctx, id, userID, included); err != nil {
			return err
		}
		return ok(w, r)
	}
}
