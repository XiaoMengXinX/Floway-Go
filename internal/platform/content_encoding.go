package platform

import (
	"bytes"
	"io"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// GunzipBytes decompresses a single gzip member with the strictness of
// [httpx.NewGzipReader], which is its streaming counterpart.
func GunzipBytes(data []byte) ([]byte, error) {
	reader := httpx.NewGzipReader(io.NopCloser(bytes.NewReader(data)))
	defer reader.Close()
	decoded, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	return decoded, nil
}

// ContentEncoder applies one content coding to a complete response body.
type ContentEncoder struct {
	Coding string
	Encode func(data []byte) []byte
}

var (
	portableEncoders = []ContentEncoder{{"gzip", GzipBytes}, {"deflate", deflateBytes}}
	contentEncoders  = portableEncoders
)

// InitContentEncoders registers encoders in addition to gzip and deflate. One
// for the same coding replaces the built-in one in its place.
func InitContentEncoders(encoders []ContentEncoder, factory ...EncodedResponseFactory) {
	encodedResponseFactory = defaultEncodedResponse
	if len(factory) > 0 {
		encodedResponseFactory = factory[0]
	}
	merged := slices.Clone(portableEncoders)
	for _, encoder := range encoders {
		at := slices.IndexFunc(merged, func(e ContentEncoder) bool { return e.Coding == encoder.Coding })
		if at < 0 {
			merged = append(merged, encoder)
		} else {
			merged[at] = encoder
		}
	}
	contentEncoders = merged
}

// ContentEncoders returns the available encoders by preference.
func ContentEncoders() []ContentEncoder { return contentEncoders }

type EncodedResponseFactory func([]byte, httpx.Response) (*httpx.Response, error)

var encodedResponseFactory EncodedResponseFactory = defaultEncodedResponse

// BodyResponseStatus applies the Web IDL unsigned short conversion and Response checks.
func BodyResponseStatus(status int, text string) (int, error) {
	status = int(uint16(status))
	if status < 200 || status > 599 {
		return 0, jsonx.RangeErrorf("init[\"status\"] must be in the range of 200 to 599, inclusive.")
	}
	for _, c := range text {
		if c < 32 && c != 9 || c == 127 || c > 255 {
			return 0, jsonx.TypeErrorf("Invalid statusText")
		}
	}
	switch status {
	case 204, 205, 304:
		return 0, jsonx.TypeErrorf("Response constructor: Invalid response status code %d", status)
	}
	return status, nil
}

func defaultEncodedResponse(data []byte, init httpx.Response) (*httpx.Response, error) {
	if init.Status == 0 {
		init.Status = 200
	}
	status, err := BodyResponseStatus(init.Status, init.StatusText)
	if err != nil {
		return nil, err
	}
	init.Status = status
	init.Body = io.NopCloser(bytes.NewReader(bytes.Clone(data)))
	return &init, nil
}

func CreateEncodedResponse(data []byte, init httpx.Response) (*httpx.Response, error) {
	return encodedResponseFactory(data, init)
}
