package common

import (
	"bytes"
	"context"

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
	lazy, ok := text.(jsonx.LazyText)
	if !ok {
		return nil
	}
	if chunks := lazy.Chunks(); len(chunks) == 1 {
		if blob := chunks[0].Blob; blob != nil && blob.Encoding == jsonx.BlobBase64Binary {
			return blob
		}
	}
	return nil
}

func UnspillLazyImageBytes(ctx context.Context, lazy jsonx.LazyText, store jsonx.BlobStore) ([]byte, error) {
	data, err := jsonx.ReadLazyBase64Bytes(ctx, lazy, store)
	if SingleBinaryBlob(lazy) != nil {
		// Processors may mutate the input. A single blob can alias store memory.
		data = bytes.Clone(data)
	}
	return data, err
}
