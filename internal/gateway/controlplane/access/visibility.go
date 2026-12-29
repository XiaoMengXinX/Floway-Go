package access

import (
	"context"
	"slices"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
)

type PermissionViewContext struct {
	Directory         *repo.UserDirectory
	UserIDs, GroupIDs []int64
}

func LoadPermissionViewContext(ctx context.Context, db *repo.Repo, subject *repo.User) (*PermissionViewContext, error) {
	dir, err := db.ReadUserDirectory(ctx)
	if err != nil {
		return nil, err
	}
	view := &PermissionViewContext{Directory: dir}
	if subject.IsAdmin {
		for _, user := range dir.Users {
			view.UserIDs = append(view.UserIDs, user.ID)
		}
		for _, group := range dir.Groups {
			view.GroupIDs = append(view.GroupIDs, group.ID)
		}
		return view, nil
	}
	var subjectGroups []int64
	for _, m := range dir.Memberships {
		if m.UserID == subject.ID {
			subjectGroups = append(subjectGroups, m.GroupID)
		}
	}
	resolver, err := resolverFor(ctx, db, subject.ID, subjectGroups)
	if err != nil {
		return nil, err
	}
	visible := func(target ac.AccessScope) (bool, error) {
		return resolver.Satisfies(ctx, target, ac.AccessRequirement{Permission: ac.PermissionView}, ac.AccessEvaluation{SubjectUserID: &subject.ID})
	}
	users := map[int64]bool{}
	for _, user := range dir.Users {
		ok, err := visible(ac.AccessScope{Kind: ac.UserScope, UserID: user.ID})
		if err != nil {
			return nil, err
		}
		if ok {
			users[user.ID] = true
			view.UserIDs = append(view.UserIDs, user.ID)
		}
	}
	groups := map[int64]bool{}
	for _, group := range dir.Groups {
		ok, err := visible(ac.AccessScope{Kind: ac.GroupScope, GroupID: group.ID})
		if err != nil {
			return nil, err
		}
		if ok {
			groups[group.ID] = true
			view.GroupIDs = append(view.GroupIDs, group.ID)
		}
	}
	// Directory memberships are grouped by ascending group ID.
	for _, m := range dir.Memberships {
		if users[m.UserID] && !groups[m.GroupID] {
			groups[m.GroupID] = true
			view.GroupIDs = append(view.GroupIDs, m.GroupID)
		}
	}
	return view, nil
}

func HasPermissionViewTarget(view *PermissionViewContext) bool {
	return len(view.UserIDs) > 0 || len(view.GroupIDs) > 0
}

func CanViewPermissions(ctx context.Context, db *repo.Repo, subject *repo.User) (bool, error) {
	if subject.IsAdmin {
		return true, nil
	}
	view, err := LoadPermissionViewContext(ctx, db, subject)
	if err != nil {
		return false, err
	}
	return HasPermissionViewTarget(view), nil
}

func CanViewPrincipal(ctx context.Context, db *repo.Repo, subject *repo.User, p ac.AccessPrincipal) (bool, error) {
	if subject.IsAdmin {
		return true, nil
	}
	view, err := LoadPermissionViewContext(ctx, db, subject)
	if err != nil {
		return false, err
	}
	if p.Kind == ac.UserPrincipal {
		return slices.Contains(view.UserIDs, p.ID), nil
	}
	return slices.Contains(view.GroupIDs, p.ID), nil
}

func PermissionViewVisiblePrincipals(view *PermissionViewContext) []ac.AccessPrincipal {
	result := make([]ac.AccessPrincipal, 0, len(view.UserIDs)+len(view.GroupIDs))
	for _, id := range view.UserIDs {
		result = append(result, ac.AccessPrincipal{Kind: ac.UserPrincipal, ID: id})
	}
	for _, id := range view.GroupIDs {
		result = append(result, ac.AccessPrincipal{Kind: ac.GroupPrincipal, ID: id})
	}
	return result
}
