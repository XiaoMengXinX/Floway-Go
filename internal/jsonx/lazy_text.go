package jsonx

import (
	"math"
	"regexp"
	"slices"
	"strings"
)

// BlobEncoding says how a stored blob represents its text.
type BlobEncoding string

const (
	// BlobUTF8 stores the text itself.
	BlobUTF8 BlobEncoding = "utf8"
	// BlobBase64Binary stores the bytes whose padded Base64 is the text.
	BlobBase64Binary BlobEncoding = "base64-binary"
)

// BlobRef describes text kept in a [BlobStore].
type BlobRef struct {
	FileKey               string
	Encoding              BlobEncoding
	RawByteLength         int64  // stored bytes
	TextByteLength        int64  // UTF-8 length of the text
	JSONEscapedByteLength int64  // UTF-8 length once JSON-escaped, without quotes
	TextHash              string // optional hash of the logical text
	TextHashPresent       bool   // set when a parsed blob carried a textHash member
}

// LazyChunk is a piece of a [LazyText]: inline text, or a blob if Blob is set.
type LazyChunk struct {
	Text string
	Blob *BlobRef
}

// InlineChunk returns a chunk holding text.
func InlineChunk(text string) LazyChunk { return LazyChunk{Text: text} }

// BlobChunk returns a chunk that refers to stored text.
func BlobChunk(blob BlobRef) LazyChunk { return LazyChunk{Blob: &blob} }

func equalChunk(a, b LazyChunk) bool {
	if a.Blob == nil || b.Blob == nil {
		return a.Blob == b.Blob && a.Text == b.Text
	}
	left, right := *a.Blob, *b.Blob
	return left.FileKey == right.FileKey && left.Encoding == right.Encoding &&
		left.RawByteLength == right.RawByteLength && left.TextByteLength == right.TextByteLength &&
		left.JSONEscapedByteLength == right.JSONEscapedByteLength &&
		left.TextHash == right.TextHash && (left.TextHash != "" || left.TextHashPresent == right.TextHashPresent)
}

// LazyText is an immutable string of which at least one part is a blob. Only
// [NewText] and functions built on it create one. Copies share storage, and ==
// compares identity; use [Equal] to compare content.
type LazyText struct {
	chunks *[]LazyChunk
}

// Chunks returns a snapshot of the normalized chunks and their blob references.
func (t LazyText) Chunks() []LazyChunk {
	chunks := slices.Clone(t.chunkList())
	for i, c := range chunks {
		if c.Blob != nil {
			chunks[i] = BlobChunk(*c.Blob)
		}
	}
	return chunks
}

func (t LazyText) chunkList() []LazyChunk { return *t.chunks }

func (t LazyText) blobs(yield func(*BlobRef) bool) {
	for _, chunk := range *t.chunks {
		if chunk.Blob != nil && !yield(chunk.Blob) {
			return
		}
	}
}

// structure is what serializing a LazyText as a plain object yields.
func (t LazyText) structure() *Object {
	chunks := make([]Value, 0, len(t.chunkList()))
	for _, chunk := range t.chunkList() {
		blob := chunk.Blob
		if blob == nil {
			chunks = append(chunks, NewObject(M("kind", "inline"), M("text", chunk.Text)))
			continue
		}
		ref := NewObject(
			M("fileKey", blob.FileKey),
			M("encoding", string(blob.Encoding)),
			M("rawByteLength", Int(blob.RawByteLength)),
			M("textByteLength", Int(blob.TextByteLength)),
			M("jsonEscapedByteLength", Int(blob.JSONEscapedByteLength)),
		)
		if blob.TextHash != "" || blob.TextHashPresent {
			ref.Set("textHash", blob.TextHash)
		}
		chunks = append(chunks, NewObject(M("kind", "blob"), M("blob", ref)))
	}
	return NewObject(M("chunks", NewArray(chunks...)))
}

// IsLazyText reports whether v is a LazyText.
func IsLazyText(v Value) bool {
	t, ok := v.(LazyText)
	return ok && t.chunks != nil
}

// IsText reports whether v is a string or a LazyText.
func IsText(v Value) bool {
	_, ok := v.(string)
	return ok || IsLazyText(v)
}

