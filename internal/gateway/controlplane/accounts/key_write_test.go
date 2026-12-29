package accounts

import (
	"errors"
	"testing"
)

func TestRawKeyUniqueConstraint(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		message   string
		duplicate bool
	}{
		{"UNIQUE constraint failed: api_keys.key", true},
		{"constraint: unique CONSTRAINT failed: API_KEYS.KEY (2067)", true},
		{"UNIQUE constraint failed: api_keys.key_hash", false},
		{"UNIQUE constraint failed: api_keys.key2", false},
		{"UNIQUE constraint failed: api_keys.server_secret", false},
	} {
		if got := isRawKeyUniqueConstraint(errors.New(tc.message)); got != tc.duplicate {
			t.Errorf("%q: got %v, want %v", tc.message, got, tc.duplicate)
		}
	}
}
