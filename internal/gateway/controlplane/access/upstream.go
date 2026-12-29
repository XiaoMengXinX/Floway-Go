package access

import (
	"context"
	"iter"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
)

type UpstreamAccess struct {
	View     bool
	Edit     string
	position int
}

// UpstreamAccesses supports lookup by ID and enumeration in first-insertion order.
type UpstreamAccesses map[string]UpstreamAccess

func (entries UpstreamAccesses) All() iter.Seq2[string, UpstreamAccess] {
	return func(yield func(string, UpstreamAccess) bool) {
		ids := make([]string, len(entries))
		for id, entry := range entries {
			ids[entry.position] = id
		}
		for _, id := range ids {
			if !yield(id, entries[id]) {
				return
			}
		}
	}
}

func (entries UpstreamAccesses) add(id string, view bool, edit string) {
	if _, exists := entries[id]; !exists {
		entries[id] = UpstreamAccess{View: view, Edit: edit, position: len(entries)}
	}
}

func ResolveUpstreamAccesses(ctx context.Context, db *repo.Repo, subject *repo.User, ids []string) (UpstreamAccesses, error) {
	result := make(UpstreamAccesses, len(ids))
	if subject.IsAdmin {
		for _, id := range ids {
			result.add(id, true, ac.EditFull)
		}
		return result, nil
	}
	checks := make([]ac.AccessCheck, 0, 3*len(ids))
	for _, id := range ids {
		target := ac.AccessScope{Kind: ac.UpstreamScope, UpstreamID: id}
		checks = append(checks,
			ac.AccessCheck{Target: target, Requirement: ac.AccessRequirement{Permission: ac.UpstreamView}},
			ac.AccessCheck{Target: target, Requirement: ac.AccessRequirement{Permission: ac.UpstreamEdit, Level: ac.EditModels}},
			ac.AccessCheck{Target: target, Requirement: ac.AccessRequirement{Permission: ac.UpstreamEdit, Level: ac.EditFull}},
		)
	}
	allowed, err := CheckMany(ctx, db, subject, checks)
	if err != nil {
		return nil, err
	}
	for i, id := range ids {
		edit := ac.EditOff
		if allowed[3*i+2] {
			edit = ac.EditFull
		} else if allowed[3*i+1] {
			edit = ac.EditModels
		}
		result.add(id, allowed[3*i], edit)
	}
	return result, nil
}

func CanViewUpstreams(ctx context.Context, db *repo.Repo, subject *repo.User) (bool, error) {
	if subject.IsAdmin {
		return true, nil
	}
	ids, err := db.Upstreams.ListIDs(ctx)
	if err != nil {
		return false, err
	}
	accesses, err := ResolveUpstreamAccesses(ctx, db, subject, ids)
	if err != nil {
		return false, err
	}
	for _, a := range accesses {
		if a.View || a.Edit != ac.EditOff {
			return true, nil
		}
	}
	return false, nil
}

func ResolveUpstreamEditLevel(ctx context.Context, db *repo.Repo, subject *repo.User, id string) (string, error) {
	accesses, err := ResolveUpstreamAccesses(ctx, db, subject, []string{id})
	if err != nil {
		return "", err
	}
	return accesses[id].Edit, nil
}

func FullUpstreamActionError(ctx context.Context, db *repo.Repo, subject *repo.User, id string) (int, string, error) {
	if id == "" {
		if subject.IsAdmin {
			return 0, "", nil
		}
		return 403, "Creating upstream credentials requires administrator privileges", nil
	}
	var level string
	var meta []*repo.UpstreamMeta
	err := shared.Parallel(
		func() error {
			var err error
			level, err = ResolveUpstreamEditLevel(ctx, db, subject, id)
			return err
		},
		func() error {
			var err error
			meta, err = db.Upstreams.GetMetaByIDs(ctx, []string{id})
			return err
		},
	)
	if err != nil {
		return 0, "", err
	}
	if level != ac.EditFull || len(meta) == 0 {
		return 404, "Upstream not found", nil
	}
	return 0, "", nil
}
