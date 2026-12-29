package pricing

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestRawNumberSelector(t *testing.T) {
	n, err := jsonx.RawNumber("9007199254740993")
	if err != nil {
		t.Fatal(err)
	}
	_, err = CanonicalSelector(jsonx.NewObject(jsonx.M("inputTokens", n)))
	if err == nil || err.Error() != "pricing selector inputTokens has unknown fields: rawJSON" {
		t.Fatal(err)
	}
}