// NewText joins chunks into a string or, if any is a blob, a LazyText.
func NewText(chunks ...LazyChunk) Value {
	var (
		normalized []LazyChunk
		inline     []string
		hasBlob    bool
	)
	endInline := func() {
		if text := Concat(inline...); text != "" {
			normalized = append(normalized, InlineChunk(text))
		}
		inline = inline[:0]
	}
	for _, chunk := range chunks {
		if chunk.Blob == nil {
			inline = append(inline, chunk.Text)
			continue
		}
		hasBlob = true
		endInline()
		normalized = append(normalized, BlobChunk(*chunk.Blob))
	}
	if !hasBlob {
		return Concat(inline...)
	}
	endInline()
	return LazyText{&normalized}
}

// ConcatText concatenates text values, each a string or LazyText.
func ConcatText(parts ...Value) Value {
	chunks := make([]LazyChunk, 0, len(parts))
	for _, part := range parts {
		if lazy, ok := part.(LazyText); ok {
			chunks = append(chunks, lazy.chunkList()...)
		} else {
			chunks = append(chunks, InlineChunk(part.(string)))
		}
	}
	return NewText(chunks...)
}

// IsTextNonEmpty reports whether a text value has any content.
func IsTextNonEmpty(text Value) bool {
	lazy, ok := text.(LazyText)
	if !ok {
		return text.(string) != ""
	}
	return slices.ContainsFunc(lazy.chunkList(), func(chunk LazyChunk) bool {
		return chunk.Blob == nil || chunk.Blob.TextByteLength > 0
	})
}

// ContainsLazyText reports whether v is or contains a LazyText.
func ContainsLazyText(v Value) bool {
	return containsLazyText(v, make(map[Value]bool))
}

func containsLazyText(v Value, path map[Value]bool) bool {
	switch v.(type) {
	case *Array, *Object:
		if path[v] {
			panic(errNestingTooDeep())
		}
		path[v] = true
		defer delete(path, v)
	}
	switch v := v.(type) {
	case LazyText:
		return true
	case *Array:
		for _, item := range v.Items() {
			if containsLazyText(item, path) {
				return true
			}
		}
	case *Object:
		for _, item := range v.All() {
			if containsLazyText(item, path) {
				return true
			}
		}
	}
	return false
}

// trailingPadding returns the number of '=' at the end of text; ok is false if
// there are more than two or any occurs earlier.
func trailingPadding(text string) (count int64, ok bool) {
	at := strings.IndexByte(text, '=')
	if at < 0 {
		return 0, true
	}
	tail := text[at:]
	return int64(len(tail)), tail == "=" || tail == "=="
}

// CanonicalBase64DecodedLen returns the decoded size of a Base64 text value,
// judging by lengths and padding alone. ok is false if the structure is wrong or
// cannot be known without reading a blob. The alphabet is not checked.
func CanonicalBase64DecodedLen(text Value) (n int64, ok bool) {
	lazy, isLazy := text.(LazyText)
	if !isLazy {
		s := text.(string)
		length := int64(UTF16Len(s))
		padding, ok := trailingPadding(s)
		if !ok || length%4 != 0 {
			return 0, false
		}
		return length/4*3 - padding, true
	}

	var total int64
	var chunks []LazyChunk // non-empty ones
	for _, chunk := range lazy.chunkList() {
		length := int64(0)
		if blob := chunk.Blob; blob != nil {
			length = blob.TextByteLength
			if blob.Encoding == BlobBase64Binary && float64(length) != math.Ceil(float64(blob.RawByteLength)/3)*4 {
				return 0, false
			}
		} else {
			length = int64(UTF16Len(chunk.Text))
		}
		if length == 0 {
			continue
		}
		chunks = append(chunks, chunk)
		if total += length; total > maxSafeInteger {
			return 0, false
		}
	}
	if len(chunks) == 0 {
		return 0, true
	}
	if total%4 != 0 {
		return 0, false
	}

	last := len(chunks) - 1
	for i, chunk := range chunks[:last] {
		if chunk.Blob == nil {
			if strings.Contains(chunk.Text, "=") {
				return 0, false
			}
		} else if chunk.Blob.Encoding == BlobBase64Binary && chunk.Blob.RawByteLength%3 != 0 {
			endsInSplitPadding := i == last-1 && chunk.Blob.RawByteLength%3 == 2 && chunks[last].Text == "="
			if !endsInSplitPadding {
				return 0, false
			}
		}
	}
	padding, ok := finalPadding(chunks)
	return total/4*3 - padding, ok
}

