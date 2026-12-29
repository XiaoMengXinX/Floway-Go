package openairesponses

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

type imageSource struct {
	data           []byte
	mime           string
	lazy           *protocol.LazyFileContent
	wireURL, param string
	after          *j.Object
}

func isRemoteImageSource(s *imageSource) bool { return s != nil && s.wireURL != "" }
func remoteURL(text string) bool {
	prefix := strings.ToLower(text[:min(8, len(text))])
	return strings.HasPrefix(prefix, "https://") || strings.HasPrefix(prefix, "http://")
}
func hasDataPrefix(text string) bool { return len(text) >= 5 && strings.EqualFold(text[:5], "data:") }
func outputFormatMIME(format string) string {
	if format == "jpeg" || format == "webp" {
		return "image/" + format
	}
	return "image/png"
}
func parseDataURLHeader(header string) (mime string, base64, ok bool) {
	if len(header) < 6 || !hasDataPrefix(header) || !strings.HasSuffix(header, ",") {
		return "", false, false
	}
	value := header[5 : len(header)-1]
	mime, _, _ = strings.Cut(value, ";")
	semi := strings.LastIndexByte(value, ';')
	return mime, semi >= 0 && strings.ToLower(value[semi+1:]) == "base64", true
}
func splitLazyDataURLTail(lazy j.LazyText, first string, comma int) j.LazyText {
	chunks := lazy.Chunks()[1:]
	if tail := first[comma+1:]; tail != "" {
		chunks = append([]j.LazyChunk{j.InlineChunk(tail)}, chunks...)
	}
	return j.NewText(chunks...).(j.LazyText)
}
func tryLazyImageSource(lazy j.LazyText, mime string) *imageSource {
	size, ok := j.StrictLazyBase64DecodedLen(lazy)
	if !ok {
		return nil
	}
	return &imageSource{mime: mime, lazy: &protocol.LazyFileContent{Base64: lazy, ByteLength: size}}
}
func lazySourceKey(lazy j.LazyText) string {
	var key strings.Builder
	for i, chunk := range lazy.Chunks() {
		if i > 0 {
			key.WriteByte(1)
		}
		if b := chunk.Blob; b != nil {
			fmt.Fprintf(&key, "b:%s\x00%s\x00%d\x00%s", b.FileKey, b.Encoding, b.RawByteLength, b.SHA256)
		} else {
			key.WriteString("i:")
			key.WriteString(chunk.Text)
		}
	}
	return key.String()
}

type imageDecodeCache map[string]*imageSource

func decodeInlineImage(text, fallback string, cache imageDecodeCache) *imageSource {
	if remoteURL(text) {
		return nil
	}
	mime := fallback
	if hasDataPrefix(text) {
		if comma := strings.IndexByte(text, ','); comma >= 0 {
			declared, base64, ok := parseDataURLHeader(text[:comma+1])
			if !ok || !base64 {
				return nil
			}
			if essence := protocol.MediaTypeEssence(declared); essence != "" {
				mime = essence
			}
			text = text[comma+1:]
		}
	}
	key := mime + "\x00" + text
	if cached, ok := cache[key]; ok {
		return cached
	}
	data, err := j.DecodeForgivingBase64(text)
	var source *imageSource
	if err == nil {
		source = &imageSource{data: data, mime: mime}
	}
	if cache != nil {
		cache[key] = source
	}
	return source
}

type imageDecodeFailure struct{ kind, mime string }

