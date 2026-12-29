package imagecommon

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/images"
)

func parseDataURLText(text, path string) (images.InlineImage, error) {
	parsed, ok := protocol.ParseBase64ImageDataURL(text)
	if !ok {
		return images.InlineImage{}, inputError(path+".image_url", path+" image_url is not a valid base64 image data URL.")
	}
	return images.InlineImage{MIMEType: parsed.MimeType, Data: parsed.Base64}, nil
}

func matchLazyDataURL(value jsonx.LazyText, path string) (images.InlineImage, bool, error) {
	match, ok, err := jsonx.MatchInlineDataURLPrefix(value)
	if err != nil {
		return images.InlineImage{}, false, err
	}
	if !ok {
		return images.InlineImage{}, false, nil
	}
	if !protocol.IsImageMediaType(match.MimeType) {
		return images.InlineImage{}, true, inputError(path+".image_url", fmt.Sprintf("%s has unsupported non-image MIME type '%s'.", path, match.MimeType))
	}
	return images.InlineImage{MIMEType: protocol.MediaTypeEssence(match.MimeType), Data: match.Rest}, true, nil
}

func uploadSource(ctx context.Context, file *protocol.UploadedFile, path string, store jsonx.BlobStore) (images.InlineImage, error) {
	var image images.InlineImage
	if protocol.IsImageMediaType(file.MediaType) {
		image.MIMEType = protocol.MediaTypeEssence(file.MediaType)
	}
	if file.Lazy != nil {
		image.Data = file.Lazy.Base64
		if image.MIMEType == "" {
			prefix, err := common.ReadLazyImageHeaderPrefix(ctx, file.Lazy.Base64, common.ImageHeaderSniffBytes, store)
			if err != nil {
				return images.InlineImage{}, err
			}
			image.MIMEType = common.SniffImageMIMEFromPrefix(prefix)
		}
	} else {
		if mime := common.SniffImageMIMEFromPrefix(file.Bytes); mime != "" {
			image.MIMEType = mime
		}
		image.Data = base64.StdEncoding.EncodeToString(file.Bytes)
	}
	if image.MIMEType == "" {
		return images.InlineImage{}, inputError(path, fmt.Sprintf("%s has unsupported image MIME type '%s'.", path, file.MediaType))
	}
	return image, nil
}

func remoteSource(ctx context.Context, url, path string, fetch common.ExternalImageFetcher) (images.InlineImage, error) {
	r, err := fetch(ctx, url)
	if err != nil || r.Type != "success" {
		if ctx.Err() != nil {
			return images.InlineImage{}, context.Cause(ctx)
		}
		if err != nil {
			return images.InlineImage{}, err
		}
		detail := r.Type
		switch r.Type {
		case "http-error":
			detail = fmt.Sprintf("HTTP %d", r.Status)
		case "too-large":
			detail = fmt.Sprintf("exceeded %d byte limit", r.LimitBytes)
		case "transport-error":
			detail = r.Err.Error()
		}
		return images.InlineImage{}, inputError(path+".image_url", fmt.Sprintf("Failed to fetch %s reference URL: %s.", path, detail))
	}
	mime := common.SniffImageMIMEFromPrefix(r.Data)
	if mime == "" && r.MediaType != nil && protocol.IsImageMediaType(*r.MediaType) {
		mime = protocol.MediaTypeEssence(*r.MediaType)
	}
	if mime == "" {
		return images.InlineImage{}, inputError(path+".image_url", "Fetched "+path+" reference URL did not contain a supported image.")
	}
	return images.InlineImage{MIMEType: mime, Data: base64.StdEncoding.EncodeToString(r.Data)}, nil
}

func resolveSource(ctx context.Context, src openaiimages.EditsSource, path string, store jsonx.BlobStore, fetch common.ExternalImageFetcher) (images.InlineImage, error) {
	if src.Kind == openaiimages.EditsUpload {
		return uploadSource(ctx, src.File, path, store)
	}
	if src.Reference.Has("file_id") {
		return images.InlineImage{}, inputError(path+".file_id", "Translated image targets do not support 'file_id' image references.")
	}
	value := src.Reference.Field("image_url")
	if lazy, ok := value.(jsonx.LazyText); ok {
		if image, match, err := matchLazyDataURL(lazy, path); match {
			return image, err
		}
	}
	text, err := jsonx.UnspillText(ctx, value, store, nil)
	if err != nil {
		return images.InlineImage{}, err
	}
	trimmed := jsonx.Trim(text)
	if src.Kind == openaiimages.EditsInline || len(trimmed) >= 5 && strings.EqualFold(trimmed[:5], "data:") {
		return parseDataURLText(text, path)
	}
	return remoteSource(ctx, text, path, fetch)
}

// ResolveOpenAIImagesEditsSourcesToInline resolves sources in order with a per-attempt URL cache.
func ResolveOpenAIImagesEditsSourcesToInline(ctx context.Context, sources []openaiimages.EditsSource, s *common.GatewayServices) ([]images.InlineImage, error) {
	fetch := common.NewExternalImageFetcher(s.ExternalResourceFetcher, common.ExternalImageFetcherOptions{})
	result := make([]images.InlineImage, 0, len(sources))
	for i, source := range sources {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		image, err := resolveSource(ctx, source, fmt.Sprintf("images[%d]", i), s.FileStore, fetch)
		if err != nil {
			return nil, err
		}
		result = append(result, image)
	}
	return result, nil
}
