package catalog

import (
	"context"
	"slices"
	"sync"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type Subject struct {
	ID      int64
	IsAdmin bool
}

// Reader queries current storage on each listing or resolution.
type Reader struct {
	Aliases interface {
		List(context.Context) ([]*contracts.ModelAlias, error)
		GetByName(context.Context, string) (*contracts.ModelAlias, error)
	}
	Models interface {
		ListCatalog(context.Context, repo.CatalogFilter) (*repo.UpstreamCatalog, error)
		Resolve(context.Context, repo.ModelResolution) ([]*repo.ResolvedModel, error)
	}
	Groups interface {
		ListIDsByUserID(context.Context, int64) ([]int64, error)
	}
	AccessRecords interface {
		ListByPrincipals(context.Context, []ac.AccessPrincipal) ([]*ac.AccessRecord, error)
	}
}

func NewReader(r *repo.Repo) Reader {
	return Reader{r.ModelAliases, r.UpstreamModels, r.Groups, r.AccessRecords}
}

type AddressableIDEntry struct {
	ID            string
	Unlisted      bool
	Model         InternalModel
	Upstreams     []CatalogUpstreamMeta
	Contributions []ModelContribution
}

type AddressableSurfaces struct {
	CallerAddressable, GatewayAddressable []AddressableIDEntry
	Aliases                               []*contracts.ModelAlias
}

func ListedRealModels(entries []AddressableIDEntry) []InternalModel {
	var out []InternalModel
	for _, e := range entries {
		if !e.Unlisted {
			out = append(out, e.Model)
		}
	}
	return out
}

func toUpstreamMeta(u *repo.CatalogUpstream) CatalogUpstreamMeta {
	return CatalogUpstreamMeta{u.ID, u.Kind, u.Name, u.Hue}
}

func surfaceUpstreamModel(m shared.Model, name string, form shared.ModelForm, id string) shared.Model {
	if form == shared.Unprefixed {
		return m
	}
	display, ok := m.String("display_name")
	if !ok {
		display = modelID(m)
	}
	copy := m.ShallowCopy()
	copy.Set("id", id)
	copy.Set("display_name", name+": "+display)
	return copy
}

func finalizeCatalogEntries(acc *CatalogAccumulator, listed map[string]bool) []AddressableIDEntry {
	entries := make([]AddressableIDEntry, 0, len(acc.IDs))
	for _, id := range acc.IDs {
		items := acc.ContributionsByID[id]
		entries = append(entries, AddressableIDEntry{id, !listed[id], acc.ByID[id], DistinctUpstreamsFromContributions(items), items})
	}
	return SortByModelID(entries, func(e AddressableIDEntry) string { return e.ID })
}

func catalogFilterForModelUse(ids []string, plan ac.ModelUsePlan) repo.CatalogFilter {
	if ids == nil {
		if plan.GlobalAllowed {
			return repo.CatalogFilter{Exclude: plan.DeniedUpstreamIDs}
		}
		return repo.CatalogFilter{Include: append([]string{}, plan.CandidateUpstreamIDs...)}
	}
	include := make([]string, 0, len(ids))
	for _, id := range ids {
		if plan.GlobalAllowed && !slices.Contains(plan.DeniedUpstreamIDs, id) || !plan.GlobalAllowed && slices.Contains(plan.CandidateUpstreamIDs, id) {
			include = append(include, id)
		}
	}
	return repo.CatalogFilter{Include: include, PreserveIncludeOrder: true}
}

func addSurface(acc *CatalogAccumulator, listed map[string]bool, u CatalogUpstreamMeta, prefix *shared.ModelPrefixConfig, m shared.Model, form shared.ModelForm, id string) {
	if prefix == nil || slices.Contains(prefix.Listed, form) {
		listed[id] = true
	}
	MergeIntoCatalog(acc, u, surfaceUpstreamModel(m, u.Name, form, id), id)
}

func assembleAddressableEntries(ctx context.Context, c *repo.UpstreamCatalog, auth *ac.AccessResolver, plan ac.ModelUsePlan) ([]AddressableIDEntry, error) {
	acc := CreateCatalogAccumulator()
	listed := make(map[string]bool)
	for _, u := range c.Upstreams {
		forms := []shared.ModelForm{shared.Unprefixed}
		if u.ModelPrefix != nil {
			forms = u.ModelPrefix.Addressable
		}
		var checked map[string]bool
		if slices.Contains(plan.UpstreamsWithModelRules, u.ID) {
			checked = make(map[string]bool)
		}
		for _, value := range c.ModelsByUpstream[u.ID] {
			m, _ := value.(shared.Model)
			for _, form := range forms {
				id := modelID(m)
				if form == shared.Prefixed {
					id = u.ModelPrefix.Prefix + id
				}
				if checked != nil {
					allowed, ok := checked[id]
					if !ok {
						var err error
						allowed, err = canUse(ctx, auth, u.ID, id)
						if err != nil {
							return nil, err
						}
						checked[id] = allowed
					}
					if !allowed {
						continue
					}
				}
				addSurface(acc, listed, toUpstreamMeta(u), u.ModelPrefix, m, form, id)
			}
		}
	}
	return finalizeCatalogEntries(acc, listed), nil
}

func assembleResolvedMatches(matches []*repo.ResolvedModel) []AddressableIDEntry {
	acc := CreateCatalogAccumulator()
	listed := make(map[string]bool)
	for _, match := range matches {
		u := match.Upstream
		model, _ := match.Model.(shared.Model)
		addSurface(acc, listed, CatalogUpstreamMeta{u.ID, u.Kind, u.Name, u.Hue}, u.ModelPrefix, model, match.MatchedForm, match.MatchedInputID)
	}
	return finalizeCatalogEntries(acc, listed)
}

func collectVisibleAliasTargetIDs(aliases []*contracts.ModelAlias) []string {
	seen := map[string]bool{"": true}
	var ids []string
	for _, a := range aliases {
		if !a.VisibleInModelsList {
			continue
		}
		for _, t := range a.Targets {
			if !seen[t.TargetModelID] {
				seen[t.TargetModelID] = true
				ids = append(ids, t.TargetModelID)
			}
		}
	}
	return ids
}

func (r Reader) loadSubjectAccessResolver(ctx context.Context, id int64, groups []int64) (*ac.AccessResolver, error) {
	principals := []ac.AccessPrincipal{{Kind: ac.UserPrincipal, ID: id}}
	for _, group := range groups {
		principals = append(principals, ac.AccessPrincipal{Kind: ac.GroupPrincipal, ID: group})
	}
	records, err := r.AccessRecords.ListByPrincipals(ctx, principals)
	if err != nil {
		return nil, err
	}
	return ac.NewAccessResolver(records)
}

func canUse(ctx context.Context, auth *ac.AccessResolver, upstreamID, id string) (bool, error) {
	return auth.Satisfies(ctx, ac.AccessScope{Kind: ac.UpstreamModelScope, UpstreamID: upstreamID, Model: ac.ModelPattern{Kind: ac.ExactPattern, Value: id}}, ac.AccessRequirement{Permission: ac.ModelUse}, ac.AccessEvaluation{})
}

func parallel(tasks ...func() error) error {
	switch len(tasks) {
	case 0:
		return nil
	case 1:
		return tasks[0]()
	}
	results := make(chan error, len(tasks))
	for _, task := range tasks {
		go func() { results <- task() }()
	}
	for range tasks {
		if err := <-results; err != nil {
			return err
		}
	}
	return nil
}

// LoadAddressableSurfaces preserves the distinction between a nil filter (all)
// and an empty filter (none). Only the caller's view is access-controlled.
func (r Reader) LoadAddressableSurfaces(ctx context.Context, subject Subject, ids []string) (AddressableSurfaces, error) {
	var out AddressableSurfaces
	var auth *ac.AccessResolver
	plan := ac.ModelUsePlan{GlobalAllowed: true}
	all := subject.IsAdmin && ids == nil
	aliasesReady := make(chan error, 1)
	filter := sync.OnceValues(func() (repo.CatalogFilter, error) {
		if !subject.IsAdmin && (ids == nil || len(ids) > 0) {
			groups, err := r.Groups.ListIDsByUserID(ctx, subject.ID)
			if err != nil {
				return repo.CatalogFilter{}, err
			}
			auth, err = r.loadSubjectAccessResolver(ctx, subject.ID, groups)
			if err != nil {
				return repo.CatalogFilter{}, err
			}
			plan = auth.PlanModelUse(ac.AccessEvaluation{})
		}
		return catalogFilterForModelUse(ids, plan), nil
	})
	err := parallel(func() error {
		f, err := filter()
		if err != nil || f.Include != nil && len(f.Include) == 0 {
			return err
		}
		if !subject.IsAdmin {
			if err := <-aliasesReady; err != nil {
				return err
			}
		}
		c, err := r.Models.ListCatalog(ctx, f)
		if err != nil {
			return err
		}
		out.CallerAddressable, err = assembleAddressableEntries(ctx, c, auth, plan)
		return err
	}, func() error {
		aliases, err := r.Aliases.List(ctx)
		aliasesReady <- err
		if err != nil {
			return err
		}
		out.Aliases = aliases
		if all {
			return nil
		}
		targets := collectVisibleAliasTargetIDs(aliases)
		if len(targets) == 0 {
			return nil
		}
		f, err := filter()
		if err != nil || f.Include != nil && len(f.Include) == 0 {
			return err
		}
		matches, err := r.Models.Resolve(ctx, repo.ModelResolution{ModelIDs: targets})
		if err != nil {
			return err
		}
		out.GatewayAddressable = assembleResolvedMatches(matches)
		return nil
	})
	if err != nil {
		return AddressableSurfaces{}, err
	}
	if all {
		out.GatewayAddressable = out.CallerAddressable
	}
	return out, nil
}
