package decision

import (
	"context"
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestSecretContentType(t *testing.T) {
	headers := pipeline.Headers{pipeline.Hidden("content-type", pipeline.NewSecret("application/json"))}
	req := pipeline.NewRecord(common.InboundHTTPBody.Of(common.HTTPRequestBody{Kind: common.BodyJSON}), core.InboundHTTPHeaders.Of(headers))
	for _, source := range []wire.Protocol{wire.OpenAIDecisions, wire.GeminiDecisions} {
		_, _, err := parseRequest(t.Context(), source, req, nil)
		if err == nil || err.Error() != "Header \"content-type\" holds a Secret value and cannot be read as plain text" {
			t.Fatalf("%s: %v", source, err)
		}
	}
}

type missingImageStore struct {
	platform.FileStore
}

func (missingImageStore) GetRange(context.Context, string, int64, int64) ([]byte, error) {
	return nil, nil
}

func TestDecisionMissingMultipartBlob(t *testing.T) {
	terminal := pipeline.MustTerminal(pipeline.TerminalDef{
		Name:     "unexpected-dispatch",
		Request:  pipeline.Spec{core.InboundHTTPHeaders.Required(), common.ModelID.Required(), core.Payload.Required()},
		Response: common.InboundHTTPResponse,
		Execute: func(context.Context, pipeline.Record, *pipeline.StageScope) (pipeline.Record, error) {
			return pipeline.Record{}, errors.New("unexpected dispatch")
		},
	})
	compiled, err := pipeline.Compile(pipeline.MustCompose(pipeline.PipelineDef{
		Name: "test-parse-decision", Spaces: []*pipeline.Space{common.GatewaySpace, core.UpstreamSpace},
		Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse,
		Stages: []pipeline.Stage{CreateParseDecisionHTTPStage(wire.TypesafeSystemOne), terminal},
	}))
	if err != nil {
		t.Fatal(err)
	}
	host := pipeline.NewHost(t.Context(), pipeline.HostOptions{})
	defer host.Close()
	blob := jsonx.BlobRef{FileKey: "missing", Encoding: jsonx.BlobBase64Binary, RawByteLength: 256}
	file := &protocol.UploadedFile{Lazy: &protocol.LazyFileContent{Base64: jsonx.NewText(jsonx.BlobChunk(blob)).(jsonx.LazyText), ByteLength: 256}}
	body := common.HTTPRequestBody{Kind: common.BodyMultipart, Parts: []protocol.HTTPMultipartPart{
		{Name: "request", Value: `{"assets":{"ref":{"part":"image"}}}`},
		{Name: "image", File: file},
	}}
	req := pipeline.NewRecord(common.InboundHTTPURL.Of("https://example.test/v1/systemone"), common.InboundHTTPMethod.Of("POST"), common.InboundHTTPBody.Of(body), core.InboundHTTPHeaders.Of(pipeline.Headers{pipeline.Plain("content-type", "multipart/form-data")}))
	call := host.Run(compiled, req, &common.GatewayServices{FileStore: missingImageStore{}})
	_, err = call.Wait()
	if !errors.As(err, new(*jsonx.LazyTextBlobError)) || err.Error() != "External lazy-text blob missing: missing" {
		t.Fatal(err)
	}
	res := TypesafeSystemOneRoute.RenderHostError(common.HostError{Error: err})
	if status := common.InboundHTTPResponseKey.Get(res).Head.Status; status != 500 {
		t.Fatal(status)
	}
}
