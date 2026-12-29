package anthropicmessages

import (
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

func registerRoundtripVectors(handlers testvec.Handlers) {
	handlers["messagesTurnDigestMaterialV1"] = testDigestMaterial
	handlers["computeAnthropicMessagesTurnDigest"] = func(c *testvec.Case) { c.Check(computeDigest(c.Arg(0))) }
	handlers["verifyAnthropicMessagesTurnDigest"] = func(c *testvec.Case) {
		c.Check(Source.Recognition().VerifyTurnDigest(c.Arg(0), testvec.Arg[[]byte](c, 1), testvec.IntArg(c, 2)))
	}
	handlers["createAnthropicMessagesSidecarBlock"] = func(c *testvec.Case) {
		c.Check(sidecarBlock(testvec.Arg[string](c, 0)), nil)
	}
	handlers["findAnthropicMessagesSidecarOccurrences"] = func(c *testvec.Case) {
		carriers, err := Source.Recognition().Inspect(c.Arg(0))
		result := jsonx.NewArray()
		for _, carrier := range carriers {
			visible, e := carrier.WithoutSidecar()
			if e != nil {
				c.Check(nil, e)
				return
			}
			result.Append(jsonx.NewObject(jsonx.M("data", carrier.Data), jsonx.M("withoutSidecar", visible)))
		}
		c.Check(result, err)
	}
	handlers["collectAnthropicMessagesReplayContents"] = func(c *testvec.Case) {
		contents, err := Source.Recognition().CollectCandidates(c.Arg(0))
		c.Check(jsonx.NewArray(contents...), err)
	}
	handlers["collectAnthropicMessagesTextPlacements"] = testTextPlacements
}

func testDigestMaterial(c *testvec.Case) {
	turn, version := c.Arg(0), testvec.IntArg(c, 1)
	material, err := turnMaterial(turn, version)
	if err != nil {
		c.Check(nil, err)
		return
	}
	text, err := jsonx.Encode(material)
	if err != nil {
		c.Fatal(err)
	}
	current, err := computeDigest(turn)
	if err != nil {
		c.Fatal(err)
	}
	matches, err := Source.Recognition().VerifyTurnDigest(turn, current, version)
	c.Check(jsonx.NewObject(
		jsonx.M("material", string(text)), jsonx.M("digest", roundtrip.HashContent(string(text))),
		jsonx.M("matchesCurrent", matches),
	), err)
}

func testTextPlacements(c *testvec.Case) {
	turn := testvec.Arg[*jsonx.Array](c, 0)
	placements, err := textPlacements(turn)
	result := jsonx.NewArray()
	for i, value := range turn.All() {
		blocks, _ := value.(*jsonx.Object).Array("content")
		for j, block := range blocks.All() {
			for field, placement := range placements[block.(*jsonx.Object)] {
				result.Append(jsonx.NewObject(
					jsonx.M("item", jsonx.Int(int64(i))), jsonx.M("part", jsonx.Int(int64(j))),
					jsonx.M("field", field), jsonx.M("enclosingText", placement.EnclosingText),
					jsonx.M("offset", jsonx.Int(int64(placement.Offset))),
				))
			}
		}
	}
	c.Check(result, err)
}

func TestCarrierIdentity(t *testing.T) {
	t.Parallel()
	first, second := sidecarBlock("a"), sidecarBlock("b")
	content := jsonx.NewArray(first, second)
	message := jsonx.NewObject(jsonx.M("content", content))
	other := jsonx.NewObject(jsonx.M("content", "x"))
	turn := jsonx.NewArray(message, other)
	carriers, err := Source.Recognition().Inspect(turn)
	if err != nil || len(carriers) != 2 {
		t.Fatalf("got %d carriers, err = %v", len(carriers), err)
	}
	for i, carrier := range carriers {
		value, err := carrier.WithoutSidecar()
		if err != nil {
			t.Fatal(err)
		}
		visible := value.(*jsonx.Array)
		blocks, _ := visible.At(0).(*jsonx.Object).Array("content")
		if visible.At(1) != other || blocks.Len() != 1 || blocks.At(0) != content.At(1-i) {
			t.Errorf("removing carrier %d changed another message or block", i)
		}
	}
	if turn.At(0) != message || message.Field("content") != content || content.Len() != 2 || content.At(0) != first || content.At(1) != second {
		t.Error("turn changed during inspection")
	}
}

func parsedObject(t *testing.T, raw string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v.(*jsonx.Object)
}

func checkError(t *testing.T, err error, kind, message string) {
	t.Helper()
	if err == nil || testvec.ErrorName(err) != kind || err.Error() != message {
		t.Fatalf("want %s %q, got %T %v", kind, message, err, err)
	}
}

func TestSidecarIncompleteBlocks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ block, hash, candidate string }{
		{`{"type":"text"}`, "5141e1a145fd42c0", ""},
		{`{"type":"text","text":null}`, "d73a846f49970e37", ""},
		{`{"type":"thinking"}`, "", ""},
		{`{"type":"thinking","thinking":null}`, "", ""},
		{`{"type":"thinking","thinking":7}`, "", "7"},
		{`{}`, "a89ecafd62b1d293", ""},
	} {
		t.Run(tc.block, func(t *testing.T) {
			t.Parallel()
			turn := jsonx.NewArray(parsedObject(t, `{"role":"assistant","content":[`+tc.block+`]}`))
			digest, err := computeDigest(turn)
			if err != nil {
				t.Fatal(err)
			}
			if tc.hash != "" {
				expected, _ := jsonx.DecodeHex(tc.hash)
				if !slices.Equal(digest, expected) {
					t.Fatalf("digest %x", digest)
				}
			}
			ok, err := Source.Recognition().VerifyTurnDigest(turn, digest, roundtrip.SidecarVersion)
			if !ok || err != nil {
				t.Fatalf("verify: %v, %v", ok, err)
			}
			candidates, err := Source.Recognition().CollectCandidates(turn)
			if err != nil || (tc.block != "{}" && !slices.Equal(candidates, []any{tc.candidate})) {
				t.Fatalf("candidates %v, %v", candidates, err)
			}
		})
	}
}

