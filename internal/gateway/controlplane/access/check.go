// Package access resolves dashboard permissions and serves group and rule routes.
package access

import (
	"context"
	"fmt"
	"slices"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
)

func assertCompatible(target ac.AccessScope, requirement ac.AccessRequirement) error {
	if !slices.Contains(target.Permissions(), requirement.Permission) {
		return fmt.Errorf("%s is not valid for %s", requirement.Permission, target.Kind)
	}
	return nil
}

func userPrincipals(id int64, groups []int64) []ac.AccessPrincipal {
	principals := make([]ac.AccessPrincipal, 1, len(groups)+1)
	principals[0] = ac.AccessPrincipal{Kind: ac.UserPrincipal, ID: id}
	for _, group := range groups {
		principals = append(principals, ac.AccessPrincipal{Kind: ac.GroupPrincipal, ID: group})
	}
	return principals
}

func resolverFor(ctx context.Context, db *repo.Repo, id int64, groups []int64) (*ac.AccessResolver, error) {
	records, err := db.AccessRecords.ListByPrincipals(ctx, userPrincipals(id, groups))
	if err != nil {
		return nil, err
	}
	return ac.NewAccessResolver(records)
}

func LoadSubjectAccessResolver(ctx context.Context, db *repo.Repo, subject *repo.User) (*ac.AccessResolver, error) {
	groups, err := db.Groups.ListIDsByUserID(ctx, subject.ID)
	if err != nil {
		return nil, err
	}
	return resolverFor(ctx, db, subject.ID, groups)
}

func CheckMany(ctx context.Context, db *repo.Repo, subject *repo.User, checks []ac.AccessCheck) ([]bool, error) {
	results := make([]bool, len(checks))
	var targets []int64
	seen := map[int64]bool{}
	for i, c := range checks {
		if err := assertCompatible(c.Target, c.Requirement); err != nil {
			return nil, err
		}
		results[i] = subject.IsAdmin || (c.Requirement.Permission == ac.UserViewStats && c.Target.Kind == ac.UserScope && c.Target.UserID == subject.ID)
		if c.Target.Kind == ac.UserScope && !seen[c.Target.UserID] {
			seen[c.Target.UserID] = true
			targets = append(targets, c.Target.UserID)
		}
	}
	if !slices.Contains(results, false) {
		return results, nil
	}
	groups, err := db.Groups.ListIDsByUserID(ctx, subject.ID)
	if err != nil {
		return nil, err
	}
	var resolver *ac.AccessResolver
	var targetGroups map[int64][]int64
	err = shared.Parallel(
		func() error {
			var err error
			resolver, err = resolverFor(ctx, db, subject.ID, groups)
			return err
		},
		func() error {
			var err error
			targetGroups, err = db.Groups.ListIDsByUserIDs(ctx, targets)
			return err
		},
	)
	if err != nil {
		return nil, err
	}
	for i, c := range checks {
		if results[i] {
			continue
		}
		eval := ac.AccessEvaluation{SubjectUserID: &subject.ID}
		if c.Target.Kind == ac.UserScope {
			eval.TargetGroups = targetGroups[c.Target.UserID]
		}
		results[i], err = resolver.Satisfies(ctx, c.Target, c.Requirement, eval)
		if err != nil {
			return nil, err
		}
	}
	return results, nil
}
