package repo

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

const (
	blobSpillThresholdBytes = 32768
	inlinePayloadLimitBytes = 65536
	itemFileRoot            = "responses-items/v3/objects/"
	blobFileRoot            = "responses-items/v3/blobs/"
	lazyTextSentinel        = "$flowayLazyText"
	escapedObjectSentinel   = "$flowayEscaped"
)

var sha256Pattern = regexp.MustCompile("^[0-9a-f]{64}$")

type payloadFile struct {
	Key  string
	Body []byte
}

type payloadBlob struct {
	SourceFileKey *string
	BlobIndex     int
	FileKey       string
	Body          []byte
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

func payloadSource(files platform.FileStore, source []platform.FileStore) platform.FileStore {
	if len(source) != 0 && source[0] != nil {
		return source[0]
	}
	return files
}

func (p preparedPayload) write(ctx context.Context, files platform.FileStore, source ...platform.FileStore) error {
	writes := make([]payloadFile, 0, 1+len(p.blobs))
	if p.file != nil {
		writes = append(writes, *p.file)
	}
	for _, b := range p.blobs {
		if b.SourceFileKey == nil {
			writes = append(writes, payloadFile{b.FileKey, b.Body})
		}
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
	input := payloadSource(files, source)
	for _, b := range p.blobs {
		if b.SourceFileKey == nil {
			continue
		}
		stream, err := input.GetStream(ctx, *b.SourceFileKey)
		if err != nil {
			return err
		}
		if stream == nil {
			return fmt.Errorf("External lazy-text blob missing while re-staging: %s", *b.SourceFileKey)
		}
		err = files.PutStream(ctx, b.FileKey, stream)
		stream.Close()
		if err != nil {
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

func (e *payloadEncoder) fileKey(root, prefix, ext string) (string, error) {
	suffix, err := e.randomBytes(16)
	if err != nil {
		return "", err
	}
	return root + e.path + prefix + base64.RawURLEncoding.EncodeToString(suffix) + ext, nil
}

func (e *payloadEncoder) addBlob(out *jsonx.Array, b jsonx.BlobRef, body []byte) error {
	ext := ".txt"
	if b.Encoding == jsonx.BlobBase64Binary {
		ext = ".bin"
	}
	key, err := e.fileKey(blobFileRoot, "", ext)
	if err != nil {
		return err
	}
	blob := payloadBlob{BlobIndex: len(e.blobs), FileKey: key, Body: body}
	if body == nil {
		blob.SourceFileKey = &b.FileKey
	}
	e.blobs = append(e.blobs, blob)
	out.Append(jsonx.NewObject(jsonx.M("k", key), jsonx.M("e", string(b.Encoding)), jsonx.M("rb", jsonx.Int(b.RawByteLength)),
		jsonx.M("tb", jsonx.Int(b.TextByteLength)), jsonx.M("jb", jsonx.Int(b.JSONEscapedByteLength)), jsonx.M("ph", b.TextHash)))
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

func (e *payloadEncoder) spillBase64(out *jsonx.Array, text string, data []byte) error {
	n := int64(len(text))
	return e.addBlob(out, jsonx.BlobRef{Encoding: jsonx.BlobBase64Binary, RawByteLength: int64(len(data)), TextByteLength: n, JSONEscapedByteLength: n,
		TextHash: e.hasher.key.HashString(text).HashHex()}, data)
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
	if prefix := jsonx.ExtractInlineURLPrefix(text); len(prefix) < len(text) {
		appendInline(out, prefix)
		text = text[len(prefix):]
	}
	raw := []byte(text)
	n := int64(len(raw))
	return e.addBlob(out, jsonx.BlobRef{Encoding: jsonx.BlobUTF8, RawByteLength: n, TextByteLength: n, JSONEscapedByteLength: jsonx.JSONEscapedUTF8ByteLength(raw),
		TextHash: e.hasher.key.HashBytes(raw).HashHex()}, raw)
}

func (e *payloadEncoder) encodeLazyText(out *jsonx.Array, text jsonx.LazyText) error {
	for _, chunk := range text.Chunks() {
		b := chunk.Blob
		if b == nil {
			if err := e.encodeString(out, chunk.Text); err != nil {
				return err
			}
			continue
		}
		if b.TextHash == "" && !b.TextHashPresent {
			return fmt.Errorf("External lazy-text blob missing textHash while re-staging: %s", b.FileKey)
		}
		if err := e.addBlob(out, *b, nil); err != nil {
			return err
		}
	}
	return nil
}

func (e *payloadEncoder) encodeItemValue(ctx context.Context, v jsonx.Value, schema *jsonx.SpillSchema) (jsonx.Value, error) {
	switch x := v.(type) {
	case string:
		if !schema.AllowsText() || len(x) < blobSpillThresholdBytes {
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
		if !schema.AllowsText() {
			return jsonx.UnspillText(ctx, x, e.files, nil)
		}
		out := jsonx.NewArray()
		if err := e.encodeLazyText(out, x); err != nil {
			return nil, err
		}
		return jsonx.NewObject(jsonx.M(lazyTextSentinel, out)), nil
	case *jsonx.Array:
		a := jsonx.NewArray()
		for _, item := range x.All() {
			y, err := e.encodeItemValue(ctx, item, schema.Item())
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
			y, err := e.encodeItemValue(ctx, item, schema.Field(k))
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
	value, err := e.encodeItemValue(ctx, item.Payload.Field("item"), protocol.ItemSpillSchema)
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
	key, err := e.fileKey(itemFileRoot, p.sha256+"-", ".gz")
	if err != nil {
		return p, err
	}
	p.file = &payloadFile{key, body}
	descriptor.Set("storage", "file")
	descriptor.Set("byteLength", jsonx.Int(int64(len(body))))
	p.payloadJSON = encodeJSON(descriptor)
	return p, nil
}
