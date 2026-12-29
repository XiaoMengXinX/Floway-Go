package roundtrip_test

import (
	"bytes"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func array(value any) *jsonx.Array {
	array, _ := value.(*jsonx.Array)
	return array
}

func number(i int) jsonx.Value { return jsonx.Int(int64(i)) }

func hashes(value any) [][]byte {
	array, ok := value.(*jsonx.Array)
	if !ok {
		return nil
	}
	hashes := [][]byte{}
	for _, hash := range array.All() {
		hashes = append(hashes, hash.([]byte))
	}
	return hashes
}

// channelOf is the projection of the text group vectors: channel=ch, field=text.
func channelOf(part *jsonx.Object) (roundtrip.ChannelText, bool) {
	text, ok := part.Text("text")
	channel, _ := part.String("ch")
	return roundtrip.ChannelText{Channel: channel, Field: "text", Text: text}, ok
}

func placementValue(p roundtrip.TextPlacement) any {
	return jsonx.NewObject(jsonx.M("enclosingText", p.EnclosingText), jsonx.M("offset", number(p.Offset)))
}

// Map entries are given as they are built, in order.
func mapValue(entries ...[2]any) any { return &testvec.Map{Entries: entries} }

// versionedMaterial is the projector of the digest vectors.
var versionedMaterial = roundtrip.MaterialFunc(func(turn jsonx.Value, version int) (jsonx.Value, error) {
	material := jsonx.NewObject()
	if version == 1 {
		material.Set("v", number(1))
	}
	material.Set("c", turn.(*jsonx.Object).Field("c"))
	return material, nil
})

func TestVectors(t *testing.T) {
	t.Parallel()
	markers := translatetest.Markers(testvec.Markers{
		// Keeps members with this value, which the decoder would drop.
		"$undefined": func(d *testvec.Decoder, _ *jsonx.Object) (any, error) {
			if d.Expected {
				return jsonx.Undefined, nil
			}
			return ir.Missing, nil
		},
	})
	testvec.RunWith(t, testvec.Options{Markers: markers, Parallel: true}, testvec.Handlers{
		"hashRoundTripContent": func(c *testvec.Case) {
			c.Check(roundtrip.HashContent(testvec.Arg[string](c, 0)), nil)
		},
		"computeRoundTripTurnDigest": func(c *testvec.Case) { c.Check(roundtrip.DigestMaterial(c.Arg(0))) },
		"verifyRoundTripTurnDigest": func(c *testvec.Case) {
			c.Check(roundtrip.VerifyMaterial(c.Arg(0), testvec.Arg[[]byte](c, 1)))
		},
		"createTurnDigestComputer": func(c *testvec.Case) { c.Check(versionedMaterial.ComputeTurnDigest(c.Arg(0))) },
		"createTurnDigestVerifier": func(c *testvec.Case) {
			c.Check(versionedMaterial.VerifyTurnDigest(c.Arg(0), testvec.Arg[[]byte](c, 1), testvec.IntArg(c, 2)))
		},
		"replayMaterialsByType": func(c *testvec.Case) {
			var bucketOf func(*jsonx.Object) jsonx.Value
			if name, _ := c.Raw.String("name"); name == "bucket by k" {
				bucketOf = func(material *jsonx.Object) jsonx.Value {
					return material.Field("k")
				}
			}
			c.Check(roundtrip.GroupMaterials(translatetest.Objects(c.Arg(0)), bucketOf), nil)
		},

		"tagContentReferences":      func(c *testvec.Case) { c.Check(roundtrip.TagContentReferences(c.Arg(0)), nil) },
		"untagContentReferences":    func(c *testvec.Case) { c.Check(roundtrip.UntagContentReferences(c.Arg(0))) },
		"isSupportedSidecarVersion": func(c *testvec.Case) { c.Check(roundtrip.ReadVersion(c.Arg(0)), nil) },
		"decodeRoundTripSidecar": func(c *testvec.Case) {
			codec := &translatetest.HandleCodec{}
			if payload := c.Arg(1); payload != ir.Missing {
				codec.Payloads = map[string]jsonx.Value{"sidecar": payload}
			}
			decoded, err := roundtrip.DecodeSidecar(codec, roundtrip.Protocol(testvec.Arg[string](c, 0)), "sidecar")
			if decoded == nil {
				c.Check(jsonx.Undefined, err)
				return
			}
			c.Check(testvec.AnyOrder(decoded), err)
		},
		"sidecarCodec": testSidecarCodec,

		"provenanceSpanForAppend": func(c *testvec.Case) {
			var provenance roundtrip.Provenance
			span, err := provenance.Append(testvec.Arg[string](c, 0), testvec.Arg[string](c, 1), translatetest.FragmentIDs(c.Arg(2)))
			value := jsonx.NewObject(jsonx.M("start", number(span.Start)), jsonx.M("endExclusive", number(span.EndExclusive)))
			if span.FragmentIDs != nil {
				value.Set("textFragmentIds", translatetest.FragmentIDsValue(span.FragmentIDs))
			}
			c.Check(value, err)
		},
		"replayTextProvenance": func(c *testvec.Case) {
			var spans []roundtrip.ProvenanceSpan
			for _, span := range translatetest.Objects(c.Arg(1)) {
				start, _ := jsonx.ReadSafeInteger(span.Field("start"))
				end, _ := jsonx.ReadSafeInteger(span.Field("endExclusive"))
				spans = append(spans, roundtrip.ProvenanceSpan{
					Start: int(start), EndExclusive: int(end), FragmentIDs: translatetest.FragmentIDs(span.Field("textFragmentIds")),
				})
			}
			calls := jsonx.NewArray()
			err := roundtrip.ReplaySpans(testvec.Arg[string](c, 0), spans, func(text string, ids []int) error {
				call := jsonx.NewArray(text)
				if ids != nil {
					call.Append(translatetest.FragmentIDsValue(ids))
				}
				calls.Append(call)
				return nil
			})
			c.Check(calls, err)
			if c.Raw.Has("calls") {
				c.Diff("calls", c.Raw.Field("calls"), calls)
			}
		},

		"collectTextGroups": func(c *testvec.Case) {
			parts := c.Arg(0).(*jsonx.Array)
			var entries [][2]any
			for _, group := range roundtrip.GroupTexts(parts, channelOf) {
				fields := jsonx.NewArray()
				for _, field := range group.Fields {
					fields.Append(jsonx.NewObject(
						jsonx.M("part", number(slices.Index(parts.Items(), jsonx.Value(field.Part)))), jsonx.M("field", field.Field), jsonx.M("offset", number(field.Offset)),
					))
				}
				entries = append(entries, [2]any{group.Channel, jsonx.NewObject(jsonx.M("text", group.Text), jsonx.M("fields", fields))})
			}
			c.Check(mapValue(entries...), nil)
		},
		"collectTextValueGroups": func(c *testvec.Case) {
			var entries [][2]any
			for _, content := range roundtrip.GroupTextValues(c.Arg(0).(*jsonx.Array), channelOf) {
				entries = append(entries, [2]any{content.Channel, content.Text})
			}
			c.Check(mapValue(entries...), nil)
		},
		"collectTextPlacementIndex": func(c *testvec.Case) {
			parts := c.Arg(0).(*jsonx.Array)
			placements := roundtrip.TextPlacements{}
			placements.Add(roundtrip.GroupTexts(parts, channelOf))
			result := jsonx.NewArray()
			for _, part := range parts.All() {
				fields, ok := placements[part.(*jsonx.Object)]
				if !ok {
					result.Append(nil)
					continue
				}
				var entries [][2]any
				for field, placement := range fields {
					entries = append(entries, [2]any{field, placementValue(placement)})
				}
				result.Append(mapValue(entries...))
			}
			c.Check(result, nil)
		},

		"createReferenceBuilder": testReferenceBuilder,
		"referenceAssistantTurn": testReferenceTurn,
		"restoreAssistantTurn": func(c *testvec.Case) {
			value, err := roundtrip.RestoreReferences(t.Context(), roundtrip.Protocol(testvec.Arg[string](c, 0)),
				array(c.Arg(1)).Items(), c.Arg(2), hashes(c.Arg(3)), translatetest.NewStore(c))
			if errors.Is(err, roundtrip.ErrMissingReference) {
				c.Check(jsonx.NewObject(jsonx.M("ok", false), jsonx.M("reason", "missing-reference")), nil)
				return
			}
			c.Check(jsonx.NewObject(jsonx.M("ok", true), jsonx.M("value", value)), err)
		},
		"roundTripAssistantTurn": func(c *testvec.Case) {
			source := testvec.Arg[string](c, 0)
			native, ok, err := roundtrip.RestoreTurn(t.Context(), roundtrip.Protocol(source), roundtrip.Protocol(testvec.Arg[string](c, 1)),
				c.Arg(2), translatetest.NewSignedCodec(testvec.Arg[string](c, 3)), recognitions[source], translatetest.NewStore(c))
			if !ok {
				native = jsonx.Undefined
			}
			c.Check(native, err)
		},
	})
}

func testSidecarCodec(c *testvec.Case) {
	codec := translatetest.NewSignedCodec(testvec.Arg[string](c, 0))
	decode := func(encoded string) any {
		decoded, ok, err := codec.Decode(encoded)
		if err != nil {
			c.Fatal(err)
		}
		if !ok {
			return jsonx.Undefined
		}
		return decoded
	}
	if symbol, _ := c.Raw.String("symbol"); symbol == "sidecarCodec.decode" {
		c.Check(decode(testvec.Arg[string](c, 1)), nil)
		return
	}
	want, _ := c.Raw.Object("result")
	encoded, err := codec.Encode(c.Arg(1))
	if err != nil {
		c.Fatal(err)
	}
	c.Diff("encoded", want.Field("encoded"), encoded)
	c.Diff("decoded", want.Field("decoded"), decode(encoded))

	envelope := jsonx.NewObject(jsonx.M("domain", number(0)), jsonx.M("payload", c.Arg(1)))
	got := hex.EncodeToString(translatetest.EncodeCBOR(envelope))
	cborHex, _ := want.String("cborHex")
	if prefix, truncated := strings.CutSuffix(cborHex, "…"); truncated {
		cborHex, got = prefix, got[:len(prefix)]
	}
	if got != cborHex {
		c.Errorf("CBOR: got %s, want %s", got, cborHex)
	}
}

// script runs the steps of the reference builder vectors.
type script struct {
	builder *roundtrip.ReferenceBuilder
	fields  []jsonx.Value // *roundtrip.ReadField or *roundtrip.EmittedField
}

func (s *script) step(step *jsonx.Array) (any, error) {
	kind, _ := step.At(1).(string)
	index, _ := jsonx.ReadSafeInteger(step.At(1))
	switch step.At(0) {
	case "read":
		s.fields = append(s.fields, roundtrip.NewReadField(roundtrip.FieldKind(kind)))
		return len(s.fields) - 1, nil
	case "emit":
		s.fields = append(s.fields, s.builder.NewEmittedField(roundtrip.FieldKind(kind)))
		return len(s.fields) - 1, nil
	case "appendRead":
		return s.builder.AppendRead(s.fields[index].(*roundtrip.ReadField), step.At(2))
	case "appendEmit":
		var ids []int
		if step.Len() > 3 {
			ids = translatetest.FragmentIDs(step.At(3))
		}
		return nil, s.builder.AppendEmitted(s.fields[index].(*roundtrip.EmittedField), step.At(2).(string), ids)
	case "invalidate":
		s.fields[index].(*roundtrip.ReadField).Invalidate()
		return nil, nil
	}
	return nil, errors.New("unknown step")
}

func testReferenceBuilder(c *testvec.Case) {
	s := &script{builder: roundtrip.NewReferenceBuilder()}
	want, _ := c.Raw.Object("result")
	steps, _ := want.Array("steps")
	for i, step := range array(c.Arg(0)).All() {
		result, err := s.step(step.(*jsonx.Array))
		if err != nil {
			result = jsonx.NewObject(jsonx.M("$error", jsonx.NewObject(
				jsonx.M("name", testvec.ErrorName(err)), jsonx.M("message", err.Error()))))
			if text, _ := jsonx.Encode(result); string(text) != encode(steps.At(i)) {
				c.Errorf("step %d: got %s, want %s", i, text, encode(steps.At(i)))
			}
			continue
		}
		c.Diff("step", steps.At(i), result)
	}
	c.Diff("fragments", want.Field("fragments"), s.builder.Fragments())

	placements := jsonx.NewArray()
	for id := range s.builder.Fragments() {
		if p, ok := s.builder.Placement(id); ok {
			placements.Append(jsonx.NewArray(number(id), jsonx.NewObject(
				jsonx.M("emittedFieldId", number(p.FieldID)), jsonx.M("start", number(p.Start)), jsonx.M("endExclusive", number(p.EndExclusive)))))
		}
	}
	c.Diff("placements", want.Field("placements"), testvec.AnyOrder(placements))

	fields := jsonx.NewArray()
	for _, field := range s.fields {
		switch field := field.(type) {
		case *roundtrip.ReadField:
			fields.Append(jsonx.NewObject(
				jsonx.M("phase", "read"), jsonx.M("kind", string(field.Kind)), jsonx.M("valid", field.IsValid()), jsonx.M("text", field.Text()),
				jsonx.M("textFragmentIds", translatetest.FragmentIDsValue(append([]int{}, field.FragmentIDs()...)))))
		case *roundtrip.EmittedField:
			fields.Append(jsonx.NewObject(
				jsonx.M("phase", "emitted"), jsonx.M("kind", string(field.Kind)), jsonx.M("emittedFieldId", number(field.ID())), jsonx.M("text", field.Text())))
		}
	}
	c.Diff("fields", want.Field("fields"), testvec.AnyOrder(fields))
}

func encode(value jsonx.Value) string {
	text, _ := jsonx.Encode(value)
	return string(text)
}

// state builds a state tree whose leaves are given as {"$field": n} and whose
// holes are null.
func (s *script) state(value jsonx.Value) jsonx.Value {
	switch value := value.(type) {
	case *jsonx.Array:
		states := jsonx.NewArray()
		for i, item := range value.All() {
			if item != nil {
				roundtrip.SetElement(states, i, s.state(item))
			}
		}
		return states
	case *jsonx.Object:
		if n, ok := value.Number("$field"); ok {
			return s.fields[int(n.Float64())]
		}
		states := jsonx.NewObject()
		for key, item := range value.All() {
			states.Set(key, s.state(item))
		}
		return states
	}
	return value
}

// rawJSON parses the text of a $json argument without decoding markers in it.
func rawJSON(c *testvec.Case, i int) jsonx.Value {
	args, _ := c.Raw.Array("args")
	marker, _ := args.At(i).(*jsonx.Object)
	text, _ := marker.String("$json")
	value, err := jsonx.Parse(text)
	if err != nil {
		c.Fatal(err)
	}
	return value
}

func testReferenceTurn(c *testvec.Case) {
	s := &script{builder: roundtrip.NewReferenceBuilder()}
	for _, step := range array(c.Arg(2)).All() {
		if _, err := s.step(step.(*jsonx.Array)); err != nil {
			c.Fatal(err)
		}
	}
	turn, sourceTurn := c.Arg(1), c.Arg(4)
	before := encode(turn)

	textPlacements := roundtrip.TextPlacements{}
	if rule, ok := c.Arg(6).(*jsonx.Object); ok {
		path, _ := rule.Array("parts")
		kind, _ := rule.String("type")
		field, _ := rule.String("field")
		parts := sourceTurn
		for _, key := range path.All() {
			if index, ok := jsonx.ReadSafeInteger(key); ok {
				parts = parts.(*jsonx.Array).At(int(index))
			} else {
				parts = parts.(*jsonx.Object).Field(key.(string))
			}
		}
		textPlacements.Add(roundtrip.GroupTexts(parts.(*jsonx.Array), func(part *jsonx.Object) (roundtrip.ChannelText, bool) {
			partType, _ := part.String("type")
			return roundtrip.ChannelText{Channel: "group", Field: field, Text: part.Field(field)}, partType == kind
		}))
	}
	placements, err := roundtrip.EmittedFieldPlacements(sourceTurn, s.state(rawJSON(c, 5)), textPlacements)
	if err != nil {
		c.Fatal(err)
	}
	if c.Raw.Has("placements") {
		want := map[int]any{}
		for _, entry := range array(c.Field("placements")).All() {
			id, _ := jsonx.ReadSafeInteger(entry.(*jsonx.Array).At(0))
			want[int(id)] = entry.(*jsonx.Array).At(1)
		}
		if len(want) != len(placements) {
			c.Errorf("got placements for %d fields, want %d", len(placements), len(want))
		}
		for id, placement := range placements {
			if diff := testvec.Diff(want[id], placementValue(placement)); diff != "" {
				c.Errorf("placement of field %d: %s", id, diff)
			}
		}
	}

	targetTurn, contentHashes, err := roundtrip.ReferenceTurn(turn, s.state(rawJSON(c, 3)), s.builder, placements)
	result := jsonx.NewObject(jsonx.M("targetTurn", targetTurn))
	if contentHashes != nil {
		values := jsonx.NewArray()
		for _, hash := range contentHashes {
			values.Append(bytes.Clone(hash))
		}
		result.Set("referencedContentHashes", values)
	}
	c.Check(result, err)
	if encode(turn) != before {
		c.Error("the native turn was modified")
	}
}
