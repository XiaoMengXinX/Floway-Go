package imagecommon

import (
	"context"
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/images"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func TestCancelDuringReferenceFetch(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	cause := errors.New("client gone")
	started := make(chan struct{})
	calls := 0
	services := &common.GatewayServices{ExternalResourceFetcher: func(signal context.Context, url *weburl.URL) (*httpx.Response, error) {
		calls++
		if calls == 1 {
			close(started)
		}
		<-signal.Done()
		return nil, signal.Err()
	}}
	reference := func(url string) openaiimages.EditsSource {
		return openaiimages.EditsSource{Kind: openaiimages.EditsReference, Reference: jsonx.NewObject(jsonx.M("image_url", url))}
	}
	go func() {
		select {
		case <-started:
			cancel(cause)
		case <-ctx.Done():
		}
	}()
	sources := []openaiimages.EditsSource{reference("https://example.org/first"), reference("https://example.org/second")}
	got, err := ResolveOpenAIImagesEditsSourcesToInline(ctx, sources, services)
	if err != cause || got != nil || calls != 1 {
		t.Fatalf("images=%v, err=%v, calls=%d", got, err, calls)
	}
}

type prefixStore struct {
	platform.FileStore
	data    string
	lengths []int64
}

func (s *prefixStore) GetRange(_ context.Context, key string, offset, length int64) ([]byte, error) {
	s.lengths = append(s.lengths, length)
	return []byte(s.data[offset : offset+length]), nil
}

func TestLazyUploadReadsOnlyHeader(t *testing.T) {
	t.Parallel()
	const data = "RIFF1234WEBPmore encoded bytes"
	store := &prefixStore{data: data}
	lazy := jsonx.NewText(jsonx.BlobChunk(jsonx.BlobRef{
		FileKey: "file", Encoding: jsonx.BlobBase64Binary, RawByteLength: int64(len(data)), TextByteLength: 40, JSONEscapedByteLength: 40,
	}))
	file, err := PrepareOpenAIImagesEditsUploadFromInline(t.Context(), images.InlineImage{MIMEType: "image/jpeg", Data: lazy}, 2, &common.GatewayServices{FileStore: store})
	if err != nil {
		t.Fatal(err)
	}
	if file.Name != "image_2.webp" || file.Lazy == nil || file.Lazy.Base64 != lazy || file.Lazy.ByteLength != int64(len(data)) {
		t.Fatalf("unexpected upload %+v", file)
	}
	if len(store.lengths) != 1 || store.lengths[0] != 12 {
		t.Fatalf("unexpected read lengths %v", store.lengths)
	}
}
