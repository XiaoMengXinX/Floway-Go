package chatcommon

import (
	"errors"
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type AffinityTarget struct {
	UpstreamID, ModelID string
	Rules               contracts.AliasRules
}

type AffinityIdentity struct {
	AffinityTarget
	Compatibility shared.OpaqueBlobIdentity
}

type DecodedAffinityBlob struct {
	Kind          string
	Value         *string
	Version       int
	Origin        core.OpaqueOrigin
	SyntheticItem bool
	Affinity      AffinityTarget
	Compatibility shared.OpaqueBlobIdentity
}

type AffinityEgressOptions struct {
	Codec interface {
		Wrap(*string, AffinityIdentity, string, AffinityWrapOptions) (string, error)
	}
	Affinity AffinityIdentity
}

func TargetCompatibilityIdentity(upstream *shared.UpstreamSnapshot, model shared.Model) shared.OpaqueBlobIdentity {
	return shared.MaterializeOpaqueBlobIdentity(object(model, "opaqueBlobCompatibilityScope"), upstream.ID, text(model, "upstreamModelId"))
}

func NewAffinityIdentity(upstream *shared.UpstreamSnapshot, model shared.Model, rules contracts.AliasRules) AffinityIdentity {
	return AffinityIdentity{AffinityTarget{upstream.ID, text(model, "id"), rules}, TargetCompatibilityIdentity(upstream, model)}
}

func AffinityIdentityOf(d DecodedAffinityBlob) AffinityIdentity {
	return AffinityIdentity{d.Affinity, d.Compatibility}
}

func ToOpaqueBlobAffinity(d DecodedAffinityBlob) *OpaqueBlobAffinity {
	return &OpaqueBlobAffinity{d.Value, d.SyntheticItem, d.Compatibility}
}

func sameCompatibilityIdentity(a, b shared.OpaqueBlobIdentity) bool {
	return a.Field("upstreamId") == b.Field("upstreamId") && a.Field("key") == b.Field("key")
}

func CandidateSatisfiesAffinityIdentity(c catalog.ModelCandidate, t AffinityIdentity) bool {
	return sameCompatibilityIdentity(TargetCompatibilityIdentity(c.Upstream, c.Model), t.Compatibility)
}

func candidateMatchesPhysicalTarget(c catalog.ModelCandidate, t AffinityTarget) bool {
	return c.Upstream.ID == t.UpstreamID && text(c.Model, "id") == t.ModelID
}

func candidateMatchesExactTarget(c catalog.ModelCandidate, t AffinityTarget) bool {
	return candidateMatchesPhysicalTarget(c, t) && ((c.Rules.Len() == 0 && t.Rules.Len() == 0) || j.Equal(c.Rules, t.Rules))
}

type AffinityProjection struct {
	Kind                              string
	Value                             string
	Preferred, Incompatible, Degrades bool
	RequiredTarget                    AffinityIdentity
}

func ProjectOpaqueBlobForTarget(a *OpaqueBlobAffinity, target shared.OpaqueBlobIdentity) AffinityProjection {
	compatible := sameCompatibilityIdentity(a.Compatibility, target)
	if !compatible || a.OriginalValue == nil {
		return AffinityProjection{Kind: "remove", Incompatible: !compatible}
	}
	return AffinityProjection{Kind: "preserve", Value: *a.OriginalValue}
}

func ProjectOptionalAffinityBlob(d DecodedAffinityBlob, c catalog.ModelCandidate) AffinityProjection {
	if d.Kind == "foreign" {
		return AffinityProjection{Kind: "preserve", Value: *d.Value, Preferred: true}
	}
	compatible := CandidateSatisfiesAffinityIdentity(c, AffinityIdentityOf(d))
	preferred := compatible && candidateMatchesExactTarget(c, d.Affinity)
	if !compatible || d.Value == nil {
		return AffinityProjection{Kind: "remove", Incompatible: !compatible, Degrades: d.Value != nil, Preferred: d.Value == nil || preferred}
	}
	return AffinityProjection{Kind: "preserve", Value: *d.Value, Preferred: preferred}
}

func ProjectRequiredAffinityBlob(d DecodedAffinityBlob, c catalog.ModelCandidate) AffinityProjection {
	if d.Kind == "foreign" {
		return AffinityProjection{Kind: "preserve", Value: *d.Value, Preferred: true}
	}
	target := AffinityIdentityOf(d)
	if !CandidateSatisfiesAffinityIdentity(c, target) {
		return AffinityProjection{Kind: "reject", RequiredTarget: target}
	}
	preferred := candidateMatchesPhysicalTarget(c, d.Affinity)
	if d.Value == nil {
		return AffinityProjection{Kind: "remove", Preferred: preferred}
	}
	return AffinityProjection{Kind: "preserve", Value: *d.Value, Preferred: preferred}
}

func IsIncompatibleAffinityProjection(p AffinityProjection) bool {
	return p.Kind == "remove" && p.Incompatible
}

func IncompatibleReasoningParts[T any](parts []T, projections map[int]AffinityProjection, isReasoning func(T) bool) map[int]bool {
	dropped := map[int]bool{}
	for _, p := range projections {
		if IsIncompatibleAffinityProjection(p) {
			for i, part := range parts {
				if proj, ok := projections[i]; isReasoning(part) && (!ok || IsIncompatibleAffinityProjection(proj)) {
					dropped[i] = true
				}
			}
			break
		}
	}
	return dropped
}

type CandidateAffinityRanking struct {
	Kind      string
	Degrades  bool
	Preferred *bool
}

type AffinityCandidateAnalysis struct {
	RequiredTargets []AffinityIdentity
	evaluate        func(catalog.ModelCandidate) CandidateAffinityRanking
	cache           identityMap[catalog.ModelCandidate, CandidateAffinityRanking]
}

var AcceptAllAffinityAnalysis = &AffinityCandidateAnalysis{}

func DefineAffinityAnalysis(targets []AffinityIdentity, evaluate func(catalog.ModelCandidate) CandidateAffinityRanking) *AffinityCandidateAnalysis {
	a := &AffinityCandidateAnalysis{evaluate: evaluate}
next:
	for _, target := range targets {
		for _, prior := range a.RequiredTargets {
			if sameCompatibilityIdentity(prior.Compatibility, target.Compatibility) {
				continue next
			}
		}
		a.RequiredTargets = append(a.RequiredTargets, target)
	}
	return a
}

func (a *AffinityCandidateAnalysis) EvaluateCandidate(c *catalog.ModelCandidate) (CandidateAffinityRanking, error) {
	if a == AcceptAllAffinityAnalysis {
		return CandidateAffinityRanking{Kind: "accepted", Preferred: new(true)}, nil
	}
	return a.cache.load(c, func() (CandidateAffinityRanking, error) {
		rank := a.evaluate(*c)
		if rank.Kind == "" {
			return rank, j.TypeErrorf("Cannot read properties of undefined (reading 'kind')")
		}
		satisfies := true
		for _, t := range a.RequiredTargets {
			if !CandidateSatisfiesAffinityIdentity(*c, t) {
				satisfies = false
				break
			}
		}
		if (rank.Kind == "accepted") != satisfies {
			return rank, errors.New("Affinity candidate evaluation disagrees with the request requirement analysis")
		}
		if rank.Kind == "accepted" && rank.Preferred == nil {
			rank.Preferred = new(true)
		}
		return rank, nil
	})
}

// SelectAffinityCandidates returns a routing message when required state cannot be served.
func SelectAffinityCandidates(candidates []catalog.ModelCandidate, a *AffinityCandidateAnalysis) ([]catalog.ModelCandidate, string, error) {
	required := a.RequiredTargets
	if len(required) > 1 {
		ids := make([]string, len(required))
		for i, t := range required {
			ids[i] = fmt.Sprintf("'%s/%s'", t.UpstreamID, t.ModelID)
		}
		return nil, "Client-carried state requires multiple incompatible targets: " + strings.Join(ids, ", ") + ".", nil
	}
	var preferred, compatible, degrading []catalog.ModelCandidate
	for i, c := range candidates {
		rank, err := a.EvaluateCandidate(&candidates[i])
		if err != nil {
			return nil, "", err
		}
		if rank.Kind != "accepted" {
			continue
		}
		switch {
		case rank.Degrades:
			degrading = append(degrading, c)
		case *rank.Preferred:
			preferred = append(preferred, c)
		default:
			compatible = append(compatible, c)
		}
	}
	out := append(append(preferred, compatible...), degrading...)
	if len(required) == 1 && len(out) == 0 {
		return nil, fmt.Sprintf("Client-carried state requires unavailable target '%s/%s'.", required[0].UpstreamID, required[0].ModelID), nil
	}
	return out, "", nil
}
