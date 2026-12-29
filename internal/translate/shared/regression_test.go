package shared_test

import (
	"errors"
	str "strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func TestCompleteJSONObjectParseDepth(t *testing.T) {
	text := "{\"a\":" + str.Repeat("[", 5000) + "9007199254740993" + str.Repeat("]", 5000) + "}"
	ok, err := shared.IsCompleteJSONObject(text)
	if _, isRange := errors.AsType[*jsonx.RangeError](err); ok || !isRange || err.Error() != "Maximum call stack size exceeded" {
		t.Fatal(ok, err)
	}
}

func TestSchemeSigmaBeforeCasedLetter(t *testing.T) {
	marks := str.Repeat("'", 31)
	if got := shared.URLScheme("AΣ" + marks + "A:"); got != "aσ"+marks+"a" {
		t.Fatal(got)
	}
}

func TestDocumentImageUndefinedTransformation(t *testing.T) {
	transformations := jsonx.NewObject()
	transformations.Define("oversized_image", jsonx.Undefined)
	image, err := shared.DocumentImage(jsonx.NewObject(jsonx.M("transformations", transformations), jsonx.M("image", "x")))
	if err != nil || image != "x" {
		t.Fatal(image, err)
	}
}

func TestCopyStopStringIterator(t *testing.T) {
	lone := jsonx.FromUTF16([]uint16{0xd800})
	items, err := shared.CopyStop("😺x"+lone, "settings.stop")
	if err != nil || items.Len() != 3 || items.At(0) != "😺" || items.At(1) != "x" || items.At(2) != lone {
		t.Fatal(items, err)
	}
}
