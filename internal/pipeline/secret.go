package pipeline

import (
	"fmt"
	"io"
	"log/slog"
	"reflect"
)

const redacted = "[REDACTED]"

// Secret holds a value that must not appear in logs, dumps or error texts. It
// renders as [REDACTED] everywhere; only Reveal gives the value. Two Secrets are
// equal only if one is a copy of the other. The zero Secret holds the zero T.
type Secret[T any] struct{ box *secretBox[T] }

type secretBox[T any] struct {
	value T
	_     byte // Distinct addresses even for zero-size payloads.
}

// NewSecret wraps value.
func NewSecret[T any](value T) Secret[T] { return Secret[T]{&secretBox[T]{value: value}} }

// Reveal returns the wrapped value.
func (s Secret[T]) Reveal() T {
	if s.box == nil {
		var zero T
		return zero
	}
	return s.box.value
}

func (s Secret[T]) reveal() any { return s.Reveal() }

func (Secret[T]) String() string { return redacted }

// Format covers every verb, including %#v and %x.
func (Secret[T]) Format(f fmt.State, _ rune) { io.WriteString(f, redacted) }

func (Secret[T]) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

func (Secret[T]) LogValue() slog.Value { return slog.StringValue(redacted) }

type anySecret interface{ reveal() any }

// Embedding a Secret promotes reveal, but does not make the wrapper a Secret.
func isSecretType(t reflect.Type) bool {
	return t.Kind() == reflect.Struct && t.Implements(reflect.TypeFor[anySecret]()) &&
		t.NumField() == 1 && !t.Field(0).Anonymous
}

// IsSecret reports whether v is a Secret of any type.
func IsSecret(v any) bool {
	if _, ok := v.(anySecret); !ok || nilPointer(v) {
		return false
	}
	return isSecretType(reflect.Indirect(reflect.ValueOf(v)).Type())
}

// UnwrapSecret removes one layer of Secret from v, or returns v unchanged.
func UnwrapSecret(v any) any {
	if nilPointer(v) {
		return nil
	}
	if IsSecret(v) {
		return v.(anySecret).reveal()
	}
	return v
}
