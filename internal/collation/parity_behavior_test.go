package collation

import (
	"testing"
)

func TestCaseSensitivityCompatibility(t *testing.T) {
	for _, pair := range [][2]string{{"a", "ａ"}, {"A", "Ａ"}, {"あ", "ア"}, {"a", "ⓐ"}, {"a", "ª"}} {
		if CompareWith(pair[0], pair[1], false, "case") != 0 {
			t.Error(pair)
		}
	}
}
