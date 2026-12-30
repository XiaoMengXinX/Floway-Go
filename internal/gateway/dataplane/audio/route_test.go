package audio

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
)

func TestLazyTranscriptionUpload(t *testing.T) {
	blob := jsonx.BlobRef{FileKey: "audio", Encoding: jsonx.BlobBase64Binary, RawByteLength: 131072}
	file := &protocol.UploadedFile{Name: "clip.wav", MediaType: "audio/wav", Lazy: &protocol.LazyFileContent{Base64: jsonx.NewText(jsonx.BlobChunk(blob)).(jsonx.LazyText), ByteLength: 131072}}
	body := common.HTTPRequestBody{Kind: common.BodyMultipart, Parts: []protocol.HTTPMultipartPart{
		{Name: "model", Value: "m"}, {Name: "file", File: file}, {Name: "stream", Value: "true"},
	}}
	model, stream, message := parseForm("multipart/form-data", body)
	if model != "m" || !stream || message != "" {
		t.Fatal(model, stream, message)
	}
	request := openaiaudio.TranscriptionRequest{Entries: body.Parts}
	out := request.ModelFieldBody("upstream")
	if out.Parts[0].File != file || out.Parts[2].Value != "upstream" {
		t.Fatal(out.Parts)
	}
}
