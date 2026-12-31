package catalog

import (
	"context"
	"math/rand/v2"
	"slices"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type CandidateInput struct {
	Subject            Subject
	UpstreamIDs        []string
	RandomizeUpstreams bool
	Model              string
	Kind               shared.ModelKind
	Random             func() float64
}

type ModelCandidate struct {
	Upstream *shared.UpstreamSnapshot
	Model    shared.Model
	Rules    contracts.AliasRules
}

type CandidateResult struct {
	Candidates []ModelCandidate
	SawModel   bool
}

func shuffled[T any](items []T, random func() float64) []T {
	out := slices.Clone(items)
	for i := len(out) - 1; i > 0; i-- {
		j := int(random() * float64(i+1))
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func orderAliasTargets(alias *contracts.ModelAlias, random func() float64) []contracts.AliasTarget {
	if alias.Selection == contracts.RandomTarget {
		return shuffled(alias.Targets, random)
	}
	return alias.Targets
}

func buildTargetCandidates(matches []*repo.ResolvedModel, in CandidateInput, snapshots map[string]*shared.UpstreamSnapshot) []ModelCandidate {
	var ids []string
	byID := map[string][]ModelCandidate{}
	for _, match := range matches {
		model, _ := match.Model.(shared.Model)
		if model.Field("kind") != string(in.Kind) {
			continue
		}
		u := match.Upstream
		// Revision 50 caches may predate the safeguards option.
		if u.Kind == "claude-code" && u.ModelsCache.Revision != nil && *u.ModelsCache.Revision == 50 {
			if opts, ok := model.Object("options"); ok && !opts.Has("anthropicMessagesSafeguards") {
				model = model.ShallowCopy()
				opts = opts.ShallowCopy()
				opts.Set("anthropicMessagesSafeguards", "native")
				model.Set("options", opts)
			}
		}
		if snapshots[u.ID] == nil {
			snapshots[u.ID] = shared.ToUpstreamSnapshot(&u.UpstreamRecord, u.Version)
		}
		if len(matches) == 1 {
			return []ModelCandidate{{Upstream: snapshots[u.ID], Model: model}}
		}
		if byID[u.ID] == nil {
			ids = append(ids, u.ID)
		}
		byID[u.ID] = append(byID[u.ID], ModelCandidate{Upstream: snapshots[u.ID], Model: model})
	}
	if in.RandomizeUpstreams {
		ids = shuffled(ids, in.Random)
	}
	var out []ModelCandidate
	for _, id := range ids {
		out = append(out, byID[id]...)
	}
	return out
}

func (r Reader) EnumerateModelCandidates(ctx context.Context, in CandidateInput) (CandidateResult, error) {
	var result CandidateResult
	if in.UpstreamIDs != nil && len(in.UpstreamIDs) == 0 {
		return result, nil
	}
	if in.Random == nil {
		in.Random = rand.Float64
	}
	var alias *contracts.ModelAlias
	var matches []*repo.ResolvedModel
	var groups []int64
	resolve := func(ids []string) error {
		var err error
		matches, err = r.Models.Resolve(ctx, repo.ModelResolution{ModelIDs: ids, UpstreamIDs: in.UpstreamIDs})
		return err
	}
	lookups := make([]func() error, 0, 3)
	lookups = append(lookups, func() error {
		var err error
		alias, err = r.Aliases.GetByName(ctx, in.Model)
		return err
	}, func() error { return resolve([]string{in.Model}) })
	if !in.Subject.IsAdmin {
		lookups = append(lookups, func() error {
			var err error
			groups, err = r.Groups.ListIDsByUserID(ctx, in.Subject.ID)
			return err
		})
	}
	if err := parallel(lookups...); err != nil || alias == nil && len(matches) == 0 {
		return result, err
	}

	lookups = lookups[:0]
	var targets []contracts.AliasTarget
	if alias != nil {
		targets = orderAliasTargets(alias, in.Random)
		lookups = append(lookups, func() error {
			seen := make(map[string]bool)
			var ids []string
			for _, t := range targets {
				if !seen[t.TargetModelID] {
					seen[t.TargetModelID] = true
					ids = append(ids, t.TargetModelID)
				}
			}
			return resolve(ids)
		})
	}
	var auth *ac.AccessResolver
	if !in.Subject.IsAdmin {
		lookups = append(lookups, func() error {
			var err error
			auth, err = r.loadSubjectAccessResolver(ctx, in.Subject.ID, groups)
			return err
		})
	}
	if err := parallel(lookups...); err != nil {
		return result, err
	}
	byInput := map[string][]*repo.ResolvedModel{}
	for _, m := range matches {
		if auth != nil {
			ok, err := canUse(ctx, auth, m.Upstream.ID, m.MatchedInputID)
			if err != nil {
				return result, err
			}
			if !ok {
				continue
			}
		}
		byInput[m.MatchedInputID] = append(byInput[m.MatchedInputID], m)
	}
	result.SawModel = len(byInput) > 0
	if !result.SawModel {
		return result, nil
	}
	snapshots := map[string]*shared.UpstreamSnapshot{}
	if alias == nil {
		result.Candidates = buildTargetCandidates(byInput[in.Model], in, snapshots)
		return result, nil
	}
	if alias.Kind != in.Kind {
		return result, nil
	}
	seen := make(map[[2]string][]contracts.AliasRules)
	for _, target := range targets {
		for _, c := range buildTargetCandidates(byInput[target.TargetModelID], in, snapshots) {
			key := [2]string{c.Upstream.ID, modelID(c.Model)}
			if slices.ContainsFunc(seen[key], func(rules contracts.AliasRules) bool { return jsonx.Equal(rules, target.Rules) }) {
				continue
			}
			seen[key] = append(seen[key], target.Rules)
			c.Rules = target.Rules
			result.Candidates = append(result.Candidates, c)
		}
	}
	return result, nil
}
