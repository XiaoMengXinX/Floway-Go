package pipeline

import "testing"

func TestHeaderUnicode18(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ name, lower string }{
		{"\ua7dd\ua7e2\uab6c\uab6d", "\u0277\u027c\uab4b\uab4c"},
		{"\U0001df40\U0001df4d\U0001df7e", "\U0001df41\U0001df4e\U0001df7f"},
		{"AΣ\u0558B", "aσ\u0558b"},
		{"A\u0558Σ", "a\u0558ς"},
		{"\u0558Σ", "\u0558σ"},
		{"\U0001df90Σ", "\U0001df90ς"},
		{"AΣ\U00010ec9B", "aσ\U00010ec9b"},
	} {
		headers := Headers{Plain(test.name, "y")}
		if !headers.Has(test.lower) {
			t.Errorf("%q does not match %q", test.name, test.lower)
		}
	}
}