// finalPadding derives the padding of non-empty chunks from the last one or two.
func finalPadding(chunks []LazyChunk) (int64, bool) {
	last := chunks[len(chunks)-1]
	if last.Blob != nil {
		return (3 - last.Blob.RawByteLength%3) % 3, last.Blob.Encoding == BlobBase64Binary
	}
	if last.Text != "=" {
		return trailingPadding(last.Text)
	}
	if len(chunks) < 2 {
		return 0, false
	}
	previous := chunks[len(chunks)-2].Blob
	if previous == nil || previous.Encoding != BlobBase64Binary {
		return 0, false
	}
	switch previous.RawByteLength % 3 {
	case 2:
		return 2, true
	case 0:
		return 1, true
	}
	return 0, false
}

const base64Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

// StrictLazyBase64DecodedLen is [CanonicalBase64DecodedLen] for a LazyText made
// only of base64-binary blobs and inline text that is canonical Base64, so that
// the result can be decoded without further validation.
func StrictLazyBase64DecodedLen(text Value) (n int64, ok bool) {
	lazy, isLazy := text.(LazyText)
	if !isLazy {
		return 0, false
	}
	n, ok = CanonicalBase64DecodedLen(text)
	if !ok {
		return 0, false
	}
	lastInline := "" // text of the last non-empty chunk if that is inline
	for _, chunk := range lazy.chunkList() {
		if blob := chunk.Blob; blob != nil {
			if blob.Encoding != BlobBase64Binary {
				return 0, false
			}
			if blob.TextByteLength > 0 {
				lastInline = ""
			}
			continue
		}
		if strings.Trim(chunk.Text, base64Alphabet+"=") != "" {
			return 0, false
		}
		lastInline = chunk.Text
	}
	at := strings.IndexByte(lastInline, '=')
	if at < 0 {
		return n, true
	}
	if at == 0 {
		return 0, false
	}
	// The digit before the padding must have its unused low bits clear.
	unusedBits := 2 * (len(lastInline) - at)
	digit := strings.IndexByte(base64Alphabet, lastInline[at-1])
	return n, digit&(1<<unusedBits-1) == 0
}

// inlineBase64DataURLPrefix spells out both cases because (?i) would also fold
// non-ASCII letters.
var inlineBase64DataURLPrefix = regexp.MustCompile(
	"^[dD][aA][tT][aA]:([!#$%&'*+\\-.^_`|~0-9A-Za-z]+/[!#$%&'*+\\-.^_`|~0-9A-Za-z]+)(?:;[^,;]*)*;[bB][aA][sS][eE]64,$")

// InlineDataURL is a Base64 data URL split at its comma.
type InlineDataURL struct {
	Header   string // through the comma
	MimeType string // type/subtype as written, without parameters
	Rest     Value  // the payload, not validated; a string or LazyText
}

