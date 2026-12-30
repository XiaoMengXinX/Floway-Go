package geminigeneratecontent

import (
	"cmp"
	"context"
	"iter"
	"log/slog"
	"maps"
	"slices"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

type streamProbe struct {
	slog.Handler
	out      testvec.Stream
	pulls    []int
	closed   bool
	warnings []any
	refs     *roundtrip.ReferenceBuilder
	turns    *jsonx.Array
}

func (p *streamProbe) logger() *slog.Logger { p.Handler = slog.DiscardHandler; return slog.New(p) }
func (p *streamProbe) Enabled(_ context.Context, level slog.Level) bool {
	return level >= slog.LevelWarn
}

func (p *streamProbe) Handle(_ context.Context, record slog.Record) error {
	args := jsonx.NewArray(record.Message)
	details := jsonx.NewObject()
	record.Attrs(func(a slog.Attr) bool { details.Set(a.Key, testvec.Normalize(a.Value.Any())); return true })
	if details.Len() > 0 {
		args.Append(details)
	}
	p.warnings = append(p.warnings, args)
	return nil
}

type streamError struct{ info *testvec.Error }

func (e streamError) Error() string     { return e.info.Message }
func (e streamError) ErrorName() string { return e.info.Name }

func probeInput[T any](p *streamProbe, input *testvec.Stream, convert func(any) T) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		for _, item := range input.Items {
			p.pulls = append(p.pulls, len(p.out.Items))
			if !yield(convert(item), nil) {
				p.closed = true
				return
			}
		}
		p.pulls = append(p.pulls, len(p.out.Items))
		if input.Err != nil {
			var zero T
			yield(zero, streamError{input.Err})
		}
	}
}

func (p *streamProbe) frames(input *testvec.Stream) composition.Frames {
	return probeInput(p, input, func(v any) common.ProtocolFrame[*jsonx.Object] {
		o := v.(*jsonx.Object)
		event, _ := o.Object("event")
		return common.ProtocolFrame[*jsonx.Object]{Event: event, Done: o.Field("type") == "done"}
	})
}

func (p *streamProbe) check(c *testvec.Case, raw *jsonx.Object) {
	c.Diff("result", raw.Field("result"), &p.out)
	c.Diff("observed", raw.Field("observed"), jsonx.NewObject(jsonx.M("pulls", testvec.Normalize(p.pulls)), jsonx.M("closed", p.closed)))
	if raw.Has("warnings") || len(p.warnings) > 0 {
		c.Diff("warnings", raw.Field("warnings"), p.warnings)
	}
}

func (p *streamProbe) Builder() *roundtrip.ReferenceBuilder { return p.refs }

func leaves(state jsonx.Value) *jsonx.Array {
	result := jsonx.NewArray()
	var visit func(ir.Path, any)
	visit = func(path ir.Path, value any) {
		switch v := value.(type) {
		case *jsonx.Object:
			for k, child := range v.All() {
				visit(path.Join(k), child)
			}
		case *jsonx.Array:
			for i, child := range v.All() {
				visit(path.Join(i), child)
			}
		case *roundtrip.ReadField:
			result.Append(jsonx.NewObject(
				jsonx.M("path", translatetest.PathValue(path)),
				jsonx.M("kind", string(v.Kind)),
				jsonx.M("text", v.Text()),
				jsonx.M("valid", v.IsValid()),
				jsonx.M("textFragmentIds", translatetest.FragmentIDsValue(v.FragmentIDs())),
			))
		case *roundtrip.EmittedField:
			result.Append(jsonx.NewObject(
				jsonx.M("path", translatetest.PathValue(path)),
				jsonx.M("kind", string(v.Kind)),
				jsonx.M("text", v.Text()),
				jsonx.M("emittedFieldId", num(v.ID())),
			))
		}
	}
	visit(nil, state)
	return result
}

func (p *streamProbe) OnAssistantTurn(choice int, turn, state jsonx.Value) {
	// Vectors record the turn at callback time, before any later frames.
	p.turns.Append(jsonx.NewObject(jsonx.M("choice", num(choice)), jsonx.M("turn", jsonx.Clone(turn)), jsonx.M("fieldState", leaves(state))))
}

