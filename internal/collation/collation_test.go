package collation_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/collation"
)

// The expected orders come from Intl.Collator("en") of Node 26 (ICU 79.1).
func TestCompareOrder(t *testing.T) {
	t.Parallel()
	for _, ordered := range [][]string{
		{"", "\ufffe", "\t", " ", "_", "-", ",", ".", "/", "$", "0", "1.10", "1.5", "10", "2", "a", "A", "á", "ab", "b", "B", "ß", "z", "α", "я", "가", "あ", "中", "文", "\xed\xa0\x80", "\ufffd", "\uffff"},
		{"丁", "七", "上", "不", "开发", "测试"},
		{"apple", "Apple", "banana"},
		{"co-op", "CO-OP", "Codex", "coop"},
	} {
		for i := range ordered {
			for j := range ordered {
				if got, want := collation.Compare(ordered[i], ordered[j]), sign(i-j); got != want {
					t.Errorf("Compare(%+q, %+q) = %d, want %d", ordered[i], ordered[j], got, want)
				}
			}
		}
	}
}

func sign(n int) int { return min(1, max(-1, n)) }

func TestCompareEqual(t *testing.T) {
	t.Parallel()
	for _, pair := range [][2]string{
		{"é", "e\u0301"}, {"a\u0323\u0302", "a\u0302\u0323"}, {"ab", "a\x00b"}, {"a", "\u200da"}, {"\ufeffa", "a"},
	} {
		if got := collation.Compare(pair[0], pair[1]); got != 0 {
			t.Errorf("Compare(%+q, %+q) = %d", pair[0], pair[1], got)
		}
	}
}

func TestCompareNumeric(t *testing.T) {
	t.Parallel()
	nines, power := strings.Repeat("9", 254), "1"+strings.Repeat("0", 254)
	for _, test := range []struct {
		a, b string
		want int
	}{
		{"key-2", "key-10", -1}, {"key-01", "key-1", 0}, {"2", "２", 0}, {"1.5", "1.10", -1}, {"²", "10", 1}, {"-", "0", -1},
		{"99999999999999999999", "100000000000000000000", -1},
		{strings.Repeat("0", 300) + "1", "1", 0},
		{nines, power, 1}, // ICU compares at most 254 digits at once
	} {
		if got := collation.CompareNumeric(test.a, test.b); got != test.want {
			t.Errorf("CompareNumeric(%.30q, %.30q) = %d, want %d", test.a, test.b, got, test.want)
		}
	}
	names := []string{"v1.2.10", "v1.2.9", "v1.2.1"}
	slices.SortFunc(names, collation.CompareNumeric)
	if !slices.Equal(names, []string{"v1.2.1", "v1.2.9", "v1.2.10"}) {
		t.Errorf("got %q", names)
	}
}

func TestCompareWithSensitivity(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		a, b        string
		sensitivity string
		want        int
	}{
		{"a", "A", "base", 0},
		{"a", "A", "accent", 0},
		{"a", "A", "case", -1},
		{"é", "e", "base", 0},
		{"é", "e", "accent", 1},
		{"é", "e", "case", 0},
		{"$", "\ufffd", "variant", -1},
	} {
		if got := collation.CompareWith(test.a, test.b, false, test.sensitivity); got != test.want {
			t.Errorf("CompareWith(%q, %q, %s) = %d, want %d", test.a, test.b, test.sensitivity, got, test.want)
		}
	}
}
