package openairesponses

import (
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	api "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type opaqueSlot struct {
	key   string
	part  int
	value string
}

func canonicalItemType(item *j.Object) string {
	if api.IsCompactionItem(item) {
		return "compaction"
	}
	return str(item, "type")
}
func carrierDomain(item *j.Object, key string) string {
	return "openai-responses." + canonicalItemType(item) + "." + key
}
func inheritsTarget(item *j.Object) bool {
	switch canonicalItemType(item) {
	case "compaction":
		return !isShimItem(item)
	case "program", "program_output":
		return true
	}
	return false
}
func blobRequiresTarget(item *j.Object, d chat.DecodedAffinityBlob) bool {
	if api.IsCompactionItem(item) {
		return d.Kind == "owned" && d.Value != nil
	}
	return inheritsTarget(item)
}
func affinityRequiresTarget(item *j.Object, a *chat.OpaqueBlobAffinity) bool {
	if api.IsCompactionItem(item) {
		return a.OriginalValue != nil
	}
	return inheritsTarget(item)
}
func partKey(i int) string { return fmt.Sprintf("content.%d.encrypted_content", i) }
func opaqueSlots(item *j.Object) ([]opaqueSlot, error) {
	var slots []opaqueSlot
	if v, ok := item.String("encrypted_content"); ok && !isShimItem(item) {
		slots = append(slots, opaqueSlot{"encrypted_content", -1, v})
	}
	switch item.Field("type") {
	case "program":
		if v, ok := item.String("fingerprint"); ok {
			slots = append(slots, opaqueSlot{"fingerprint", -1, v})
		}
	case "agent_message":
		for i, v := range arr(item, "content").All() {
			typ, err := jsProperty(v, "type")
			if err != nil {
				return nil, err
			}
			if typ == "encrypted_content" {
				if part, ok := v.(*j.Object); ok {
					if value, ok := part.String("encrypted_content"); ok {
						slots = append(slots, opaqueSlot{partKey(i), i, value})
					}
				}
			}
		}
	}
	return slots, nil
}

type location struct {
	opaqueSlot
	decoded chat.DecodedAffinityBlob
}

func blobLocations(items *j.Array, codec *chat.AffinityCodec) ([][]location, bool, error) {
	all := make([][]location, items.Len())
	owned := false
	for i, v := range items.All() {
		item := v.(*j.Object)
		slots, err := opaqueSlots(item)
		if err != nil {
			return nil, false, err
		}
		for _, slot := range slots {
			d, err := codec.Unwrap(slot.value, carrierDomain(item, slot.key))
			if err != nil {
				return nil, false, err
			}
			owned = owned || d.Kind == "owned"
			all[i] = append(all[i], location{slot, d})
		}
	}
	return all, owned, nil
}

type analyzedItem struct {
	item      *j.Object
	blobs     []location
	inherited *chat.AffinityIdentity
	synthetic bool
}