func (p *streamProbe) EncodeSidecar(choice int, digest []byte, turn, state jsonx.Value, text roundtrip.TextPlacements) (string, error) {
	byID, err := roundtrip.EmittedFieldPlacements(turn, state, text)
	if err != nil {
		return "", err
	}
	placements := jsonx.NewArray()
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		pos := byID[id]
		placements.Append(jsonx.NewObject(
			jsonx.M("emittedFieldId", num(id)),
			jsonx.M("enclosingText", pos.EnclosingText),
			jsonx.M("offset", num(pos.Offset)),
		))
	}
	p.turns.Append(jsonx.NewObject(
		jsonx.M("choice", num(choice)),
		jsonx.M("sourceTurnDigest", digest),
		jsonx.M("turn", turn),
		jsonx.M("contentState", leaves(state)),
		jsonx.M("placements", placements),
	))
	return "SC" + strconv.Itoa(choice), nil
}

func (p *streamProbe) fragmentPlacements() *jsonx.Array {
	type fragment struct {
		id int
		roundtrip.FragmentPlacement
	}
	var fragments []fragment
	for id := range p.refs.Fragments() {
		if pos, ok := p.refs.Placement(id); ok {
			fragments = append(fragments, fragment{id, pos})
		}
	}
	slices.SortStableFunc(fragments, func(a, b fragment) int {
		return cmp.Or(cmp.Compare(a.FieldID, b.FieldID), cmp.Compare(a.Start, b.Start))
	})
	result := jsonx.NewArray()
	for _, f := range fragments {
		result.Append(jsonx.NewObject(
			jsonx.M("fragmentId", num(f.id)),
			jsonx.M("emittedFieldId", num(f.FieldID)),
			jsonx.M("start", num(f.Start)),
			jsonx.M("endExclusive", num(f.EndExclusive)),
		))
	}
	return result
}

func testReadEvents(c *testvec.Case) {
	p := &streamProbe{refs: roundtrip.NewReferenceBuilder(), turns: jsonx.NewArray()}
	ctx := readContext(testvec.Arg[*jsonx.Object](c, 1))
	ctx.Logger = p.logger()
	take, _ := jsonx.ReadSafeInteger(c.Field("take"))
	for record, err := range ctx.ReadEvents(p.frames(testvec.Arg[*testvec.Stream](c, 0)), p) {
		if err != nil {
			p.out.Err = testvec.ErrorOf(err)
			break
		}
		p.out.Items = append(p.out.Items, translatetest.RecordValue(record))
		if int64(len(p.out.Items)) == take {
			break
		}
	}
	p.check(c, c.Raw)
	c.Diff("assistantTurns", c.Raw.Field("assistantTurns"), p.turns)
	c.Diff("fragments", c.Raw.Field("fragments"), p.refs.Fragments())
}

func testWriteEvents(c *testvec.Case) {
	p := &streamProbe{refs: roundtrip.NewReferenceBuilder(), turns: jsonx.NewArray()}
	field := roundtrip.NewReadField(roundtrip.TextField)
	for _, value := range testvec.Field[*jsonx.Array](c, "fragments").All() {
		if _, err := p.refs.AppendRead(field, value.(string)); err != nil {
			c.Fatal(err)
		}
	}
	opts := testvec.Arg[*jsonx.Object](c, 1)
	options := WriteOptions{GenerateID: fixedID, IncludeThoughts: opts.Field("includeThoughts") == true}
	if id, ok := opts.String("id"); ok {
		options.ID = &id
	}
	if suffix, ok := opts.String("parseToolArgumentsSuffix"); ok {
		options.ParseToolArguments = func(text string) (jsonx.Value, error) { return jsonx.Parse(jsonx.Concat(text, suffix)) }
	}
	records := probeInput(p, testvec.Arg[*testvec.Stream](c, 0), translatetest.Record)
	take, _ := jsonx.ReadSafeInteger(c.Field("take"))
	for frame, err := range WriteEvents(records, p, options) {
		if err != nil {
			p.out.Err = testvec.ErrorOf(err)
			break
		}
		if frame.Done {
			c.Fatal("unexpected done frame")
		}
		p.out.Items = append(p.out.Items, jsonx.NewObject(jsonx.M("type", "event"), jsonx.M("event", frame.Event)))
		if int64(len(p.out.Items)) == take {
			break
		}
	}
	p.check(c, c.Raw)
	c.Diff("sidecars", c.Raw.Field("sidecars"), p.turns)
	c.Diff("fragmentPlacements", c.Raw.Field("fragmentPlacements"), p.fragmentPlacements())
}
