package repo

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

const (
	blobSpillThresholdBytes     = 32768
	inlinePayloadLimitBytes     = 65536
	maxInlineDataURLHeaderChars = 256
	itemFileRoot                = "responses-items/v3/objects/"
	blobFileRoot                = "responses-items/v3/blobs/"
	lazyTextSentinel            = "$flowayLazyText"
	escapedObjectSentinel       = "$flowayEscaped"
)

var schemePrefix = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.\-]{0,63}:(?://)?`)
var sha256Pattern = regexp.MustCompile("^[0-9a-f]{64}$")
var nonSpilledKeys = map[string]bool{"arguments": true, "encrypted_content": true, "fingerprint": true}

type payloadFile struct {
	Key  string
	Body []byte
}

type payloadBlob struct {
	BlobIndex int
	FileKey   string
	Body      []byte
}

type preparedPayload struct {
	payloadJSON, sha256 string
	file                *payloadFile
	blobs               []payloadBlob
}

func (p preparedPayload) fileKey() *string {
	if p.file == nil {
		return nil
	}
	return &p.file.Key
}

func (p preparedPayload) write(ctx context.Context, files platform.FileStore) error {
	writes := make([]payloadFile, 0, 1+len(p.blobs))
	if p.file != nil {
		writes = append(writes, *p.file)
	}
	for _, b := range p.blobs {
		writes = append(writes, payloadFile{b.FileKey, b.Body})
	}
	// Outstanding puts can finish after the first failure is returned.
	results := make(chan error, len(writes))
	for _, f := range writes {
		go func() { results <- files.Put(ctx, f.Key, f.Body) }()
	}
	for range writes {
		if err := <-results; err != nil {
			return err
		}
	}
	return nil
}

type payloadEncoder struct {
	*database
	files  platform.FileStore
	hasher *responsesHasher
	path   string
	blobs  []payloadBlob
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (e *payloadEncoder) fileKey(root, sha, ext string) (string, error) {
	suffix, err := e.randomBytes(16)
	if err != nil {
		return "", err
	}
	return root + e.path + sha + "-" + base64.RawURLEncoding.EncodeToString(suffix) + ext, nil
}

func (e *payloadEncoder) addBlob(out *jsonx.Array, b jsonx.BlobRef, body []byte) error {
	ext := ".txt"
	if b.Encoding == jsonx.BlobBase64Binary {
		ext = ".bin"
	}
	key, err := e.fileKey(blobFileRoot, b.SHA256, ext)
	if err != nil {
		return err
	}
	e.blobs = append(e.blobs, payloadBlob{len(e.blobs), key, body})
	out.Append(jsonx.NewObject(jsonx.M("k", key), jsonx.M("e", string(b.Encoding)), jsonx.M("rb", jsonx.Int(b.RawByteLength)),
		jsonx.M("tb", jsonx.Int(b.TextByteLength)), jsonx.M("jb", jsonx.Int(b.JSONEscapedByteLength)), jsonx.M("s", b.SHA256), jsonx.M("ph", b.TextHash)))
	return nil
}

func appendInline(out *jsonx.Array, text string) {
	if text == "" {
		return
	}
	if n := out.Len(); n != 0 {
		if last, ok := out.At(n - 1).(string); ok {
			out.Set(n-1, jsonx.Concat(last, text))
			return
		}
	}
	out.Append(text)
}

func extractInlineURLPrefix(text string) string {
	if len(text) >= 5 && strings.EqualFold(text[:5], "data:") {
		if i := strings.IndexByte(text, ','); i >= 0 && jsonx.UTF16Len(text[:i]) < maxInlineDataURLHeaderChars {
			return text[:i+1]
		}
		return text[:5]
	}
	return schemePrefix.FindString(text)
}

func (e *payloadEncoder) spillBase64(out *jsonx.Array, text string, data []byte) error {
	n := int64(len(text))
	return e.addBlob(out, jsonx.BlobRef{Encoding: jsonx.BlobBase64Binary, RawByteLength: int64(len(data)), TextByteLength: n, JSONEscapedByteLength: n,
		SHA256: sha256Hex(data), TextHash: e.hasher.key.HashString(text).HashHex()}, data)
}

func (e *payloadEncoder) encodeString(out *jsonx.Array, text string) error {
	if len(text) < blobSpillThresholdBytes {
		appendInline(out, text)
		return nil
	}
	if data, ok, err := jsonx.MatchInlineDataURLPrefix(text); err == nil && ok {
		tail := data.Rest.(string)
		if len(tail) >= blobSpillThresholdBytes {
			if raw, ok := jsonx.DecodeCanonicalBase64(tail); ok {
				appendInline(out, data.Header)
				return e.spillBase64(out, tail, raw)
			}
		}
	}
	if raw, ok := jsonx.DecodeCanonicalBase64(text); ok {
		return e.spillBase64(out, text, raw)
	}
	if !utf8.ValidString(text) {
		appendInline(out, text)
		return nil
	}
	if prefix := extractInlineURLPrefix(text); len(prefix) < len(text) {
		appendInline(out, prefix)
		text = text[len(prefix):]
	}
	raw := []byte(text)
	n := int64(len(raw))
	return e.addBlob(out, jsonx.BlobRef{Encoding: jsonx.BlobUTF8, RawByteLength: n, TextByteLength: n, JSONEscapedByteLength: jsonx.EscapedLen(text),
		SHA256: sha256Hex(raw), TextHash: e.hasher.key.HashBytes(raw).HashHex()}, raw)
}

func (e *payloadEncoder) encodeLazyText(ctx context.Context, out *jsonx.Array, text jsonx.LazyText) error {
	for _, chunk := range text.Chunks() {
		b := chunk.Blob
		if b == nil {
			if err := e.encodeString(out, chunk.Text); err != nil {
				return err
			}
			continue
		}
		data, err := e.files.Get(ctx, b.FileKey)
		if err != nil {
			return err
		}
		switch {
		case data == nil:
			return fmt.Errorf("External lazy-text blob missing while re-staging: %s", b.FileKey)
		case int64(len(data)) != b.RawByteLength:
			return fmt.Errorf("External lazy-text blob size mismatch while re-staging %s: expected %d, got %d", b.FileKey, b.RawByteLength, len(data))
		case sha256Hex(data) != b.SHA256:
			return fmt.Errorf("External lazy-text blob hash mismatch while re-staging: %s", b.FileKey)
		case b.TextHash == "" && !b.TextHashPresent:
			return fmt.Errorf("External lazy-text blob missing textHash while re-staging: %s", b.FileKey)
		}
		if err := e.addBlob(out, *b, data); err != nil {
			return err
		}
	}
	return nil
}

func (e *payloadEncoder) encodeItemValue(ctx context.Context, v jsonx.Value, spill bool) (jsonx.Value, error) {
	switch x := v.(type) {
	case string:
		if !spill || len(x) < blobSpillThresholdBytes {
			return x, nil
		}
		out := jsonx.NewArray()
		before := len(e.blobs)
		if err := e.encodeString(out, x); err != nil {
			return nil, err
		}
		if len(e.blobs) == before {
			return x, nil
		}
		return jsonx.NewObject(jsonx.M(lazyTextSentinel, out)), nil
	case jsonx.LazyText:
		if !spill {
			return jsonx.UnspillText(ctx, x, e.files, nil)
		}
		out := jsonx.NewArray()
		if err := e.encodeLazyText(ctx, out, x); err != nil {
			return nil, err
		}
		return jsonx.NewObject(jsonx.M(lazyTextSentinel, out)), nil
	case *jsonx.Array:
		a := jsonx.NewArray()
		for _, item := range x.All() {
			y, err := e.encodeItemValue(ctx, item, spill)
			if err != nil {
				return nil, err
			}
			a.Append(y)
		}
		return a, nil
	case *jsonx.Object:
		o := jsonx.NewObject()
		for k, item := range x.All() {
			if item == jsonx.Undefined {
				continue
			}
			y, err := e.encodeItemValue(ctx, item, spill && !nonSpilledKeys[k])
			if err != nil {
				return nil, err
			}
			if k != "__proto__" {
				o.Set(k, y)
			}
		}
		if o.Len() == 1 && (o.Has(lazyTextSentinel) || o.Has(escapedObjectSentinel)) {
			return jsonx.NewObject(jsonx.M(escapedObjectSentinel, o)), nil
		}
		return o, nil
	default:
		return v, nil
	}
}

func (d *database) preparePayload(ctx context.Context, item StoredOpenAIResponsesItem, h *responsesHasher, files platform.FileStore) (preparedPayload, error) {
	e := payloadEncoder{database: d, files: files, hasher: h, blobs: []payloadBlob{},
		path: sha256Hex([]byte(jsonx.ToWellFormed(item.APIKeyID))) + "/" + sha256Hex([]byte(jsonx.ToWellFormed(item.scopedKey()))) + "/"}
	var p preparedPayload
	value, err := e.encodeItemValue(ctx, item.Payload.Field("item"), true)
	if err != nil {
		return p, err
	}
	skeleton, err := jsonx.Encode(jsonx.NewObject(jsonx.M("item", value)))
	if err != nil {
		return p, err
	}
	body := platform.GzipBytes(skeleton)
	p.sha256 = sha256Hex(body)
	p.blobs = e.blobs
	descriptor := jsonx.NewObject(jsonx.M("version", jsonx.Int(3)), jsonx.M("storage", "inline"), jsonx.M("encoding", "gzip"), jsonx.M("sha256", p.sha256))
	if base64.StdEncoding.EncodedLen(len(body)) <= inlinePayloadLimitBytes {
		descriptor.Set("payload", base64.StdEncoding.EncodeToString(body))
		p.payloadJSON = encodeJSON(descriptor)
		if len(p.payloadJSON) <= inlinePayloadLimitBytes {
			return p, nil
		}
		descriptor.Delete("payload")
	}
	key, err := e.fileKey(itemFileRoot, p.sha256, ".gz")
	if err != nil {
		return p, err
	}
	p.file = &payloadFile{key, body}
	descriptor.Set("storage", "file")
	descriptor.Set("byteLength", jsonx.Int(int64(len(body))))
	p.payloadJSON = encodeJSON(descriptor)
	return p, nil
}
