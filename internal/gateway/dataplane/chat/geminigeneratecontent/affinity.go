package geminigeneratecontent

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	cc "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

const signature = "thoughtSignature"
const affinityDomain = "gemini-generate-content.part.thoughtSignature"

func hasPartContent(part object) bool {
	if str(part, "text") != "" {
		return true
	}
	for k := range part.All() {
		if k != "text" && k != "thought" && k != signature {
			return true
		}
	}
	return false
}
func thought(v any) bool {
	part := as(v)
	return part.Field("thought") == true && !has(part, "functionCall") && !has(part, "functionResponse")
}

type decodedContent struct {
	parts *j.Array
	blobs map[int]cc.DecodedAffinityBlob
}

func affinityItems(o object, key string) (*j.Array, error) {
	v := o.Field(key)
	if v == nil || v == j.Undefined {
		return nil, nil
	}
	a, ok := v.(*j.Array)
	if !ok && (key == "parts" || j.IsText(v)) {
		path := "payload.contents"
		if key == "parts" {
			path = "content.parts"
		}
		return nil, j.TypeErrorf("(%s ?? []).entries is not a function or its return value is not iterable", path)
	}
	if !ok {
		return nil, j.TypeErrorf("object is not iterable (cannot read property Symbol(Symbol.iterator))")
	}
	return a, nil
}
func unwrapAffinity(payload object, codec *cc.AffinityCodec) (cc.AffinityUnwrapResult, error) {
	contents, err := affinityItems(payload, "contents")
	if err != nil {
		return cc.AffinityUnwrapResult{}, err
	}
	var changed *j.Array
	var turns []decodedContent
	for i, v := range contents.All() {
		if v == nil {
			return cc.AffinityUnwrapResult{}, j.TypeErrorf("Cannot read properties of null (reading 'role')")
		}
		turn := as(v)
		if str(turn, "role") != "model" {
			continue
		}
		a, err := affinityItems(turn, "parts")
		if err != nil {
			return cc.AffinityUnwrapResult{}, err
		}
		var annotated *j.Array
		d := decodedContent{a, map[int]cc.DecodedAffinityBlob{}}
		for k, item := range a.All() {
			if item == nil {
				return cc.AffinityUnwrapResult{}, j.TypeErrorf("Cannot read properties of null (reading 'thoughtSignature')")
			}
			part := as(item)
			sig := str(part, signature)
			if sig == "" {
				continue
			}
			blob, err := codec.Unwrap(sig, affinityDomain)
			if err != nil {
				return cc.AffinityUnwrapResult{}, err
			}
			d.blobs[k] = blob
			if blob.Kind == "owned" {
				if annotated == nil {
					annotated = a.ShallowCopy()
				}
				annotated.Set(k, cc.WithOpaqueBlobAffinity(part, cc.OpaqueBlobAffinitySlots{signature: cc.ToOpaqueBlobAffinity(blob)}))
			}
		}
		if annotated != nil {
			turns = append(turns, d)
			if changed == nil {
				changed = contents.ShallowCopy()
			}
			changed.Set(i, with(turn, "parts", annotated))
		}
	}
	if changed == nil {
		return cc.AffinityUnwrapResult{Payload: payload, Analysis: cc.AcceptAllAffinityAnalysis}, nil
	}
	analysis := cc.DefineAffinityAnalysis(nil, func(cand catalog.ModelCandidate) cc.CandidateAffinityRanking {
		preferred, degrades := true, false
		for _, turn := range turns {
			projections := map[int]cc.AffinityProjection{}
			for i, blob := range turn.blobs {
				proj := cc.ProjectOptionalAffinityBlob(blob, cand)
				projections[i] = proj
				preferred = preferred && proj.Preferred
				degrades = degrades || proj.Degrades
			}
			degrades = degrades || len(cc.IncompatibleReasoningParts(turn.parts.Items(), projections, thought)) > 0
		}
		return cc.CandidateAffinityRanking{Kind: "accepted", Preferred: &preferred, Degrades: degrades}
	})
	return cc.AffinityUnwrapResult{Payload: with(payload, "contents", changed), Analysis: analysis}, nil
}
func projectIngress(payload, target object) (object, error) {
	contents := arr(payload, "contents")
	out := j.NewArray()
	changed := false
	for _, v := range contents.All() {
		turn := as(v)
		a := arr(turn, "parts")
		if str(turn, "role") != "model" {
			out.Append(v)
			continue
		}
		projections := map[int]cc.AffinityProjection{}
		marked := false
		for i, item := range a.All() {
			part := as(item)
			if slot := cc.ReadOpaqueBlobAffinitySlots(part)[signature]; slot != nil {
				projections[i] = cc.ProjectOpaqueBlobForTarget(slot, target)
				marked = true
			} else if sig := str(part, signature); sig != "" {
				projections[i] = cc.AffinityProjection{Kind: "preserve", Value: sig}
			}
		}
		if !marked {
			out.Append(v)
			continue
		}
		changed = true
		drop := cc.IncompatibleReasoningParts(a.Items(), projections, thought)
		kept := j.NewArray()
		for i, item := range a.All() {
			if drop[i] {
				continue
			}
			part := as(item)
			if cc.HasOpaqueBlobAffinity(part) {
				part = cc.StripOpaqueBlobAffinity(part)
				if proj := projections[i]; proj.Kind == "preserve" {
					part.Set(signature, proj.Value)
				} else {
					part.Delete(signature)
					if !hasPartContent(part) && !(j.IsLazyText(part.Field("text")) && j.IsTextNonEmpty(part.Field("text"))) {
						continue
					}
				}
			}
			kept.Append(part)
		}
		if kept.Len() > 0 {
			out.Append(with(turn, "parts", kept))
		}
	}
	if !changed {
		return payload, nil
	}
	return with(payload, "contents", out), nil
}
func unwrap(payload object, s *p.StageScope) (cc.AffinityUnwrapResult, error) {
	codec, err := cc.AffinityCodecFor(p.ServicesOf[*c.GatewayServices](s).Auth)
	if err != nil {
		return cc.AffinityUnwrapResult{}, err
	}
	return unwrapAffinity(payload, codec)
}
