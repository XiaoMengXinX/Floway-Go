package jsonx

import (
	"context"
	"fmt"
)

const maxSafeUTF8PrefixChars = (maxSafeInteger - 1) / 3

// ReadLazyTextPrefix reads up to maxChars UTF-16 units, extending the cut to
// include a surrogate pair that straddles it within a chunk.
func ReadLazyTextPrefix(ctx context.Context, text Value, store BlobStore, maxChars float64) (string, error) {
	remaining, ok := ReadSafeInteger(Float(maxChars))
	if !ok || remaining < 0 {
		return "", RangeErrorf("Invalid maxChars for readLazyTextPrefix: %s", FormatFloat(maxChars))
	}
	if s, ok := text.(string); ok {
		head, _ := CutUTF16(s, int(min(remaining, int64(len(s)))))
		return head, nil
	}
	var parts []string
	for _, chunk := range text.(LazyText).chunkList() {
		if remaining <= 0 {
			break
		}
		part := chunk.Text
		if blob := chunk.Blob; blob != nil {
			if blob.RawByteLength == 0 {
				continue
			}
			length := blob.RawByteLength
			if blob.Encoding == BlobBase64Binary {
				if remaining < blob.TextByteLength {
					length = min(length, (remaining+3)/4*3)
				}
			} else if remaining <= maxSafeUTF8PrefixChars {
				length = min(length, remaining*3+1)
			}
			data, err := readBlobBytes(ctx, blob, store, length)
			if err != nil {
				return "", err
			}
			if int64(len(data)) < length {
				return "", &LazyTextBlobError{Message: fmt.Sprintf("External lazy-text blob truncated: %s (expected at least %d bytes, got %d)", blob.FileKey, length, len(data))}
			}
			if blob.Encoding == BlobUTF8 && int64(len(data)) < blob.RawByteLength {
				data = data[:len(data)-incompleteRuneLen(data)]
			}
			part, err = blobString(blob, data)
			if err != nil {
				return "", err
			}
		}
		end, units := cutUTF16(part, int(min(remaining, int64(len(part)))))
		parts = append(parts, part[:end])
		remaining -= int64(units)
	}
	return Concat(parts...), nil
}

// ReadLazyBase64PrefixBytes limits the decoded bytes, not the encoded text.
func ReadLazyBase64PrefixBytes(ctx context.Context, text LazyText, store BlobStore, maxBytes int) ([]byte, error) {
	if store == nil {
		return nil, missingStore()
	}
	chunks := text.chunkList()
	if b := chunks[0].Blob; b != nil && b.Encoding == BlobBase64Binary && (len(chunks) == 1 || b.RawByteLength >= int64(maxBytes)) {
		return readBlobBytes(ctx, b, store, min(b.RawByteLength, int64(maxBytes)))
	}
	remaining := (maxBytes + 2) / 3 * 4
	var parts []string
	for _, chunk := range chunks {
		if remaining == 0 {
			break
		}
		part := chunk.Text
		if b := chunk.Blob; b != nil {
			length := int64(remaining)
			if b.Encoding == BlobBase64Binary {
				length = (length + 3) / 4 * 3
			}
			data, err := readBlobBytes(ctx, b, store, min(length, b.RawByteLength))
			if err != nil {
				return nil, err
			}
			part, err = blobString(b, data)
			if err != nil {
				return nil, err
			}
		}
		part = Slice(part, 0, remaining)
		parts = append(parts, part)
		remaining -= UTF16Len(part)
	}
	encoded := Concat(parts...)
	n := UTF16Len(encoded)
	data, err := DecodeForgivingBase64(Slice(encoded, 0, n-n%4))
	return data[:min(len(data), maxBytes)], err
}

// ReadLazyBase64Bytes reads the entire decoded value.
func ReadLazyBase64Bytes(ctx context.Context, text LazyText, store BlobStore) ([]byte, error) {
	chunks := text.chunkList()
	if b := chunks[0].Blob; len(chunks) == 1 && b != nil && b.Encoding == BlobBase64Binary {
		return readBlobBytes(ctx, b, store, -1)
	}
	encoded, err := UnspillText(ctx, text, store, nil)
	if err != nil {
		return nil, err
	}
	return DecodeForgivingBase64(encoded)
}