func inputImageHeader(header string) (string, imageDecodeFailure) {
	mime, base64, ok := parseDataURLHeader(header)
	if !ok {
		return "", imageDecodeFailure{kind: "invalid_format"}
	}
	if !protocol.IsImageMediaType(mime) {
		return "", imageDecodeFailure{"unsupported_mime", mime}
	}
	if !base64 {
		return "", imageDecodeFailure{kind: "missing_base64_separator"}
	}
	return protocol.MediaTypeEssence(mime), imageDecodeFailure{}
}
func decodeInputImageDataURL(text string, cache imageDecodeCache) (*imageSource, imageDecodeFailure) {
	comma := strings.IndexByte(text, ',')
	mime, failure := inputImageHeader(text[:comma+1])
	if failure.kind != "" {
		return nil, failure
	}
	source := decodeInlineImage(text, mime, cache)
	if source == nil {
		return nil, imageDecodeFailure{kind: "invalid_base64"}
	}
	return source, imageDecodeFailure{}
}
func lazyNeedsHeader(chunks []j.LazyChunk) bool {
	return len(chunks) > 1 && chunks[1].Blob != nil && chunks[1].Blob.Encoding == j.BlobUTF8
}
func inspectLazyInputImageURL(lazy j.LazyText) (*imageSource, imageDecodeFailure) {
	chunks := lazy.Chunks()
	invalid := imageDecodeFailure{kind: "invalid_format"}
	unspill := imageDecodeFailure{kind: "unspill"}
	if len(chunks) == 0 {
		return nil, invalid
	}
	if b := chunks[0].Blob; b != nil {
		if b.Encoding == j.BlobBase64Binary {
			return nil, invalid
		}
		return nil, unspill
	}
	first := chunks[0].Text
	if remoteURL(first) {
		return nil, unspill
	}
	comma := strings.IndexByte(first, ',')
	if comma < 0 {
		if lazyNeedsHeader(chunks) {
			return nil, unspill
		}
		return nil, invalid
	}
	mime, failure := inputImageHeader(first[:comma+1])
	if failure.kind != "" {
		return nil, failure
	}
	source := tryLazyImageSource(splitLazyDataURLTail(lazy, first, comma), mime)
	if source == nil {
		return nil, unspill
	}
	return source, imageDecodeFailure{}
}
func inspectLazyInlineImage(lazy j.LazyText, fallback string) (source *imageSource, unspill bool) {
	chunks := lazy.Chunks()
	if len(chunks) == 0 {
		return nil, false
	}
	first := chunks[0].Text
	if remoteURL(first) {
		return nil, true
	}
	if hasDataPrefix(first) {
		comma := strings.IndexByte(first, ',')
		if comma < 0 {
			return nil, lazyNeedsHeader(chunks)
		}
		mime, base64, ok := parseDataURLHeader(first[:comma+1])
		if !ok || !base64 {
			return nil, false
		}
		if essence := protocol.MediaTypeEssence(mime); essence != "" {
			fallback = essence
		}
		lazy = splitLazyDataURLTail(lazy, first, comma)
	}
	source = tryLazyImageSource(lazy, fallback)
	return source, source == nil
}
func unspillImageFields(ctx context.Context, payload *j.Object, store j.BlobStore, declared bool) (*j.Object, error) {
	value, err := j.UnspillFields(ctx, payload, store, func(parent *j.Object, key string) bool {
		if hType(parent) == "image_generation_call" && key == "revised_prompt" {
			return true
		}
		if !declared {
			return false
		}
		if key == "input_image_mask" && isHostedImageGenerationTool(parent) {
			lazy, ok := obj(parent, key).Field("image_url").(j.LazyText)
			if !ok {
				return false
			}
			_, unspill := inspectLazyInlineImage(lazy, "image/png")
			return unspill
		}
		lazy, ok := parent.Field(key).(j.LazyText)
		if !ok {
			return false
		}
		if hType(parent) == "input_image" && key == "image_url" {
			_, failure := inspectLazyInputImageURL(lazy)
			return failure.kind == "unspill"
		}
		if hType(parent) == "image_generation_call" && key == "result" {
			_, unspill := inspectLazyInlineImage(lazy, outputFormatMIME(str(parent, "output_format")))
			return unspill
		}
		return false
	})
	return hObj(value), err
}

const (
	maxRemoteImageTotalBytes  = 52428800
	invalidRemoteImageMessage = "The image data you provided does not represent a valid image. Please check your input and try again with one of the supported image formats: ['image/jpeg', 'image/png', 'image/gif', 'image/webp']."
	remoteImageTimeoutMessage = "Unable to download content from the provided URL before the timeout. Check that the URL is publicly accessible and responds promptly, or upload the file and provide a file_id instead."
	remoteMaskError           = "There was an issue with your request. Please check your inputs and try again"
)

