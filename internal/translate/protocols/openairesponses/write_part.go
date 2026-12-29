package openairesponses

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

type outputPart struct {
	path          ir.Path
	index         int
	field         string
	seen, emitted int
	coordinates   *shared.TextCoordinateIndex
}

func (p *outputPart) added(u *outputUnit) *jsonx.Object {
	var part *jsonx.Object
	if p.field == "refusal" {
		part = jsonx.NewObject(jsonx.M("type", "refusal"), jsonx.M("refusal", ""))
	} else {
		part = jsonx.NewObject(jsonx.M("type", "output_text"), jsonx.M("text", ""), jsonx.M("annotations", jsonx.NewArray()), jsonx.M("logprobs", jsonx.NewArray()))
	}
	return u.event("content_part.added", jsonx.M("content_index", num(p.index)), jsonx.M("part", part))
}

func (p *outputPart) delta(u *outputUnit, text any) *jsonx.Object {
	index := jsonx.M("content_index", num(p.index))
	if p.field == "refusal" {
		return u.event("refusal.delta", index, jsonx.M("delta", text))
	}
	return u.event("output_text.delta", index, jsonx.M("delta", text), jsonx.M("logprobs", jsonx.NewArray()))
}

func logprobOwner(o *jsonx.Object) ir.Path {
	if o.Field("scope") != "text_part" {
		return nil
	}
	item, ok := jsonx.ReadSafeInteger(o.Field("item_index"))
	if !ok {
		return nil
	}
	part, ok := jsonx.ReadSafeInteger(o.Field("content_index"))
	if !ok {
		return nil
	}
	return ir.PartPath(0, int(item), int(part))
}

func (w *eventWriter) logprob(write ir.Write) error {
	path := write.Path
	if len(path) != 6 || path[2] != "logprobs" || path[4] != "tokens" {
		return nil
	}
	owner, ok := w.owners[path[3].(int)]
	if !ok {
		return nil
	}
	unit, ok := w.registry.Get(owner)
	if !ok || unit.kind != "message" || !unit.opened || unit.status != "" {
		return nil
	}
	token, _ := write.Value.(*jsonx.Object)
	if _, ok := token.String("token"); !ok || !jsonx.IsNumber(token.Field("logprob")) {
		return jsonx.TypeErrorf("Responses logprob token requires a token")
	}
	index, err := unit.ordinals.Get(owner)
	if err != nil {
		return err
	}
	return w.send(unit.event("output_text.delta", jsonx.M("content_index", num(index)), jsonx.M("delta", ""), jsonx.M("logprobs", jsonx.NewArray(token))))
}

func (p *outputPart) convertAnnotation(v any, text string) (*jsonx.Object, error) {
	a, _ := v.(*jsonx.Object)
	source := a.Field("source")
	interval, ok := ir.CitationTextRange(a)
	if !ok || !present(source) || (a.Field("source_kind") != "url" && a.Field("source_kind") != "search_result") {
		return nil, nil
	}
	if p.coordinates == nil {
		p.coordinates = shared.UTF16ToCodePoints(text)
	}
	start, end, err := p.coordinates.UTF16RangeToCodePoints(interval)
	if err != nil {
		return nil, err
	}
	title := a.Field("source_label")
	if !present(title) {
		title = source
	}
	return jsonx.NewObject(jsonx.M("type", "url_citation"), jsonx.M("url", source), jsonx.M("title", title), jsonx.M("start_index", num(start)), jsonx.M("end_index", num(end))), nil
}

func (p *outputPart) annotations(w *eventWriter, u *outputUnit) error {
	if p.field != "text" {
		return nil
	}
	part := w.c.Value(p.path).(*jsonx.Object)
	list, _ := part.Array("annotations")
	text, _ := part.String("text")
	citations, err := p.convertAnnotations(list.Items()[min(p.seen, list.Len()):], text)
	if err != nil {
		return err
	}
	p.seen = list.Len()
	for _, citation := range citations.All() {
		if err := w.send(u.event("output_text.annotation.added", jsonx.M("content_index", num(p.index)), jsonx.M("annotation_index", num(p.emitted)), jsonx.M("annotation", citation))); err != nil {
			return err
		}
		p.emitted++
	}
	return nil
}

func (p *outputPart) convertAnnotations(entries []any, text string) (*jsonx.Array, error) {
	annotations := jsonx.NewArray()
	for _, v := range entries {
		citation, err := p.convertAnnotation(v, text)
		if err != nil {
			return nil, err
		}
		if citation != nil {
			annotations.Append(citation)
		}
	}
	return annotations, nil
}

func (p *outputPart) contentPart(w *eventWriter) (*jsonx.Object, error) {
	part := w.c.Value(p.path).(*jsonx.Object)
	if p.field == "refusal" {
		return pick(part, "type", "refusal"), nil
	}
	text, _ := part.String("text")
	list, _ := part.Array("annotations")
	annotations, err := p.convertAnnotations(list.Items(), text)
	if err != nil {
		return nil, err
	}
	tokens := jsonx.NewArray()
	if group, ok := w.groups[p.path.Key()]; ok {
		values, ok := w.c.Value(ir.Path{"choices", 0, "logprobs", group, "tokens"}).(*jsonx.Array)
		if !ok {
			return nil, jsonx.TypeErrorf("Responses logprob group %d is missing", group)
		}
		tokens = values.ShallowCopy()
	}
	return jsonx.NewObject(jsonx.M("type", "output_text"), jsonx.M("text", text), jsonx.M("annotations", annotations), jsonx.M("logprobs", tokens)), nil
}

func (u *outputUnit) endPart(w *eventWriter, path ir.Path) error {
	if u.kind == "image" {
		return u.end(w, false)
	}
	p := u.part(path)
	part, err := p.contentPart(w)
	if err != nil {
		return err
	}
	index := jsonx.M("content_index", num(p.index))
	if p.field == "refusal" {
		err = w.send(u.event("refusal.done", index, jsonx.M("refusal", part.Field("refusal"))))
	} else {
		err = w.send(u.event("output_text.done", index, jsonx.M("text", part.Field("text")), jsonx.M("logprobs", part.Field("logprobs"))))
	}
	if err != nil {
		return err
	}
	if err := w.send(u.event("content_part.done", index, jsonx.M("part", part))); err != nil {
		return err
	}
	return u.ordinals.Close(path)
}
