package image

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestJSONEditReferenceIdentity(t *testing.T) {
	t.Parallel()
	source := jsonx.NewObject(jsonx.M("image_url", "https://example.org/input"), jsonx.M("extra", true))
	mask := jsonx.NewObject(jsonx.M("file_id", "mask"))
	images := jsonx.NewArray(source)
	input := jsonx.NewObject(jsonx.M("model", "m"), jsonx.M("images", images), jsonx.M("mask", mask), jsonx.M("__proto__", "original"))
	model, edit, msg := ParseJSONOpenAIImagesEdit(common.HTTPRequestBody{Kind: common.BodyJSON, Value: input})
	if msg != "" || model != "m" {
		t.Fatalf("model=%q message=%q", model, msg)
	}
	if len(edit.Images) != 1 || edit.Images[0].Reference != source || edit.Mask == nil || edit.Mask.Reference != mask {
		t.Fatal("image and mask must retain the original references")
	}
	if edit.Parameters.Len() != 1 || edit.Parameters.Field("__proto__") != "original" {
		t.Fatal("expected only the extra JSON parameter")
	}
	edit.Parameters.Set("__proto__", "updated")
	if input.Field("__proto__") != "original" || input.Field("mask") != mask || input.Field("images") != images || input.Field("model") != "m" {
		t.Fatal("parsed parameters changed the request body")
	}
}

type editBlobs map[string][]byte

func (b editBlobs) Get(_ context.Context, key string) ([]byte, error) { return b[key], nil }
func (b editBlobs) GetStream(_ context.Context, key string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(b[key])), nil
}

func TestLazyEditMultipart(t *testing.T) {
	data := bytes.Repeat([]byte{0x89, 'P', 'N', 'G', 13, 10, 26, 10}, 400000)
	n := int64(base64.StdEncoding.EncodedLen(len(data)))
	blob := jsonx.BlobRef{FileKey: "png", Encoding: jsonx.BlobBase64Binary, RawByteLength: int64(len(data)), TextByteLength: n, JSONEscapedByteLength: n}
	url := jsonx.NewText(jsonx.InlineChunk("data:image/png;base64,"), jsonx.BlobChunk(blob))
	source := jsonx.NewObject(jsonx.M("image_url", url))
	input := jsonx.NewObject(jsonx.M("model", "m"), jsonx.M("images", jsonx.NewArray(source)))
	model, edit, msg := ParseJSONOpenAIImagesEdit(common.HTTPRequestBody{Kind: common.BodyJSON, Value: input})
	if msg != "" || edit.Images[0].Kind != openaiimages.EditsInline || edit.Images[0].Reference != source {
		t.Fatalf("edit=%v message=%q", edit, msg)
	}
	body := openaiimages.EditsBody(edit, model)
	if body.Kind != protocol.BodyMultipart || body.Parts[0].File.Lazy == nil {
		t.Fatal("expected a lazy multipart upload")
	}
	encoded, typ, err := core.EncodeMultipartBody(body.Parts, editBlobs{"png": data})
	if err != nil {
		t.Fatal(err)
	}
	reader, err := encoded.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	_, params, err := mime.ParseMediaType(typ)
	if err != nil {
		t.Fatal(err)
	}
	part, err := multipart.NewReader(reader, params["boundary"]).NextPart()
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(part)
	if err != nil || part.FormName() != "image" || part.Header.Get("Content-Type") != "image/png" || !bytes.Equal(got, data) {
		t.Fatalf("part=%v size=%d err=%v", part.Header, len(got), err)
	}
}

func TestLazyEditReferences(t *testing.T) {
	blob := jsonx.BlobChunk(jsonx.BlobRef{FileKey: "blob", Encoding: jsonx.BlobUTF8, RawByteLength: 4, TextByteLength: 4, JSONEscapedByteLength: 4})
	url := func(prefix string) jsonx.Value { return jsonx.NewText(jsonx.InlineChunk(prefix), blob) }
	image := jsonx.NewObject(jsonx.M("image_url", url("data:text/plain;base64,")))
	mask := jsonx.NewObject(jsonx.M("image_url", url("data:IMAGE/PNG;charset=utf-8;base64,")))
	input := jsonx.NewObject(jsonx.M("model", "m"), jsonx.M("images", jsonx.NewArray(image)), jsonx.M("mask", mask))
	body := common.HTTPRequestBody{Kind: common.BodyJSON, Value: input}
	_, edit, msg := ParseJSONOpenAIImagesEdit(body)
	if msg != "" || edit.Images[0].Kind != openaiimages.EditsReference || edit.Mask.Kind != openaiimages.EditsInline || edit.Mask.Reference != mask {
		t.Fatalf("edit=%v message=%q", edit, msg)
	}
	image.Set("file_id", nil)
	mask.Delete("image_url")
	mask.Set("file_id", url(""))
	const suffix = " must contain exactly one string field: image_url or file_id."
	if _, _, msg := ParseJSONOpenAIImagesEdit(body); msg != "OpenAI Images Edits images[0]"+suffix {
		t.Fatal(msg)
	}
	image.Delete("file_id")
	if _, _, msg := ParseJSONOpenAIImagesEdit(body); msg != "OpenAI Images Edits mask"+suffix {
		t.Fatal(msg)
	}
}

func TestLazyEditFileAndMask(t *testing.T) {
	upload := func(key string) *protocol.UploadedFile {
		blob := jsonx.BlobRef{FileKey: key, Encoding: jsonx.BlobBase64Binary, RawByteLength: 131072}
		return &protocol.UploadedFile{Name: key + ".png", MediaType: "image/png", Lazy: &protocol.LazyFileContent{Base64: jsonx.NewText(jsonx.BlobChunk(blob)).(jsonx.LazyText), ByteLength: 131072}}
	}
	image, mask := upload("image"), upload("mask")
	body := common.HTTPRequestBody{Kind: common.BodyMultipart, Parts: []protocol.HTTPMultipartPart{
		{Name: "model", Value: "m"}, {Name: "image[]", File: image}, {Name: "mask", File: mask},
	}}
	model, edit, message := ParseMultipartOpenAIImagesEdit(body)
	if model != "m" || message != "" || edit.Images[0].File != image || edit.Mask.File != mask {
		t.Fatal(model, edit, message)
	}
}
