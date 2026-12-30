package pricing

import "testing"

func TestDecimalArithmeticBoundaries(t *testing.T) {
	for _, tc := range []struct{ left, right, sum, product string }{
		{"0001.200", "0.80", "2", "0.96"},
		{"0.0000000000000001", "0.0000000000000001", "0.0000000000000002", "0.00000000000000000000000000000001"},
		{"999999999999999999", "999999999999999999", "1999999999999999998", "999999999999999998000000000000000001"},
		{"0.01", "999999999999999999", "999999999999999999.01", "9999999999999999.99"},
		{"4294967295", "4294967297", "8589934592", "18446744073709551615"},
		{"4294967296", "4294967296", "8589934592", "18446744073709551616"},
		{"0.000", "1e-3", "0.001", "0"},
	} {
		if got, err := AddDecimalStrings(tc.left, tc.right); err != nil || got != tc.sum {
			t.Errorf("%s + %s = %q, %v, want %s", tc.left, tc.right, got, err, tc.sum)
		}
		if got, err := MultiplyDecimalStrings(tc.left, tc.right); err != nil || got != tc.product {
			t.Errorf("%s * %s = %q, %v, want %s", tc.left, tc.right, got, err, tc.product)
		}
	}
}

func TestDecimalPointValidation(t *testing.T) {
	for _, value := range []string{".1", "1.", "1.2.3"} {
		if _, err := AddDecimalStrings(value, "bad"); err == nil || err.Error() != "left decimal must be a decimal string: \""+value+"\"" {
			t.Errorf("left %q: %v", value, err)
		}
	}
}