func TestSidecarMalformedContent(t *testing.T) {
	t.Parallel()
	const nullType = "Cannot read properties of null (reading 'type')"
	const cited = "Cannot read properties of null (reading 'cited_text')"
	for _, tc := range []struct{ content, digest, candidates string }{
		{"null", "parts is not iterable", "parts is not iterable"},
		{`[{"type":"text","text":"","citations":[null]},null]`, nullType, nullType},
		{`[{"type":"tool_use","input":null},null]`, nullType, nullType},
		{"{}", "parts is not iterable", "parts is not iterable"},
		{`[{"type":"text","text":"x","citations":[null]}]`, cited, cited},
		{`[{"type":"text","text":"x","citations":{}}]`, "block.citations?.map is not a function", "object is not iterable (cannot read property Symbol(Symbol.iterator))"},
	} {
		t.Run(tc.content, func(t *testing.T) {
			t.Parallel()
			turn := jsonx.NewArray(parsedObject(t, `{"role":"assistant","content":`+tc.content+`}`))
			_, err := computeDigest(turn)
			checkError(t, err, "TypeError", tc.digest)
			_, err = Source.Recognition().CollectCandidates(turn)
			checkError(t, err, "TypeError", tc.candidates)
		})
	}
}

func TestSidecarMessageShape(t *testing.T) {
	t.Parallel()
	const missing = "Cannot read properties of null (reading 'content')"
	for _, value := range []jsonx.Value{nil, jsonx.Int(1)} {
		turn := jsonx.NewArray(value)
		carriers, inspectErr := Source.Recognition().Inspect(turn)
		placements, placementErr := textPlacements(turn)
		want := "parts is not iterable"
		if value == nil {
			want = missing
			checkError(t, inspectErr, "TypeError", missing)
			checkError(t, placementErr, "TypeError", missing)
		} else if inspectErr != nil || placementErr != nil || len(carriers) != 0 || len(placements) != 0 {
			t.Fatalf("carriers %v %v, placements %v %v", carriers, inspectErr, placements, placementErr)
		}
		_, err := computeDigest(turn)
		checkError(t, err, "TypeError", want)
		_, err = Source.Recognition().CollectCandidates(turn)
		checkError(t, err, "TypeError", want)
	}
}

func TestSidecarTextCoercion(t *testing.T) {
	t.Parallel()
	a, b, c := textBlock(jsonx.Int(123)), textBlock("x"), textBlock(jsonx.Undefined)
	turn := jsonx.NewArray(jsonx.NewObject(jsonx.M("content", jsonx.NewArray(a, b, c))))
	got, err := Source.Recognition().CollectCandidates(turn)
	if err != nil || !slices.Equal(got, []any{"123x"}) {
		t.Fatalf("candidates %v, %v", got, err)
	}
	placements, err := textPlacements(turn)
	if err != nil || placements[c]["text"].EnclosingText != "123xundefined" || placements[c]["text"].Offset != 4 {
		t.Fatalf("placements %v, %v", placements, err)
	}
}

func TestDigestTypeKeys(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ blocks, digest string }{
		{`[{},{"type":"text","text":"x"}]`, "dfcc93e035ed4bc9"},
		{`[{},{"type":"thinking","thinking":"x"}]`, "5e1febdd20671803"},
		{`[{"type":null}]`, "30e49cb11e2966f4"},
	} {
		turn := jsonx.NewArray(parsedObject(t, `{"role":"assistant","content":`+tc.blocks+`}`))
		got, err := computeDigest(turn)
		want, _ := jsonx.DecodeHex(tc.digest)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s digest %x, %v", tc.blocks, got, err)
		}
	}
}
