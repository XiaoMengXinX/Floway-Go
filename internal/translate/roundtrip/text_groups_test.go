package roundtrip_test

import (
	"encoding/hex"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

func wireText(part *jsonx.Object) (roundtrip.ChannelText, bool) {
	return roundtrip.ChannelText{Channel: "text", Field: "text", Text: part.Field("text")}, true
}

func TestWireTextGroups(t *testing.T) {
	t.Parallel()
	missing := jsonx.NewObject(jsonx.M("type", "text"))
	parts := jsonx.NewArray(missing, jsonx.NewObject(jsonx.M("text", nil)), jsonx.NewObject(jsonx.M("text", "😀")), jsonx.NewObject(jsonx.M("text", jsonx.Int(1))))
	groups, err := roundtrip.GroupWireTexts(parts, wireText)
	if err != nil || len(groups) != 1 || groups[0].Text != "undefinednull😀1" ||
		groups[0].Fields[0].Part != missing || groups[0].Fields[3].Offset != 15 {
		t.Errorf("digest groups = %v, %v", groups, err)
	}
	candidates, err := roundtrip.GroupWireTextValues(parts, wireText)
	if err != nil || len(candidates) != 1 || candidates[0].Text != "😀1" {
		t.Errorf("candidates = %v, %v", candidates, err)
	}
	candidates, err = roundtrip.GroupWireTextValues(jsonx.NewArray(missing), wireText)
	if err != nil || len(candidates) != 1 || candidates[0].Text != "" {
		t.Errorf("missing text candidates = %v, %v", candidates, err)
	}
}

func TestWireGroupConversionErrors(t *testing.T) {
	t.Parallel()
	bad := jsonx.NewObject(jsonx.M("toString", jsonx.Int(1)))
	parts := jsonx.NewArray(jsonx.NewObject(jsonx.M("text", bad)))
	_, digestErr := roundtrip.GroupWireTexts(parts, wireText)
	_, candidateErr := roundtrip.GroupWireTextValues(parts, wireText)
	for _, err := range []error{digestErr, candidateErr} {
		if testvec.ErrorName(err) != "TypeError" || err.Error() != "Cannot convert object to primitive value" {
			t.Errorf("conversion error = %v", err)
		}
	}
}

func TestMissingMaterialType(t *testing.T) {
	t.Parallel()
	content := roundtrip.GroupMaterials([]*jsonx.Object{jsonx.NewObject()}, nil)
	if key := content.At(0).(*jsonx.Array).At(0); key != jsonx.Undefined {
		t.Fatalf("bucket = %v", key)
	}
	message := jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("content", content))
	digest, err := roundtrip.DigestMaterial(roundtrip.GroupMaterials([]*jsonx.Object{message}, nil))
	if err != nil || hex.EncodeToString(digest) != "5bf4a7c2774add9a" {
		t.Errorf("digest = %x, %v", digest, err)
	}
}
