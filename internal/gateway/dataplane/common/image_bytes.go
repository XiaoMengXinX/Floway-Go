package common

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const ImageHeaderSniffBytes = 12

func EditSupportedMIME(mime string) string {
	switch mime {
	case "image/jpg", "image/pjpeg", "image/jpeg":
		return "image/jpeg"
	case "image/x-png", "image/png":
		return "image/png"
	case "image/webp":
		return mime
	default:
		return ""
	}
}

func EditFileExt(mime string) string {
	switch mime {
	case "image/jpeg":
		return "jpg"
	case "image/webp":
		return "webp"
	default:
		return "png"
	}
}

func SniffImageMIMEFromPrefix(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return "image/jpeg"
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		return "image/gif"
	case len(data) >= ImageHeaderSniffBytes && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp"
	default:
		return ""
	}
}

func SingleBinaryBlob(text jsonx.Value) *jsonx.BlobRef {
	if lazy, ok := text.(jsonx.LazyText); ok && len(lazy.Chunks()) == 1 {
		if blob := lazy.Chunks()[0].Blob; blob != nil && blob.Encoding == jsonx.BlobBase64Binary {
			return blob
		}
	}
	return nil
}

func blobSizeError(blob *jsonx.BlobRef, n int) error {
	return fmt.Errorf("External lazy-text blob size mismatch for %s: expected %d, got %d", blob.FileKey, blob.RawByteLength, n)
}

func readBlobPrefix(ctx context.Context, blob *jsonx.BlobRef, maxBytes int, store jsonx.BlobStore) ([]byte, error) {
	n := min(int64(maxBytes), blob.RawByteLength)
	if n <= 0 {
		return []byte{}, nil
	}
	stream, err := store.GetStream(ctx, blob.FileKey)
	if err != nil {
		return nil, err
	}
	if stream == nil {
		return nil, fmt.Errorf("External lazy-text blob missing: %s", blob.FileKey)
	}
	defer stream.Close()
	prefix := make([]byte, n)
	read, err := io.ReadFull(stream, prefix)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return nil, blobSizeError(blob, read)
	}
	if err != nil {
		return nil, err
	}
	return prefix, nil
}

func ReadLazyImageHeaderPrefix(ctx context.Context, lazy jsonx.LazyText, maxBytes int, store jsonx.BlobStore) ([]byte, error) {
	chunks := lazy.Chunks()
	if b := chunks[0].Blob; b != nil && b.Encoding == jsonx.BlobBase64Binary && (len(chunks) == 1 || b.RawByteLength >= int64(maxBytes)) {
		return readBlobPrefix(ctx, b, maxBytes, store)
	}
	remaining := (maxBytes + 2) / 3 * 4
	var prefix strings.Builder
	for _, chunk := range chunks {
		if remaining <= 0 {
			break
		}
		text := chunk.Text
		if b := chunk.Blob; b != nil {
			if b.Encoding != jsonx.BlobBase64Binary {
				return nil, fmt.Errorf("Unexpected non-binary lazy image blob: %s", b.FileKey)
			}
			data, err := readBlobPrefix(ctx, b, (remaining+3)/4*3, store)
			if err != nil {
				return nil, err
			}
			text = base64.StdEncoding.EncodeToString(data)
		}
		piece, _ := jsonx.CutUTF16(text, remaining)
		prefix.WriteString(piece)
		remaining -= jsonx.UTF16Len(piece)
	}
	text := prefix.String()
	aligned := jsonx.UTF16Len(text) / 4 * 4
	if aligned == 0 {
		return []byte{}, nil
	}
	data, err := jsonx.DecodeForgivingBase64(jsonx.Slice(text, 0, aligned))
	if err != nil {
		return nil, err
	}
	return data[:min(maxBytes, len(data))], nil
}

func ReadVerifiedBinaryBlobBytes(ctx context.Context, blob *jsonx.BlobRef, store jsonx.BlobStore) ([]byte, error) {
	data, err := store.Get(ctx, blob.FileKey)
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, fmt.Errorf("External lazy-text blob missing: %s", blob.FileKey)
	}
	if int64(len(data)) != blob.RawByteLength {
		return nil, blobSizeError(blob, len(data))
	}
	digest := sha256.Sum256(data)
	if hex.EncodeToString(digest[:]) != blob.SHA256 {
		return nil, fmt.Errorf("External lazy-text blob hash mismatch for %s", blob.FileKey)
	}
	return ToOwnedBytes(data), nil
}

func UnspillLazyImageBytes(ctx context.Context, lazy jsonx.LazyText, store jsonx.BlobStore) ([]byte, error) {
	if b := SingleBinaryBlob(lazy); b != nil {
		return ReadVerifiedBinaryBlobBytes(ctx, b, store)
	}
	text, err := jsonx.UnspillText(ctx, lazy, store, nil)
	if err != nil {
		return nil, err
	}
	return jsonx.DecodeForgivingBase64(text)
}