// MatchInlineDataURLPrefix splits a value that starts with a Base64 data URL
// header, with the property reads of the reference implementation. The header
// of a LazyText must lie in its first, inline chunk; an object with a chunks
// member is read like a LazyText. Other values fail like JavaScript property
// reads on them do.
func MatchInlineDataURLPrefix(value Value) (InlineDataURL, bool, error) {
	switch value := value.(type) {
	case string:
		return matchInlineDataURLText(value)
	case LazyText:
		chunks := value.chunkList()
		if len(chunks) == 0 || chunks[0].Blob != nil {
			return InlineDataURL{}, false, nil
		}
		result, ok, err := matchInlineDataURLText(chunks[0].Text)
		if err != nil || !ok {
			return InlineDataURL{}, false, err
		}
		result.Rest = NewText(append([]LazyChunk{InlineChunk(result.Rest.(string))}, chunks[1:]...)...)
		return result, true, nil
	case nil:
		return InlineDataURL{}, false, TypeErrorf("Cannot read properties of null (reading 'chunks')")
	case undefined:
		return InlineDataURL{}, false, TypeErrorf("Cannot read properties of undefined (reading 'chunks')")
	}
	var chunks Value = Undefined
	if object, ok := value.(*Object); ok {
		if member, ok := object.Get("chunks"); ok {
			chunks = member
		}
	}
	if chunks == nil {
		return InlineDataURL{}, false, TypeErrorf("Cannot read properties of null (reading '0')")
	}
	if chunks == Undefined {
		return InlineDataURL{}, false, TypeErrorf("Cannot read properties of undefined (reading '0')")
	}
	var first Value = Undefined
	switch chunks := chunks.(type) {
	case *Array:
		if chunks.Len() > 0 {
			first = chunks.At(0)
		}
	case *Object:
		if member, ok := chunks.Get("0"); ok {
			first = member
		}
	default:
		return InlineDataURL{}, false, nil
	}
	chunk, _ := first.(*Object)
	if chunk == nil {
		return InlineDataURL{}, false, nil
	}
	if kind, _ := chunk.String("kind"); kind != "inline" {
		return InlineDataURL{}, false, nil
	}
	var text string
	switch value := chunk.Field("text").(type) {
	case string:
		text = value
	case *Array:
		return InlineDataURL{}, false, nil
	case nil:
		return InlineDataURL{}, false, TypeErrorf("Cannot read properties of null (reading 'indexOf')")
	case undefined:
		return InlineDataURL{}, false, TypeErrorf("Cannot read properties of undefined (reading 'indexOf')")
	default:
		return InlineDataURL{}, false, TypeErrorf("first.text.indexOf is not a function")
	}
	result, ok, err := matchInlineDataURLText(text)
	if err != nil || !ok {
		return InlineDataURL{}, false, err
	}
	if array, ok := chunks.(*Array); ok {
		if array.Len() > 1 {
			result.Rest, err = inlineDataURLRest(result.Rest.(string), array)
			if err != nil {
				return InlineDataURL{}, false, err
			}
		}
	} else if _, ok := chunks.(*Object); ok {
		return InlineDataURL{}, false, TypeErrorf("value.chunks.slice is not a function")
	}
	return result, true, nil
}

func matchInlineDataURLText(text string) (InlineDataURL, bool, error) {
	comma := strings.IndexByte(text, ',')
	if comma < 0 {
		return InlineDataURL{}, false, nil
	}
	header, rest := text[:comma+1], text[comma+1:]
	match := inlineBase64DataURLPrefix.FindStringSubmatch(header)
	if match == nil {
		return InlineDataURL{}, false, nil
	}
	return InlineDataURL{Header: header, MimeType: match[1], Rest: rest}, true, nil
}

// inlineDataURLRest builds the rest of a LazyText-like object as createLazyText
// does: an inline tail followed by the remaining chunks.
func inlineDataURLRest(tail string, chunks *Array) (Value, error) {
	parts := []LazyChunk{}
	if tail != "" {
		parts = append(parts, InlineChunk(tail))
	}
	for _, value := range chunks.Items()[1:] {
		if value == nil {
			return nil, TypeErrorf("Cannot read properties of null (reading 'kind')")
		}
		if value == Undefined {
			return nil, TypeErrorf("Cannot read properties of undefined (reading 'kind')")
		}
		chunk, _ := value.(*Object)
		if kind, _ := chunk.String("kind"); kind == "inline" {
			text, _ := chunk.String("text")
			if text == "" {
				continue
			}
			if n := len(parts); n > 0 && parts[n-1].Blob == nil {
				parts[n-1].Text += text
			} else {
				parts = append(parts, InlineChunk(text))
			}
			continue
		}
		blob, _ := chunk.Object("blob")
		parts = append(parts, BlobChunk(blobRefFromObject(blob)))
	}
	return NewText(parts...), nil
}

func blobRefFromObject(object *Object) BlobRef {
	var blob BlobRef
	blob.FileKey, _ = object.String("fileKey")
	encoding, _ := object.String("encoding")
	blob.Encoding = BlobEncoding(encoding)
	blob.RawByteLength, _ = ReadSafeInteger(object.Field("rawByteLength"))
	blob.TextByteLength, _ = ReadSafeInteger(object.Field("textByteLength"))
	blob.JSONEscapedByteLength, _ = ReadSafeInteger(object.Field("jsonEscapedByteLength"))
	_, blob.TextHashPresent = object.String("textHash")
	if ok := blob.TextHashPresent; ok {
		blob.TextHash, _ = object.String("textHash")
	}
	return blob
}
