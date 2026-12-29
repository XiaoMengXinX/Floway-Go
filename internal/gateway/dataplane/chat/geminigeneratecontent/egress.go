package geminigeneratecontent

import (
	"context"
	"errors"

	cc "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	g "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func cloneEvent(e object) (object, error) {
	next := without(e, "candidates")
	candidates := arr(e, "candidates")
	if candidates == nil {
		return next, nil
	}
	out := j.NewArray()
	for _, v := range candidates.All() {
		cand := as(v).ShallowCopy()
		var index int64
		if has(cand, "index") {
			n, err := j.RequireNonNegativeSafeInteger(cand.Field("index"), "Gemini candidate index")
			if err != nil {
				return nil, err
			}
			index = n
		}
		cand.Set("index", j.Int(index))
		if body := field(cand, "content"); body != nil {
			clone := body.ShallowCopy()
			if a := parts(cand); a != nil {
				list := j.NewArray()
				for _, x := range a.All() {
					list.Append(as(x).ShallowCopy())
				}
				clone.Set("parts", list)
			}
			cand.Set("content", clone)
		}
		out.Append(cand)
	}
	next.Set("candidates", out)
	return next, nil
}

func sameElement(a, b object) bool {
	if has(a, "text") || has(b, "text") {
		return has(a, "text") && has(b, "text") && (a.Field("thought") == true) == (b.Field("thought") == true)
	}
	x, y := field(a, "functionCall"), field(b, "functionCall")
	return has(x, "id") && x.Field("id") == y.Field("id")
}

type element struct {
	first, last object
	signed      []object
}

func groups(a *j.Array) []element {
	var out []element
	var group element
	for _, v := range a.All() {
		part := as(v)
		if hasPartContent(part) {
			if group.last != nil && !sameElement(group.last, part) {
				out = append(out, group)
				group = element{}
			}
			if group.first == nil {
				group.first = part
			}
			group.last = part
		}
		if _, ok := part.String(signature); ok {
			group.signed = append(group.signed, part)
		}
	}
	if group.first != nil || len(group.signed) > 0 {
		out = append(out, group)
	}
	return out
}
func firstContent(a *j.Array) object {
	for _, v := range a.All() {
		if hasPartContent(as(v)) {
			return as(v)
		}
	}
	return nil
}
func (e element) normalize(removed map[object]bool) error {
	if len(e.signed) == 0 {
		return nil
	}
	last := e.signed[len(e.signed)-1]
	target := e.first
	if target == nil {
		target = last
	}
	if target == nil {
		return errors.New("Gemini generateContent signature group has no target Part")
	}
	sig := last.Field(signature)
	for _, part := range e.signed {
		if part != target {
			part.Delete(signature)
			removed[part] = true
		}
	}
	target.Delete(signature)
	target.Set(signature, sig)
	return nil
}
func removeRelocated(candidate object, changed map[object]bool) bool {
	if len(changed) == 0 {
		return false
	}
	kept := j.NewArray()
	for _, v := range parts(candidate).All() {
		part := as(v)
		if !changed[part] || hasPartContent(part) || has(part, signature) {
			kept.Append(v)
		}
	}
	field(candidate, "content").Set("parts", kept)
	return kept.Len() == 0
}
func normalizeSignatures(candidate object) error {
	removed := map[object]bool{}
	for _, group := range groups(parts(candidate)) {
		if err := group.normalize(removed); err != nil {
			return err
		}
	}
	removeRelocated(candidate, removed)
	return nil
}
func clearMetadata(e object) {
	for _, k := range e.Keys() {
		if k != "candidates" {
			e.Delete(k)
		}
	}
}
func mergeMetadata(earlier, later, target object) {
	extras := j.NewObject()
	wire.CaptureExtras(earlier, g.ResultKeys, extras)
	wire.CaptureExtras(later, g.ResultKeys, extras)
	known := j.NewObject()
	for _, key := range g.ResultKeys {
		if key == "candidates" {
			continue
		}
		v := later.Field(key)
		if v == nil || v == j.Undefined {
			v = earlier.Field(key)
		}
		known.Set(key, v)
	}
	clearMetadata(target)
	target.Assign(known)
	target.Assign(extras)
}
func mergeCandidateExtras(earlier, later, target object) error {
	extras := j.NewObject()
	wire.CaptureExtras(earlier, g.CandidateKeys, extras)
	wire.CaptureExtras(later, g.CandidateKeys, extras)
	probs, err := g.MergeLogprobsResult(earlier.Field("logprobsResult"), later.Field("logprobsResult"))
	if err != nil {
		return err
	}
	for _, k := range extras.Keys() {
		target.Delete(k)
	}
	target.Assign(extras)
	target.Set("logprobsResult", probs)
	return nil
}
func transferMetadata(earlier, later object, forward bool) error {
	target := earlier
	if forward {
		target = later
	}
	if err := mergeCandidateExtras(earlier, later, target); err != nil {
		return err
	}
	a, b := field(earlier, "content"), field(later, "content")
	if forward {
		if !has(b, "role") {
			b.Set("role", a.Field("role"))
		}
	} else {
		if has(b, "role") {
			a.Set("role", b.Field("role"))
		}
		if has(later, "finishReason") {
			earlier.Set("finishReason", later.Field("finishReason"))
			later.Delete("finishReason")
		}
	}
	return nil
}

// A signature without content can be attached to a neighboring element.
// Move metadata only when the source candidate loses its last part.
func relocateOnly(current, next object, forward bool, removed map[object]bool) error {
	if next == nil || has(current, "finishReason") {
		return nil
	}
	source, target := next, current
	if forward {
		source, target = current, next
	}
	if firstContent(parts(source)) != nil {
		return nil
	}
	elements := groups(parts(target))
	if len(elements) == 0 {
		return nil
	}
	part := elements[len(elements)-1].first
	if forward {
		part = elements[0].first
	}
	if part == nil {
		return nil
	}
	changed := map[object]bool{}
	for _, v := range parts(source).All() {
		from := as(v)
		sig, ok := from.String(signature)
		if !ok {
			continue
		}
		if len(changed) == 0 && (!forward || !j.IsText(part.Field(signature))) {
			part.Set(signature, sig)
		}
		from.Delete(signature)
		changed[from] = true
	}
	if removeRelocated(source, changed) {
		removed[source] = true
		return transferMetadata(current, next, forward)
	}
	return nil
}
func relocateContinuation(current, next object) {
	first := firstContent(parts(next))
	if has(current, "finishReason") {
		return
	}
	sig, ok := first.String(signature)
	if !ok {
		return
	}
	elements := groups(parts(current))
	if len(elements) == 0 {
		return
	}
	last := elements[len(elements)-1].first
	if last != nil && sameElement(last, first) {
		last.Set(signature, sig)
		first.Delete(signature)
	}
}
func filterRemoved(event object, removed map[object]bool) bool {
	candidates := arr(event, "candidates")
	if candidates.Len() == 0 {
		return false
	}
	kept := j.NewArray()
	for _, v := range candidates.All() {
		if !removed[as(v)] {
			kept.Append(v)
		}
	}
	if kept.Len() != candidates.Len() {
		event.Set("candidates", kept)
	}
	return kept.Len() == 0
}

type stamper struct {
	cc.AffinityEgressOptions
	anchored   map[int64]bool
	suppressed object
}

func (s *stamper) stamp(part object, value *string) error {
	wrapped, err := s.Codec.Wrap(value, s.Affinity, affinityDomain, cc.AffinityWrapOptions{})
	if err == nil {
		part.Set(signature, wrapped)
	}
	return err
}
func (s *stamper) wrapCandidate(cand, next object, index int64, closed bool) error {
	a := parts(cand)
	elements := groups(a)
	var first element
	if len(elements) > 0 {
		first = elements[0]
	}
	if nextPart := firstContent(parts(next)); first.first != nil && nextPart != nil && !sameElement(first.first, nextPart) {
		closed = true
	}
	for _, v := range a.All() {
		if sig, ok := as(v).String(signature); ok {
			if err := s.stamp(as(v), &sig); err != nil {
				return err
			}
		}
	}
	if s.anchored[index] {
		return nil
	}
	switch {
	case len(first.signed) > 0:
	case first.first != nil && (closed || len(elements) > 1 || has(cand, "finishReason")):
		if err := s.stamp(first.first, nil); err != nil {
			return err
		}
	case has(cand, "finishReason"):
		part := j.NewObject()
		if err := s.stamp(part, nil); err != nil {
			return err
		}
		a.Append(part)
	default:
		return nil
	}
	s.anchored[index] = true
	return nil
}
func (s *stamper) wrapEvent(event, next object, terminal bool) error {
	removed := map[object]bool{}
	for _, v := range arr(event, "candidates").All() {
		cand := as(v)
		if parts(cand) == nil {
			continue
		}
		index, _ := j.ReadSafeInteger(cand.Field("index"))
		var match object
		for _, w := range arr(next, "candidates").All() {
			if as(w).Field("index") == cand.Field("index") && parts(as(w)) != nil {
				match = as(w)
				break
			}
		}
		if err := normalizeSignatures(cand); err != nil {
			return err
		}
		if match != nil {
			if err := normalizeSignatures(match); err != nil {
				return err
			}
			if err := relocateOnly(cand, match, true, removed); err != nil {
				return err
			}
			if err := relocateOnly(cand, match, false, removed); err != nil {
				return err
			}
			relocateContinuation(cand, match)
		}
		closed := terminal || next != nil && (match == nil || firstContent(parts(match)) == nil && !removed[match])
		if err := s.wrapCandidate(cand, match, index, closed); err != nil {
			return err
		}
	}
	if len(removed) > 0 {
		left, right := filterRemoved(event, removed), filterRemoved(next, removed)
		if left != right {
			target, empty := event, next
			if left {
				target, empty = next, event
			}
			mergeMetadata(event, next, target)
			clearMetadata(empty)
			s.suppressed = empty
		}
	}
	return nil
}
func wrapEgress(scope *p.StepScope, stream cc.EventStream, options cc.AffinityEgressOptions) (cc.EventStream, error) {
	return p.NewStream(scope, p.StreamOptions{MoveResources: []p.Resource{stream}}, func(ctx context.Context, producer *p.StepScope, y p.Yield[object]) error {
		reader, err := stream.Open(producer)
		if err != nil {
			return err
		}
		defer reader.Discard()
		state := stamper{AffinityEgressOptions: options, anchored: map[int64]bool{}}
		var pending object
		flush := func(next object, terminal bool) error {
			if pending != nil && pending != state.suppressed {
				if err := state.wrapEvent(pending, next, terminal); err != nil {
					return err
				}
				if pending != state.suppressed {
					y.Ok(pending)
				}
			}
			pending = next
			return nil
		}
		terminated := false
		for item, err := range reader.All() {
			if err != nil {
				return err
			}
			if terminated {
				if item.Err != nil {
					return nil
				}
				continue
			}
			if item.Err != nil || g.IsErrorEvent(item.Value) {
				if err := flush(nil, false); err != nil {
					return err
				}
				y(item)
				if item.Err != nil {
					return nil
				}
				terminated = true
				continue
			}
			next, err := cloneEvent(item.Value)
			if err != nil {
				return err
			}
			if err := flush(next, false); err != nil {
				return err
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		return flush(nil, true)
	})
}

var stampStage = p.MustStep(p.StepDef{Name: prefix + "stamp-affinity-egress", Request: p.Edge{Needs: core.UpstreamRequest.With(c.Candidate.Required())}, Response: replaceResponse,
	Execute: func(_ context.Context, r p.Record, s *p.StepScope) (p.Record, error) {
		res, err := s.Next(r).Wait()
		if err != nil || !core.Response.Get(res).OK() {
			return res, err
		}
		target, err := pickTarget(core.RequestModel.Get(r), core.ObjectPayload.Get(r))
		if err != nil {
			return p.Record{}, err
		}
		if isImageTarget(target) {
			return res, nil
		}
		codec, err := cc.AffinityCodecFor(p.ServicesOf[*c.GatewayServices](s).Auth)
		if err != nil {
			return p.Record{}, err
		}
		options := cc.AffinityEgressOptions{Codec: codec, Affinity: cc.NewAffinityIdentity(core.Upstream.Get(r), core.RequestModel.Get(r), c.Candidate.Get(r).Rules)}
		stream, err := wrapEgress(s, eventStream(res), options)
		if err != nil {
			return p.Record{}, err
		}
		return replaceStream(res, stream), nil
	}})
