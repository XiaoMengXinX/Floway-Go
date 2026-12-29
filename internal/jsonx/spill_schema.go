package jsonx

import (
	"context"
	"io"
)

// SpillSchema allows external storage at selected string fields. A node can
// describe more than one JSON shape, such as a string or an array of parts.
type SpillSchema struct {
	Text   bool
	Items  *SpillSchema
	Fields map[string]*SpillSchema
}

func (s *SpillSchema) Field(key string) *SpillSchema {
	if s == nil {
		return nil
	}
	return s.Fields[key]
}

func (s *SpillSchema) Item() *SpillSchema {
	if s == nil {
		return nil
	}
	return s.Items
}

func (s *SpillSchema) AllowsText() bool { return s != nil && s.Text }

// TextHasher consumes the logical text, including the encoded form of binary blobs.
type TextHasher interface {
	UpdateBytes([]byte) error
	UpdateUTF8(string) error
	Digest() string
}

type SpillOptions struct {
	Store interface {
		PutStream(context.Context, string, io.Reader) error
	}
	AllocateFileKey func(BlobEncoding) (string, error)
	Schema          *SpillSchema
	NewTextHasher   func() TextHasher
	ThresholdBytes  *int
}
