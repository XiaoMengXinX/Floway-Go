package openairesponses

import (
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

type readPart struct {
	handle    *ir.PartHandle
	kind      string
	target    *textTarget
	ordinals  []int
	projected int
	tokens    ir.Path
}

func (s *readItem) event(event *jsonx.Object) error {
	k := kind(event)
	delta := strings.HasSuffix(k, ".delta")
	switch k {
	case "response.function_call_arguments.delta", "response.function_call_arguments.done", "response.custom_tool_call_input.delta", "response.custom_tool_call_input.done":
		if s.tool == nil {
			return jsonx.TypeErrorf("Responses tool text requires a tool item")
		}
		if strings.HasPrefix(k, "response.function_call_") != (s.kind == "function_call") {
			if delta {
				return jsonx.TypeErrorf("Responses tool delta does not match its native item")
			}
			return jsonx.TypeErrorf("Responses tool completion does not match its native item")
		}
		if delta {
			return s.tool.append(event.Field("delta"))
		}
		return s.tool.snapshot(event.Field(callField(s.kind)))
	case "response.reasoning_summary_part.added", "response.reasoning_summary_part.done":
		i, err := requireIndex(event, "summary_index")
		if err != nil {
			return err
		}
		return s.reasoningSnapshot("summary", i, event.Field("part"))
	case "response.reasoning_summary_text.delta", "response.reasoning_summary_text.done", "response.reasoning_text.delta", "response.reasoning_text.done", "response.reasoning.delta", "response.reasoning.done":
		field := "content"
		if strings.HasPrefix(k, "response.reasoning_summary") {
			field = "summary"
		}
		i, err := requireIndex(event, field+"_index")
		if err != nil {
			return err
		}
		target, err := s.reasoningTarget(field, i)
		if err != nil {
			return err
		}
		if delta {
			return target.append(event.Field("delta"))
		}
		return target.snapshot(event.Field("text"))
	case "response.content_part.added", "response.content_part.done", "response.output_text.delta", "response.output_text.done", "response.refusal.delta", "response.refusal.done", "response.output_text.annotation.added":
	default:
		return nil
	}
	i, err := requireIndex(event, "content_index")
	if err != nil {
		return err
	}
	switch k {
	case "response.content_part.added", "response.content_part.done":
		if err := s.reconcilePart(i, event.Field("part")); err != nil {
			return err
		}
		if k == "response.content_part.done" && s.kind == "message" {
			return s.parts[i].handle.End()
		}
		return nil
	case "response.output_text.annotation.added":
		if i >= len(s.parts) || s.parts[i].kind != "output_text" {
			return jsonx.TypeErrorf("Responses output-text annotation requires an output-text part")
		}
		n, err := requireIndex(event, "annotation_index")
		if err != nil {
			return err
		}
		return s.parts[i].addAnnotation(n, event.Field("annotation"))
	case "response.refusal.delta", "response.refusal.done":
		p, err := s.messagePart(i, "refusal", false)
		if err != nil {
			return err
		}
		if delta {
			return p.target.append(event.Field("delta"))
		}
		return p.target.snapshot(event.Field("refusal"))
	default:
		p, err := s.messagePart(i, "output_text", true)
		if err != nil {
			return err
		}
		if delta {
			err = p.target.append(event.Field("delta"))
		} else {
			err = p.target.snapshot(event.Field("text"))
		}
		if err != nil {
			return err
		}
		return p.logprobs(event.Field("logprobs"), delta)
	}
}

func (s *readItem) messagePart(i int, k string, annotations bool) (*readPart, error) {
	if s.kind != "message" {
		return nil, jsonx.TypeErrorf("Responses content part requires a message item")
	}
	if i > len(s.parts) {
		return nil, jsonx.TypeErrorf("Responses content indexes must be contiguous")
	}
	if i < len(s.parts) {
		p := s.parts[i]
		if p.kind != k {
			return nil, jsonx.TypeErrorf("Responses content part type changed from %s to %s", p.kind, k)
		}
		return p, nil
	}
	field := "text"
	if k == "refusal" {
		field = k
	}
	seed := jsonx.NewObject(jsonx.M("type", field), jsonx.M(field, ""))
	if annotations {
		seed.Set("annotations", jsonx.NewArray())
	}
	h, err := s.handle.Part(seed)
	if err != nil {
		return nil, err
	}
	p := &readPart{handle: h, kind: k, target: s.partTarget("content", i, field, h.AbsolutePath(field))}
	s.parts = append(s.parts, p)
	return p, nil
}

func (s *readItem) reconcilePart(i int, v any) error {
	if s.kind != "message" && s.kind != "reasoning" {
		return nil
	}
	part, err := common.ReadableObject(v, "type")
	if err != nil {
		return err
	}
	k := kind(part)
	switch {
	case s.kind == "reasoning" && k == "reasoning_text":
		return s.reasoningSnapshot("content", i, part)
	case s.kind == "message" && k == "refusal":
		p, err := s.messagePart(i, k, false)
		if err != nil {
			return err
		}
		return p.target.snapshot(part.Field("refusal"))
	case s.kind == "message" && k == "output_text":
		p, err := s.messagePart(i, k, part.Has("annotations"))
		if err != nil {
			return err
		}
		if err := p.target.snapshot(part.Field("text")); err != nil {
			return err
		}
		if err := p.annotations(part.Field("text").(string), part.Field("annotations")); err != nil {
			return err
		}
		return p.logprobs(part.Field("logprobs"), false)
	}
	name, err := common.ToString(part.Field("type"))
	if err != nil {
		return err
	}
	return jsonx.TypeErrorf("Responses %s cannot contain %s", s.kind, name)
}

func (p *readPart) annotationToIR(text string, v any) (*jsonx.Object, error) {
	if v == nil {
		return nil, nil
	}
	a, err := common.ReadableObject(v, "type")
	if err != nil {
		return nil, err
	}
	citation := jsonx.NewObject(jsonx.M("type", "source_citation"))
	switch kind(a) {
	case "url_citation":
		citation.Set("source_kind", "url")
		citation.Set("source", ir.Require(a, "url"))
		citation.Set("source_label", ir.Require(a, "title"))
	case "file_citation", "container_file_citation", "file_path":
		citation.Set("source_kind", "document")
		citation.Set("source", ir.Require(a, "file_id"))
		if kind(a) != "file_path" {
			citation.Set("source_label", ir.Require(a, "filename"))
		}
		if kind(a) != "container_file_citation" {
			return citation, nil
		}
	default:
		return nil, nil
	}
	start, err := requireIndex(a, "start_index")
	if err != nil {
		return nil, err
	}
	end, err := requireIndex(a, "end_index")
	if err != nil {
		return nil, err
	}
	coordinates := p.target.coordinates
	if coordinates == nil {
		coordinates = shared.CodePointsToUTF16(text)
		p.target.coordinates = coordinates
	}
	if err := coordinates.CheckUTF16Length(jsonx.UTF16Len(text)); err != nil {
		return nil, err
	}
	interval, err := coordinates.CodePointRangeToUTF16(start, end)
	if err != nil {
		return nil, err
	}
	citation.Set("output_text_range", interval.Object())
	return citation, nil
}

func (p *readPart) rememberAnnotation(projected bool) {
	n := -1
	if projected {
		n = p.projected
		p.projected++
	}
	p.ordinals = append(p.ordinals, n)
}

func (p *readPart) addAnnotation(index int, annotation any) error {
	citation, err := p.annotationToIR(p.handle.Current("text").(string), annotation)
	if err != nil {
		return err
	}
	if index > len(p.ordinals) {
		return jsonx.TypeErrorf("Responses annotation indexes must be contiguous")
	}
	if index == len(p.ordinals) {
		p.rememberAnnotation(citation != nil)
	}
	ordinal := p.ordinals[index]
	if (ordinal < 0) != (citation == nil) {
		return jsonx.TypeErrorf("Responses annotation changed projection at index %d", index)
	}
	if citation == nil {
		return nil
	}
	if p.handle.Current("annotations") == jsonx.Undefined {
		if err := p.handle.Assign(ir.Path{"annotations"}, jsonx.NewArray()); err != nil {
			return err
		}
	}
	return p.target.r.assign(p.handle.AbsolutePath("annotations", ordinal), citation)
}

func (p *readPart) annotations(text string, v any) error {
	if v == jsonx.Undefined {
		return nil
	}
	if v == nil {
		return jsonx.TypeErrorf("Cannot read properties of null (reading 'flatMap')")
	}
	list, ok := v.(*jsonx.Array)
	if !ok {
		return jsonx.TypeErrorf("annotations.flatMap is not a function")
	}
	record := len(p.ordinals) == 0
	var citations []*jsonx.Object
	for _, entry := range list.All() {
		citation, err := p.annotationToIR(text, entry)
		if err != nil {
			return err
		}
		if citation != nil {
			citations = append(citations, citation)
		}
		// Snapshot ordinals count every non-null entry, including unknown kinds.
		if record {
			p.rememberAnnotation(entry != nil)
		}
	}
	if p.handle.Current("annotations") == jsonx.Undefined {
		if err := p.handle.Assign(ir.Path{"annotations"}, jsonx.NewArray()); err != nil {
			return err
		}
	}
	for i, citation := range citations {
		if err := p.target.r.assign(p.handle.AbsolutePath("annotations", i), citation); err != nil {
			return err
		}
	}
	return nil
}

func stringElements(text string) *jsonx.Array {
	list := jsonx.NewArray()
	for text != "" {
		char, rest := jsonx.CutUTF16(text, 1)
		list.Append(char)
		text = rest
	}
	return list
}

func (p *readPart) logprobs(v any, delta bool) error {
	if v == nil {
		return jsonx.TypeErrorf("Cannot read properties of null (reading 'length')")
	}
	if v == jsonx.Undefined || v == "" {
		return nil
	}
	if o, ok := v.(*jsonx.Object); ok && o.Field("length") == jsonx.Int(0) {
		return nil
	}
	list, ok := v.(*jsonx.Array)
	if !ok {
		if !delta {
			return jsonx.TypeErrorf("tokens.forEach is not a function")
		}
		text, ok := v.(string)
		if !ok {
			return jsonx.TypeErrorf("tokens is not iterable")
		}
		list = stringElements(text)
	}
	if list.Len() == 0 {
		return nil
	}
	r := p.target.r
	if p.tokens == nil {
		if err := r.choice.Ensure(ir.Path{"logprobs"}, jsonx.NewArray()); err != nil {
			return err
		}
		path := ir.Path{"logprobs", r.groups}
		r.groups++
		group := jsonx.NewObject(jsonx.M("scope", "text_part"), jsonx.M("item_index", num(p.handle.Path()[3].(int))), jsonx.M("content_index", num(p.handle.Index())), jsonx.M("tokens", jsonx.NewArray()))
		if err := r.choice.Initialize(path, group); err != nil {
			return err
		}
		p.tokens = r.choice.AbsolutePath(path...).Join("tokens")
	}
	start := 0
	if delta {
		start = r.b.Collector().Value(p.tokens).(*jsonx.Array).Len()
	}
	for i, token := range list.All() {
		if err := r.assign(p.tokens.Join(start+i), token); err != nil {
			return err
		}
	}
	return nil
}

func num(i int) jsonx.Number { return jsonx.Int(int64(i)) }