func invalidRemoteURLError(param string) *j.Object {
	return hostedProblem("Invalid '"+param+"'. Expected a valid URL, but got a value with an invalid format.", param, "invalid_value")
}
func remoteInputError(source *imageSource, failure common.ExternalImageFetchResult) *j.Object {
	message, param := "Error while downloading file.", "url"
	switch failure.Type {
	case "invalid-url":
		return invalidRemoteURLError(source.param)
	case "invalid-image", "empty-body":
		message, param = invalidRemoteImageMessage, "input"
	case "timeout":
		message = remoteImageTimeoutMessage
	case "http-error", "invalid-redirect":
		message = fmt.Sprintf("Error while downloading file. Upstream status code: %d.", failure.Status)
	}
	return hostedProblem(message, param, "invalid_value")
}
func supportedImageMIMEFromBytes(data []byte) string {
	if _, ok := platform.DetectImageSize(data); !ok {
		return ""
	}
	return common.SniffImageMIMEFromPrefix(data)
}

type remoteMaterializer struct {
	fetch  common.ExternalImageFetcher
	cache  map[string]*imageSource
	byData map[*byte]*imageSource
	size   int
}

func createRemoteImageMaterializer(services *common.GatewayServices) *remoteMaterializer {
	return &remoteMaterializer{
		fetch:  common.NewExternalImageFetcher(services.ExternalResourceFetcher, common.ExternalImageFetcherOptions{}),
		cache:  make(map[string]*imageSource),
		byData: make(map[*byte]*imageSource),
	}
}
func (m *remoteMaterializer) materialize(ctx context.Context, source *imageSource, mask bool) (*j.Object, error) {
	if !isRemoteImageSource(source) {
		return nil, nil
	}
	fetched, err := m.fetch(ctx, source.wireURL)
	if err != nil {
		return nil, err
	}
	if fetched.Type == "success" {
		data := fetched.Data
		mime := supportedImageMIMEFromBytes(data)
		if mime == "" {
			fetched.Type = "invalid-image"
		} else {
			var key *byte
			if len(data) > 0 {
				key = &data[0]
			}
			cached := m.byData[key]
			if cached == nil {
				if m.size+len(data) > maxRemoteImageTotalBytes {
					fetched.Type = "aggregate-too-large"
				} else {
					m.size += len(data)
					cached = &imageSource{mime: mime, data: data}
					m.byData[key] = cached
				}
			}
			if fetched.Type == "success" {
				m.cache[source.wireURL] = cached
				return source.after, nil
			}
		}
	}
	if mask && fetched.Type != "invalid-url" {
		return hostedProblem(remoteMaskError, nil, nil), nil
	}
	return remoteInputError(source, fetched), nil
}

const imageSourceInvariant = "image_generation live source invariant violated after request validation: "

func (m *remoteMaterializer) cached(source *imageSource) (*imageSource, error) {
	if !isRemoteImageSource(source) {
		return source, nil
	}
	cached := m.cache[source.wireURL]
	if cached == nil {
		return nil, errors.New(imageSourceInvariant + "remote image URL was not materialized")
	}
	return cached, nil
}
func inputImageDecodeError(path string, failure imageDecodeFailure) *j.Object {
	var detail string
	switch failure.kind {
	case "invalid_format":
		return invalidRemoteURLError(path)
	case "unsupported_mime":
		detail = "unsupported MIME type '" + failure.mime + "'."
	case "missing_base64_separator":
		detail = "a value without the ';base64' separator."
	case "invalid_base64":
		detail = "an invalid base64-encoded value."
	}
	return hostedProblem("Invalid '"+path+"'. Expected a base64-encoded data URL with an image MIME type (e.g. 'data:image/png;base64,aW1nIGJ5dGVzIGhlcmU='), but got "+detail, path, "invalid_value")
}

type imagePart struct {
	item *j.Object
	path string
}

