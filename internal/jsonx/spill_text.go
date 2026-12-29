package jsonx

import (
	"context"
	"regexp"
	"strings"
)

var urlScheme = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.\-]{0,63}:(?://)?`)

func isDataURL(text string) bool {
	return len(text) >= 5 && strings.EqualFold(text[:5], "data:")
}

// ExtractInlineURLPrefix returns the original scheme or bounded data URL header.
func ExtractInlineURLPrefix(text string) string {
	if isDataURL(text) {
		start, _ := CutUTF16(text, 256)
		if comma := strings.IndexByte(start, ','); comma >= 0 {
			return text[:comma+1]
		}
		return text[:5]
	}
	return urlScheme.FindString(text)
}

// JSONEscapedUTF8ByteLength counts escaped UTF-8 bytes inside the JSON quotes.
func JSONEscapedUTF8ByteLength(data []byte) int64 {
	n := int64(len(data))
	for _, c := range data {
		switch c {
		case '"', '\\', '\b', '\t', '\n', '\f', '\r':
			n++
		default:
			if c < 32 {
				n += 5
			}
		}
	}
	return n
}

type spillText struct {
	ctx       context.Context
	opts      SpillOptions
	threshold int
	chunks    []LazyChunk
	utf8Only  bool
	buffered  strings.Builder
	blob      *textBlob
	carry     string
	padded    bool
}

type textBlob struct {
	ref     BlobRef
	writer  *BlobWriter
	hash    TextHasher
	pending strings.Builder
	units   int
}

func newSpillText(ctx context.Context, opts SpillOptions) *spillText {
	threshold := 128 << 10
	if opts.ThresholdBytes != nil {
		threshold = *opts.ThresholdBytes
	}
	return &spillText{ctx: ctx, opts: opts, threshold: threshold}
}

func (s *spillText) write(text string) error {
	for offset := 0; ; {
		at := strings.IndexByte(text[offset:], 0xed)
		if at < 0 {
			return s.run(text)
		}
		i := offset + at
		if !surrogateAt(text, i) {
			offset = i + 1
			continue
		}
		offset = 0
		if err := s.run(text[:i]); err != nil {
			return err
		}
		if err := s.drain(); err != nil {
			return err
		}
		s.inline(text[i : i+3])
		s.utf8Only = true
		text = text[i+3:]
	}
}

func (s *spillText) inline(text string) {
	if text != "" {
		s.chunks = append(s.chunks, InlineChunk(strings.Clone(text)))
	}
}

func (s *spillText) run(text string) error {
	if text == "" {
		return nil
	}
	if s.blob != nil {
		if s.blob.ref.Encoding == BlobUTF8 {
			return s.blob.writeUTF8(text)
		}
		return s.binaryRun(text)
	}
	if s.buffered.Len() != 0 || len(text) < s.threshold {
		s.buffered.WriteString(text)
		if s.buffered.Len() < s.threshold {
			return nil
		}
		text = s.buffered.String()
	}
	if s.utf8Only {
		return s.startUTF8("", text)
	}
	prefix := ExtractInlineURLPrefix(text)
	minimum := max(4, s.threshold)
	payload := text
	if isDataURL(text) {
		if len(prefix) == 5 && UTF16Len(text) < 256 {
			return s.hold(text)
		}
		if inlineBase64DataURLPrefix.MatchString(prefix) {
			payload = text[len(prefix):]
		}
	}
	if len(payload) < minimum && len(payload) == len(text) {
		return s.startUTF8(prefix, text)
	}
	data, ok := binaryPrefix(payload)
	if !ok {
		return s.startUTF8(prefix, text)
	}
	if len(payload) < minimum {
		return s.hold(text)
	}
	s.buffered.Reset()
	s.inline(text[:len(text)-len(payload)])
	if err := s.open(BlobBase64Binary); err != nil {
		return err
	}
	aligned := len(payload) &^ 3
	s.carry = strings.Clone(payload[aligned:])
	return s.emitBinary(payload[:aligned], data)
}

func (s *spillText) hold(text string) error {
	if s.buffered.Len() == 0 {
		s.buffered.WriteString(text)
	}
	return nil
}

func (s *spillText) open(encoding BlobEncoding) error {
	key, err := s.opts.AllocateFileKey(encoding)
	if err != nil {
		return err
	}
	s.blob = &textBlob{ref: BlobRef{FileKey: key, Encoding: encoding}, writer: OpenBlobWriter(s.ctx, s.opts.Store, key)}
	if s.opts.NewTextHasher != nil {
		s.blob.hash = s.opts.NewTextHasher()
	}
	return nil
}

func (s *spillText) startUTF8(prefix, text string) error {
	s.buffered.Reset()
	if len(prefix) < len(text) {
		s.inline(prefix)
		text = text[len(prefix):]
	}
	if err := s.open(BlobUTF8); err != nil {
		return err
	}
	return s.blob.writeUTF8(text)
}

const spillBlockUnits = 65536

func (b *textBlob) writeUTF8(text string) error {
	b.units += UTF16Len(text)
	if b.units < largeStringUnits || b.pending.Len() != 0 {
		b.pending.WriteString(text)
		if b.units < largeStringUnits {
			return nil
		}
		text = b.pending.String()
	}
	return b.flush(text)
}

func (b *textBlob) flush(text string) error {
	b.pending.Reset()
	b.units = 0
	for text != "" {
		head, rest := CutUTF16(text, spillBlockUnits)
		data := []byte(head)
		if b.hash != nil {
			if err := b.hash.UpdateBytes(data); err != nil {
				return err
			}
		}
		if _, err := b.writer.Write(data); err != nil {
			return err
		}
		b.ref.RawByteLength += int64(len(data))
		b.ref.TextByteLength += int64(len(data))
		b.ref.JSONEscapedByteLength += JSONEscapedUTF8ByteLength(data)
		text = rest
	}
	return nil
}

func validBinaryCarry(text string) bool {
	if len(text) == 3 && text[2] == '=' {
		_, ok := DecodeCanonicalBase64(text + "=")
		return ok
	}
	return strings.Trim(text, base64Alphabet) == ""
}

func binaryPrefix(text string) ([]byte, bool) {
	n := len(text) &^ 3
	if n < len(text) && (n > 0 && text[n-1] == '=' || !validBinaryCarry(text[n:])) {
		return nil, false
	}
	return DecodeCanonicalBase64(text[:n])
}

func (s *spillText) emitBinary(text string, data []byte) error {
	b := s.blob
	if b.hash != nil {
		if err := b.hash.UpdateUTF8(text); err != nil {
			return err
		}
	}
	if _, err := b.writer.Write(data); err != nil {
		return err
	}
	b.ref.RawByteLength += int64(len(data))
	b.ref.TextByteLength += int64(len(text))
	b.ref.JSONEscapedByteLength = b.ref.TextByteLength
	s.padded = strings.HasSuffix(text, "=")
	return nil
}

func (s *spillText) binaryRun(text string) error {
	text = s.carry + text
	s.carry = ""
	for text != "" && !s.padded {
		// A non-ASCII character invalidates its whole aligned segment. Measure
		// that segment in JS units before deciding which prefix can be stored.
		n, units := cutUTF16(text, spillBlockUnits)
		if units < 4 {
			if validBinaryCarry(text) {
				s.carry = strings.Clone(text)
				return nil
			}
			break
		}
		aligned := units &^ 3
		if n != units {
			n, _ = cutUTF16(text, aligned)
		} else {
			n = aligned
		}
		data, ok := DecodeCanonicalBase64(text[:n])
		if !ok {
			break
		}
		if err := s.emitBinary(text[:n], data); err != nil {
			return err
		}
		text = text[n:]
	}
	if text == "" {
		return nil
	}
	if err := s.drain(); err != nil {
		return err
	}
	s.utf8Only = true
	return s.run(text)
}

func (s *spillText) drain() error {
	if b := s.blob; b != nil {
		if err := b.flush(b.pending.String()); err != nil {
			return err
		}
		if err := b.writer.Finish(); err != nil {
			return err
		}
		if b.hash != nil {
			b.ref.TextHash = b.hash.Digest()
			b.ref.TextHashPresent = true
		}
		s.chunks = append(s.chunks, BlobChunk(b.ref))
		s.blob = nil
	}
	s.inline(s.carry)
	s.carry = ""
	s.padded = false
	s.inline(s.buffered.String())
	s.buffered.Reset()
	return nil
}

func (s *spillText) finish() (Value, error) {
	if s.buffered.Len() > 0 && s.buffered.Len() >= s.threshold {
		text := s.buffered.String()
		if err := s.startUTF8(ExtractInlineURLPrefix(text), text); err != nil {
			return nil, err
		}
	}
	if err := s.drain(); err != nil {
		return nil, err
	}
	return NewText(s.chunks...), nil
}

func (s *spillText) abort(reason error) {
	if s.blob != nil {
		s.blob.writer.Abort(reason)
	}
	s.blob = nil
	s.chunks = nil
	s.carry = ""
	s.buffered.Reset()
}