func analyzeRequest(items *j.Array, all [][]location) *chat.AffinityCandidateAnalysis {
	var records []analyzedItem
	var required []chat.AffinityIdentity
	var latest *chat.AffinityIdentity
	for i, v := range items.All() {
		item := v.(*j.Object)
		a := analyzedItem{item: item, blobs: all[i]}
		for _, loc := range a.blobs {
			d := loc.decoded
			if d.Kind != "owned" {
				continue
			}
			latest = new(chat.AffinityIdentityOf(d))
			a.synthetic = a.synthetic || d.SyntheticItem
			if blobRequiresTarget(item, d) {
				required = append(required, *latest)
			}
		}
		if len(a.blobs) == 0 && inheritsTarget(item) && latest != nil {
			a.inherited = latest
			required = append(required, *latest)
		}
		if len(a.blobs) > 0 || a.inherited != nil {
			records = append(records, a)
		}
	}
	return chat.DefineAffinityAnalysis(required, func(candidate catalog.ModelCandidate) chat.CandidateAffinityRanking {
		return rankCandidate(records, candidate)
	})
}
func rankCandidate(records []analyzedItem, candidate catalog.ModelCandidate) chat.CandidateAffinityRanking {
	preferred, degrades := true, false
	rejected := chat.CandidateAffinityRanking{Kind: "rejected"}
	for _, record := range records {
		if t := record.inherited; t != nil {
			if !chat.CandidateSatisfiesAffinityIdentity(candidate, *t) {
				return rejected
			}
			preferred = preferred && candidate.Upstream.ID == t.UpstreamID && candidate.Model.Field("id") == t.ModelID
		}
		dropped, itemPreferred := false, true
		for _, loc := range record.blobs {
			d := loc.decoded
			var projection chat.AffinityProjection
			if blobRequiresTarget(record.item, d) {
				projection = chat.ProjectRequiredAffinityBlob(d, candidate)
			} else {
				projection = chat.ProjectOptionalAffinityBlob(d, candidate)
			}
			if projection.Kind == "reject" {
				return rejected
			}
			if record.synthetic {
				continue
			}
			degrades = degrades || projection.Degrades
			if record.item.Field("type") == "reasoning" && chat.IsIncompatibleAffinityProjection(projection) {
				dropped = true
				degrades = true
			}
			itemPreferred = itemPreferred && projection.Preferred
		}
		if !dropped && !record.synthetic {
			preferred = preferred && itemPreferred
		}
	}
	return chat.CandidateAffinityRanking{Kind: "accepted", Preferred: &preferred, Degrades: degrades}
}
func unwrapAffinity(payload *j.Object, scope *p.StageScope) (chat.AffinityUnwrapResult, error) {
	codec, err := chat.AffinityCodecFor(p.ServicesOf[*c.GatewayServices](scope).Auth)
	if err != nil {
		return chat.AffinityUnwrapResult{}, err
	}
	input := arr(payload, "input")
	locations, owned, err := blobLocations(input, codec)
	if err != nil {
		return chat.AffinityUnwrapResult{}, err
	}
	if !owned {
		return chat.AffinityUnwrapResult{Payload: payload, Analysis: chat.AcceptAllAffinityAnalysis}, nil
	}
	items := input.ShallowCopy()
	for i, blobs := range locations {
		item := input.At(i).(*j.Object)
		slots := chat.OpaqueBlobAffinitySlots{}
		var parts *j.Array
		for _, loc := range blobs {
			if loc.decoded.Kind != "owned" {
				continue
			}
			a := chat.ToOpaqueBlobAffinity(loc.decoded)
			if loc.part < 0 {
				slots[loc.key] = a
				continue
			}
			if parts == nil {
				parts = arr(item, "content").ShallowCopy()
			}
			parts.Set(loc.part, chat.WithOpaqueBlobAffinity(parts.At(loc.part).(*j.Object), chat.OpaqueBlobAffinitySlots{"encrypted_content": a}))
		}
		if parts != nil {
			item = with(item, "content", parts)
		}
		if len(slots) != 0 {
			item = chat.WithOpaqueBlobAffinity(item, slots)
		}
		items.Set(i, item)
	}
	return chat.AffinityUnwrapResult{Payload: with(payload, "input", items), Analysis: analyzeRequest(input, locations)}, nil
}
func hasAnnotation(item *j.Object) bool {
	if chat.HasOpaqueBlobAffinity(item) {
		return true
	}
	if item.Field("type") == "agent_message" {
		for _, v := range arr(item, "content").All() {
			if o, ok := v.(*j.Object); ok && chat.HasOpaqueBlobAffinity(o) {
				return true
			}
		}
	}
	return false
}
func hasSyntheticAffinity(item *j.Object) bool {
	for _, slot := range chat.ReadOpaqueBlobAffinitySlots(item) {
		if slot.SyntheticItem {
			return true
		}
	}
	if item.Field("type") == "agent_message" {
		for _, v := range arr(item, "content").All() {
			if o, ok := v.(*j.Object); ok {
				for _, slot := range chat.ReadOpaqueBlobAffinitySlots(o) {
					if slot.SyntheticItem {
						return true
					}
				}
			}
		}
	}
	return false
}
func projectItem(item *j.Object, target shared.OpaqueBlobIdentity) (*j.Object, error) {
	if hasSyntheticAffinity(item) {
		return nil, nil
	}
	slots := chat.ReadOpaqueBlobAffinitySlots(item)
	out := chat.StripOpaqueBlobAffinity(item)
	opaque, err := opaqueSlots(item)
	if err != nil {
		return nil, err
	}
	for _, slot := range opaque {
		a := slots[slot.key]
		if a == nil {
			continue
		}
		projection := chat.ProjectOpaqueBlobForTarget(a, target)
		if chat.IsIncompatibleAffinityProjection(projection) {
			if affinityRequiresTarget(item, a) {
				return nil, fmt.Errorf("Invariant broken: selected candidate does not satisfy required OpenAI Responses affinity slot %q", slot.key)
			}
			if item.Field("type") == "reasoning" {
				return nil, nil
			}
		}
		if projection.Kind == "remove" {
			out.Delete(slot.key)
		} else {
			out.Set(slot.key, projection.Value)
		}
	}
	if item.Field("type") == "agent_message" && arr(item, "content") != nil {
		parts := j.NewArray()
		for _, v := range arr(item, "content").All() {
			o, _ := v.(*j.Object)
			a := chat.ReadOpaqueBlobAffinitySlots(o)["encrypted_content"]
			if a == nil {
				parts.Append(v)
				continue
			}
			if proj := chat.ProjectOpaqueBlobForTarget(a, target); proj.Kind == "preserve" {
				parts.Append(with(o, "encrypted_content", proj.Value))
			}
		}
		out = with(out, "content", parts)
	}
	return out, nil
}
func projectAffinity(payload *j.Object, target shared.OpaqueBlobIdentity) (*j.Object, error) {
	input := arr(payload, "input")
	var out *j.Array
	for i, v := range input.All() {
		item := v.(*j.Object)
		if hasAnnotation(item) {
			if out == nil {
				out = j.NewArray(input.Items()[:i:i]...)
			}
			projected, err := projectItem(item, target)
			if err != nil {
				return nil, err
			}
			if projected != nil {
				out.Append(projected)
			}
		} else if out != nil {
			out.Append(item)
		}
	}
	if out == nil {
		return payload, nil
	}
	return with(payload, "input", out), nil
}