func inputImagesOf(item *j.Object, i int) []imagePart {
	var key string
	switch hType(item) {
	case "message":
		key = "content"
	case "function_call_output", "custom_tool_call_output":
		key = "output"
	default:
		return nil
	}
	var parts []imagePart
	for k, v := range arr(item, key).All() {
		if hType(hObj(v)) == "input_image" {
			parts = append(parts, imagePart{hObj(v), fmt.Sprintf("input[%d].%s[%d]", i, key, k)})
		}
	}
	return parts
}

type imageInspection struct {
	sources         []*imageSource
	native, gateway *j.Object
}

func createImageSourceInspector() imageDecodeCache { return make(imageDecodeCache) }
func (cache imageDecodeCache) inspectImageSourcesWithCache(input *j.Array) (imageInspection, error) {
	var result imageInspection
	for i, v := range input.All() {
		item := hObj(v)
		for _, part := range inputImagesOf(item, i) {
			url := part.item.Field("image_url")
			file := str(part.item, "file_id") != ""
			path := part.path
			param := path + ".image_url"
			switch {
			case nonEmptyImageText(url) && file:
				result.native = hostedProblem("Mutually exclusive parameters: '"+path+"'. Ensure you are only providing one of: 'file_id' or 'image_url'.", path, "mutually_exclusive_parameters")
				return result, nil
			case nonEmptyImageText(url):
				var source *imageSource
				var failure imageDecodeFailure
				if lazy, ok := url.(j.LazyText); ok {
					source, failure = inspectLazyInputImageURL(lazy)
					if failure.kind == "unspill" {
						return result, errors.New("Unspilled LazyText required in image_generation " + param)
					}
				} else if remoteURL(url.(string)) {
					source = &imageSource{wireURL: url.(string), param: param}
				} else {
					source, failure = decodeInputImageDataURL(url.(string), cache)
				}
				if failure.kind != "" {
					result.native = inputImageDecodeError(param, failure)
					return result, nil
				}
				result.sources = append(result.sources, source)
			case file:
				if result.gateway == nil {
					result.gateway = hostedProblem("Floway cannot use file IDs as edit sources; provide an inline image data URL or set image_generation.action to 'generate'.", path+".file_id", "unsupported_image_source")
				}
			default:
				result.native = hostedProblem("Missing mutually exclusive parameters: '"+path+"'. Ensure you are providing exactly one of: 'file_id' or 'image_url'.", path, "missing_mutually_exclusive_parameters")
				return result, nil
			}
		}
		if hType(item) == "image_generation_call" && nonEmptyImageText(item.Field("result")) {
			fallback := outputFormatMIME(str(item, "output_format"))
			var source *imageSource
			if lazy, ok := item.Field("result").(j.LazyText); ok {
				var unspill bool
				source, unspill = inspectLazyInlineImage(lazy, fallback)
				if unspill {
					return result, fmt.Errorf("Unspilled LazyText required in image_generation input[%d].result", i)
				}
			} else {
				source = decodeInlineImage(str(item, "result"), fallback, cache)
			}
			if source == nil {
				return result, fmt.Errorf("Stored image_generation_call at input[%d] contains invalid result bytes.", i)
			}
			result.sources = append(result.sources, source)
		}
	}
	return result, nil
}
func resolveImageOperation(config *imageConfig, inspection imageInspection) (string, []*imageSource, *j.Object) {
	if inspection.native != nil {
		return "", nil, inspection.native
	}
	if inspection.gateway != nil && config.action != "generate" {
		return "", nil, inspection.gateway
	}
	sources := inspection.sources
	editContext := len(sources) > 0 || config.mask != nil
	if config.action == "edit" || config.action == "auto" && editContext {
		if !editContext {
			issue := hostedProblem("ImageGenTool action 'edit' requires an image, mask, or previous context", "input", nil)
			issue.Set("errorType", "image_generation_user_error")
			return "", nil, issue
		}
		if len(sources) == 0 {
			sources = []*imageSource{config.mask}
		}
		return "edit", sources, nil
	}
	return "generate", nil, nil
}
