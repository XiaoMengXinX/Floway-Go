package access

import (
	"context"
	"net/http"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type snapshot struct {
	view    *PermissionViewContext
	records []*ac.AccessRecord
	admin   bool
}

func (d Deps) loadPermissionSnapshot(ctx context.Context) (*snapshot, error) {
	user, err := gwruntime.UserFromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := LoadPermissionViewContext(ctx, d.Repo, user)
	if err != nil || !HasPermissionViewTarget(view) {
		return nil, err
	}
	records, err := d.Repo.AccessRecords.ListByPrincipals(ctx, PermissionViewVisiblePrincipals(view))
	if err != nil {
		return nil, err
	}
	return &snapshot{view, records, user.IsAdmin}, nil
}

func (s *snapshot) projectPermissionDirectory(prefs shared.Preferences) *j.Object {
	principalUsers, principalGroups := map[int64]bool{}, map[int64]bool{}
	for _, id := range s.view.UserIDs {
		principalUsers[id] = true
	}
	for _, id := range s.view.GroupIDs {
		principalGroups[id] = true
	}
	scopeUsers, scopeGroups := map[int64]bool{}, map[int64]bool{}
	for _, r := range s.records {
		switch r.Scope.Kind {
		case ac.UserScope:
			scopeUsers[r.Scope.UserID] = true
		case ac.GroupScope:
			scopeGroups[r.Scope.GroupID] = true
		}
	}
	dir := s.view.Directory
	memberIDs, groupIDs := map[int64][]int64{}, map[int64][]int64{}
	for _, m := range dir.Memberships {
		if s.admin || (principalUsers[m.UserID] && (principalGroups[m.GroupID] || scopeGroups[m.GroupID])) {
			memberIDs[m.GroupID] = append(memberIDs[m.GroupID], m.UserID)
			groupIDs[m.UserID] = append(groupIDs[m.UserID], m.GroupID)
		}
	}
	users, groups, userIDs, groupPrincipals := j.NewArray(), j.NewArray(), j.NewArray(), j.NewArray()
	for _, user := range dir.Users {
		if principalUsers[user.ID] {
			userIDs.Append(j.Int(user.ID))
		}
		if s.admin || principalUsers[user.ID] || scopeUsers[user.ID] {
			users.Append(shared.UserToAdminWire(user, shared.IDArray(groupIDs[user.ID]), prefs.For(user.ID)))
		}
	}
	for _, group := range dir.Groups {
		if principalGroups[group.ID] {
			groupPrincipals.Append(j.Int(group.ID))
		}
		if s.admin || principalGroups[group.ID] || scopeGroups[group.ID] {
			groups.Append(groupWithMembers(group, memberIDs[group.ID]))
		}
	}
	return j.NewObject(j.M("users", users), j.M("groups", groups), j.M("principalUserIds", userIDs), j.M("principalGroupIds", groupPrincipals))
}

func (s *snapshot) permissionUpstreamOptions(ctx context.Context, db *repo.Repo) (*j.Array, error) {
	all := s.admin
	selected := map[string]bool{}
	for _, r := range s.records {
		switch r.Scope.Kind {
		case ac.UpstreamsScope:
			all = true
		case ac.UpstreamScope, ac.UpstreamModelScope:
			selected[r.Scope.UpstreamID] = true
		}
	}
	meta, err := db.Upstreams.ListMeta(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(meta))
	for _, u := range meta {
		if all || selected[u.ID] {
			ids = append(ids, u.ID)
		}
	}
	counts, err := db.UpstreamModels.CountActiveByUpstream(ctx, ids)
	if err != nil {
		return nil, err
	}
	result := j.NewArray()
	for _, u := range meta {
		if !all && !selected[u.ID] {
			continue
		}
		var count j.Value
		if n := counts[u.ID]; n != nil {
			count = j.Int(*n)
		}
		result.Append(j.NewObject(j.M("id", u.ID), j.M("name", u.Name), j.M("kind", u.Kind), j.M("enabled", u.Enabled), j.M("hue", j.Float(u.Hue)), j.M("modelCount", count)))
	}
	return result, nil
}

const permissionRequired = "Permission view access required"

func (d Deps) listAccessRecords(w http.ResponseWriter, r *http.Request) error {
	s, err := d.loadPermissionSnapshot(r.Context())
	if err != nil {
		return err
	}
	if s == nil {
		return gwruntime.WriteError(w, r, 403, permissionRequired)
	}
	return gwruntime.WriteJSON(w, r, 200, recordsWire(s.records))
}

func (d Deps) getPermissionsData(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	s, err := d.loadPermissionSnapshot(ctx)
	if err != nil {
		return err
	}
	if s == nil {
		return gwruntime.WriteError(w, r, 403, permissionRequired)
	}
	upstreams, err := s.permissionUpstreamOptions(ctx, d.Repo)
	if err != nil {
		return err
	}
	prefs, err := shared.LoadPreferences(ctx, d.Repo)
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("records", recordsWire(s.records)), j.M("directory", s.projectPermissionDirectory(prefs)), j.M("upstreams", upstreams)))
}
