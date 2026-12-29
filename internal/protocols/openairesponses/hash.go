package openairesponses

import (
	"encoding/binary"
	"fmt"
	"math"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// HashCheckpoint represents all content written to a [HashStream] so far. What
// it is depends on the [Hasher]; nil represents no content.
type HashCheckpoint any

// HashStream hashes a sequence of bytes. How the bytes are divided into writes
// does not matter.
type HashStream interface {
	// WriteBytes appends data and must not retain it.
	WriteBytes(data []byte) error
	// WriteBlob appends the text of a blob, preferably without reading it.
	WriteBlob(blob jsonx.BlobRef) error
	// WriteCheckpoint appends the content that a checkpoint represents.
	WriteCheckpoint(checkpoint HashCheckpoint) error
	// Checkpoint and Finalize may be called repeatedly and between writes.
	Checkpoint() HashCheckpoint
	Finalize() string
}

// Hasher creates hash streams.
type Hasher interface {
	// NewStream returns a stream that continues from a checkpoint.
	NewStream(initial HashCheckpoint) HashStream
	Finalize(checkpoint HashCheckpoint) string
}

// WriteValue appends an unambiguous encoding of value to stream. No encoding is
// a prefix of another one. The order of object members does not matter, but the
// text of numbers does, so that 1 and 1.0 differ. A LazyText is encoded like the
// string it represents.
//
// The encoding is part of persisted hashes and must never change.
func WriteValue(stream HashStream, value jsonx.Value) error {
	f := framer{stream: stream}
	f.value(value)
	return f.flush()
}

const (
	tagNull   = 0x00
	tagFalse  = 0x01
	tagTrue   = 0x02
	tagNumber = 0x03 // followed by the length of the text and the text
	tagString = 0x04 // likewise
	tagArray  = 0x05 // followed by the elements and tagEnd
	tagObject = 0x06 // followed by keys and values in order of key and tagEnd
	tagEnd    = 0x07
)

// framer writes encoded values to a stream. It must be flushed in the end. After
// an error, which flush returns, it does nothing.
type framer struct {
	stream HashStream
	buffer []byte
	err    error
}

const framerBufferSize = 4 << 10

func (f *framer) flush() error {
	if f.err == nil && len(f.buffer) > 0 {
		f.err = f.stream.WriteBytes(f.buffer)
	}
	f.buffer = f.buffer[:0]
	return f.err
}

func (f *framer) tag(tag byte) { f.buffer = append(f.buffer, tag) }

// text appends text without a header. Strings are WTF-8 already, which is the
// encoding to hash.
func (f *framer) text(text string) {
	for len(f.buffer)+len(text) > framerBufferSize {
		// Headers may have filled the buffer beyond its nominal size.
		n := max(0, framerBufferSize-len(f.buffer))
		f.buffer = append(f.buffer, text[:n]...)
		text = text[n:]
		f.flush()
	}
	f.buffer = append(f.buffer, text...)
}

func (f *framer) header(tag byte, length int64) {
	f.tag(tag)
	f.buffer = binary.BigEndian.AppendUint64(f.buffer, uint64(length))
}

func (f *framer) checkpoint(checkpoint HashCheckpoint) {
	if f.flush() == nil {
		f.err = f.stream.WriteCheckpoint(checkpoint)
	}
}

func (f *framer) value(value jsonx.Value) {
	switch value := value.(type) {
	case nil:
		f.tag(tagNull)
	case bool:
		if value {
			f.tag(tagTrue)
		} else {
			f.tag(tagFalse)
		}
	case jsonx.Number:
		if number := value.Float64(); !value.IsRaw() && (math.IsInf(number, 0) || math.IsNaN(number)) {
			f.tag(tagNull)
			return
		}
		text := value.String()
		f.header(tagNumber, int64(len(text)))
		f.text(text)
	case string:
		f.string(value)
	case jsonx.LazyText:
		f.lazyText(value)
	case *jsonx.Array:
		f.tag(tagArray)
		for _, item := range value.All() {
			f.value(item)
		}
		f.tag(tagEnd)
	case *jsonx.Object:
		f.object(value, nil, nil)
	default:
		if value != jsonx.Undefined {
			panic(fmt.Sprintf("openairesponses: cannot hash a %T", value))
		}
		f.tag(tagNull)
	}
}

func (f *framer) string(text string) {
	f.header(tagString, int64(len(text)))
	f.text(text)
}

func (f *framer) lazyText(text jsonx.LazyText) {
	const maxSafeInteger = 1<<53 - 1
	var length int64
	for _, chunk := range text.Chunks() {
		chunkLength := int64(len(chunk.Text))
		if chunk.Blob != nil {
			chunkLength = chunk.Blob.TextByteLength
		}
		if chunkLength < 0 || chunkLength > maxSafeInteger {
			f.fail(jsonx.RangeErrorf("Invalid textByteLength in LazyText chunk: %d", chunkLength))
			return
		}
		if length += chunkLength; length > maxSafeInteger {
			f.fail(jsonx.RangeErrorf("Hash-framed string byte length exceeds Number.MAX_SAFE_INTEGER"))
			return
		}
	}
	f.header(tagString, length)
	for _, chunk := range text.Chunks() {
		if chunk.Blob == nil {
			f.text(chunk.Text)
		} else if f.flush() == nil {
			f.err = f.stream.WriteBlob(*chunk.Blob)
		}
	}
}

func (f *framer) fail(err error) {
	if f.err == nil {
		f.err = err
	}
}

// object writes the members for which keep returns true, each with writeValue.
// By default all defined members are kept and written with [framer.value].
func (f *framer) object(object *jsonx.Object, keep func(key string, value jsonx.Value) bool, writeValue func(key string, value jsonx.Value)) {
	f.tag(tagObject)
	keys := object.Keys()
	slices.SortFunc(keys, jsonx.Compare)
	for _, key := range keys {
		value := object.Field(key)
		if value == jsonx.Undefined || keep != nil && !keep(key, value) {
			continue
		}
		f.string(key)
		if writeValue != nil {
			writeValue(key, value)
		} else {
			f.value(value)
		}
	}
	f.tag(tagEnd)
}
