package imagecommon

import (
	"context"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/images"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func inputError(param, message string) *shared.InputError {
	return &shared.InputError{Message: message, Param: &param, Code: new("invalid_value")}
}

func decodeBase64InputBytes(data string) ([]byte, error) {
	b, err := jsonx.DecodeForgivingBase64(data)
	if err != nil {
		return nil, inputError("contents", "Failed to decode input image: "+err.Error())
	}
	return b, nil
}

func uploadedImage(index int, mime string) *protocol.UploadedFile {
	return &protocol.UploadedFile{Name: fmt.Sprintf("image_%d.%s", index, common.EditFileExt(mime)), MediaType: mime}
}

func transcodeInputImageToWebP(ctx context.Context, data []byte, index int, processor platform.ImageProcessor) (*protocol.UploadedFile, error) {
	b, err := processor.CompressToWebP(ctx, data, nil)
	if err != nil {
		return nil, inputError("contents", "Failed to decode input image: "+err.Error())
	}
	file := uploadedImage(index, "image/webp")
	file.Bytes = b
	return file, nil
}

func uploadMIME(data []byte, declared string) string {
	if detected := common.SniffImageMIMEFromPrefix(data); detected != "" {
		return common.EditSupportedMIME(detected)
	}
	return common.EditSupportedMIME(declared)
}

func prepareEagerUploadedImage(ctx context.Context, text, mime string, index int, processor platform.ImageProcessor) (*protocol.UploadedFile, error) {
	data, err := decodeBase64InputBytes(text)
	if err != nil {
		return nil, err
	}
	if supported := uploadMIME(data, mime); supported != "" {
		file := uploadedImage(index, supported)
		file.Bytes = data
		return file, nil
	}
	return transcodeInputImageToWebP(ctx, data, index, processor)
}

// PrepareOpenAIImagesEditsUploadFromInline keeps supported binary blobs lazy.
// Invalid image data returns *shared.InputError. Storage errors propagate directly.
func PrepareOpenAIImagesEditsUploadFromInline(ctx context.Context, raw images.InlineImage, index int, s *common.GatewayServices) (*protocol.UploadedFile, error) {
	if n, ok := jsonx.StrictLazyBase64DecodedLen(raw.Data); ok {
		lazy := raw.Data.(jsonx.LazyText)
		prefix, err := common.ReadLazyImageHeaderPrefix(ctx, lazy, common.ImageHeaderSniffBytes, s.FileStore)
		if err != nil {
			return nil, err
		}
		if supported := uploadMIME(prefix, raw.MIMEType); supported != "" {
			file := uploadedImage(index, supported)
			file.Lazy = &protocol.LazyFileContent{Base64: lazy, ByteLength: n}
			return file, nil
		}
		data, err := common.UnspillLazyImageBytes(ctx, lazy, s.FileStore)
		if err != nil {
			return nil, err
		}
		return transcodeInputImageToWebP(ctx, data, index, s.ImageProcessor)
	}
	text, err := jsonx.UnspillText(ctx, raw.Data, s.FileStore, nil)
	if err != nil {
		return nil, err
	}
	return prepareEagerUploadedImage(ctx, text, raw.MIMEType, index, s.ImageProcessor)
}
