package repo

import (
	"context"
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type payloadDescriptor struct {
	storage, sha, payload string
	size                  int64
}

func parseDescriptor(id, raw string) (*payloadDescriptor, error) {
	v, err := zodx.ParseJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("Malformed responses_items.payload_json JSON for id=%s: %w", id, err)
	}
	o, ok := v.(*jsonx.Object)
	if !ok {
		return nil, fmt.Errorf("Invalid responses_items.payload_json for id=%s", id)
	}
	if o.Field("version") != jsonx.Int(3) {
		return nil, nil
	}
	storage, ok := o.String("storage")
	if !ok {
		storage = "unknown"
	}
	encoding, ok := o.String("encoding")
	if !ok {
		encoding = "absent"
	}
	sha, _ := o.String("sha256")
	payload, inline := o.String("payload")
	size, file := jsonx.ReadSafeInteger(o.Field("byteLength"))
	if encoding != "gzip" || !sha256Pattern.MatchString(sha) || !(storage == "inline" && inline || storage == "file" && file && size >= 0) {
		return nil, fmt.Errorf("Invalid responses_items.payload_json for id=%s (storage=%s, encoding=%s)", id, storage, encoding)
	}
	return &payloadDescriptor{storage, sha, payload, size}, nil
}

func parseStoredPayload(ctx context.Context, id, raw string, key *string, files platform.FileStore) (*jsonx.Object, error) {
	d, err := parseDescriptor(id, raw)
	if err != nil || d == nil {
		return nil, err
	}
	var data []byte
	if d.storage == "inline" {
		if key != nil {
			return nil, fmt.Errorf("Inline OpenAI Responses payload unexpectedly owns a file for id=%s", id)
		}
		data, err = jsonx.DecodeForgivingBase64(d.payload)
		if err != nil {
			return nil, err
		}
		if sha256Hex(data) != d.sha {
			return nil, fmt.Errorf("Stored OpenAI Responses inline payload hash mismatch for id=%s", id)
		}
	} else {
		if key == nil {
			return nil, fmt.Errorf("Stored OpenAI Responses payload file key missing for id=%s", id)
		}
		data, err = files.Get(ctx, *key)
		if err != nil {
			return nil, err
		}
		if data == nil {
			return nil, fmt.Errorf("Stored OpenAI Responses payload file missing for id=%s", id)
		}
		if int64(len(data)) != d.size {
			return nil, fmt.Errorf("Stored OpenAI Responses payload file size mismatch for id=%s", id)
		}
		if sha256Hex(data) != d.sha {
			return nil, fmt.Errorf("Stored OpenAI Responses payload file hash mismatch for id=%s", id)
		}
	}
	text, err := ungzipToString(data)
	if err != nil {
		return nil, err
	}
	return parseSkeletonPayload(id, text)
}

func ungzipToString(data []byte) (string, error) {
	raw, err := platform.GunzipBytes(data)
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(shared.DecodeUTF8Lossy(raw), "\ufeff"), nil
}

func parseSkeletonPayload(id, text string) (*jsonx.Object, error) {
	v, err := zodx.ParseJSON(text)
	if err != nil {
		return nil, fmt.Errorf("Malformed stored OpenAI Responses payload JSON for id=%s: %w", id, err)
	}
	o, ok := v.(*jsonx.Object)
	if !ok || !o.Has("item") {
		return nil, fmt.Errorf("Invalid stored OpenAI Responses payload for id=%s", id)
	}
	item, err := decodeSkeletonValue(id, o.Field("item"))
	if err != nil {
		return nil, err
	}
	return jsonx.NewObject(jsonx.M("item", item)), nil
}

func decodeSkeletonValue(id string, v jsonx.Value) (jsonx.Value, error) {
	switch x := v.(type) {
	case *jsonx.Object:
		if x.Len() == 1 {
			if x.Has(lazyTextSentinel) {
				a, _ := x.Array(lazyTextSentinel)
				return decodeLazyTextSentinel(id, a)
			}
			if x.Has(escapedObjectSentinel) {
				var ok bool
				x, ok = x.Object(escapedObjectSentinel)
				if !ok {
					return nil, fmt.Errorf("Invalid escaped object sentinel in OpenAI Responses payload for id=%s", id)
				}
			}
		}
		out := jsonx.NewObject()
		for k, item := range x.All() {
			y, err := decodeSkeletonValue(id, item)
			if err != nil {
				return nil, err
			}
			if k != "__proto__" {
				out.Set(k, y)
			}
		}
		return out, nil
	case *jsonx.Array:
		for i, item := range x.All() {
			y, err := decodeSkeletonValue(id, item)
			if err != nil {
				return nil, err
			}
			x.Set(i, y)
		}
	}
	return v, nil
}

func decodeLazyTextSentinel(id string, a *jsonx.Array) (jsonx.Value, error) {
	if a.Len() == 0 {
		return nil, fmt.Errorf("Invalid lazy-text sentinel in OpenAI Responses payload for id=%s", id)
	}
	chunks := make([]jsonx.LazyChunk, 0, a.Len())
	hasBlob := false
	for _, v := range a.All() {
		if text, ok := v.(string); ok {
			chunks = append(chunks, jsonx.InlineChunk(text))
			continue
		}
		blob, err := parseBlobRef(id, v)
		if err != nil {
			return nil, err
		}
		chunks = append(chunks, jsonx.BlobChunk(blob))
		hasBlob = true
	}
	if !hasBlob {
		return nil, fmt.Errorf("Lazy-text sentinel contains no external blobs for id=%s", id)
	}
	return jsonx.NewText(chunks...), nil
}

func parseBlobRef(id string, v jsonx.Value) (jsonx.BlobRef, error) {
	var b jsonx.BlobRef
	suffix := " in OpenAI Responses payload for id=" + id
	o, ok := v.(*jsonx.Object)
	if !ok {
		return b, errorText("Invalid lazy-text blob entry" + suffix)
	}
	b.FileKey, _ = o.String("k")
	enc, _ := o.String("e")
	b.Encoding = jsonx.BlobEncoding(enc)
	rb, r := jsonx.ReadSafeInteger(o.Field("rb"))
	tb, t := jsonx.ReadSafeInteger(o.Field("tb"))
	jb, j := jsonx.ReadSafeInteger(o.Field("jb"))
	b.RawByteLength, b.TextByteLength, b.JSONEscapedByteLength = rb, tb, jb
	b.SHA256, _ = o.String("s")
	b.TextHash, ok = o.String("ph")
	b.TextHashPresent = ok
	if b.FileKey == "" || b.Encoding != jsonx.BlobUTF8 && b.Encoding != jsonx.BlobBase64Binary || !r || !t || !j || min(rb, tb, jb) < 0 || !sha256Pattern.MatchString(b.SHA256) || !ok {
		return b, errorText("Invalid lazy-text blob metadata" + suffix)
	}
	if b.Encoding == jsonx.BlobBase64Binary {
		if tb != (rb+2)/3*4 || jb != tb {
			return b, errorText("Inconsistent base64-binary blob lengths" + suffix)
		}
	} else if rb != tb || jb < tb {
		return b, errorText("Inconsistent utf8 blob lengths" + suffix)
	}
	if err := validateStoredBlobHash(b.TextHash, tb); err != nil {
		return b, jsonx.WithCause(errorText("Invalid lazy-text blob hash"+suffix), err)
	}
	return b, nil
}
