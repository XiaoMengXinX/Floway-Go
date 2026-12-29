package contracts

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type (
	// DumpMetadata is a value of [DumpMetadataSchema].
	DumpMetadata = *jsonx.Object
	// DumpCapture is a value of [DumpCaptureSchema].
	DumpCapture = *jsonx.Object
	// DumpErrorMeta is a value of [DumpErrorSchema].
	DumpErrorMeta = *jsonx.Object
	// DumpUpstreamRef is a value of [DumpUpstreamRefSchema].
	DumpUpstreamRef = *jsonx.Object
	// DumpStreamEvent is a value of [DumpStreamEventSchema].
	DumpStreamEvent = *jsonx.Object
	// DumpRecordID identifies a dump.
	DumpRecordID = string
)

// DumpHeader is a header field.
type DumpHeader struct{ Name, Value string }

// DumpWriteRecord is a dump to be stored.
type DumpWriteRecord struct {
	Capture  *DumpWriteCapture // nil unless HTTP traffic is captured
	Meta     DumpMetadata
	Request  DumpWriteRequest
	Response StoredDumpResponse
}

// DumpWriteRequest is the request of a client.
type DumpWriteRequest struct {
	Method  string
	Path    string
	Headers []DumpHeader
	Body    DumpRequestBody
}

// DumpRequestBody holds raw bytes or a staged request file.
type DumpRequestBody struct {
	Kind       string // "bytes" or "spilled"
	Bytes      []byte
	Encoding   string // "utf8" or "base64"
	FileKey    string
	ByteLength int64
}

func (b DumpRequestBody) Length() int64 {
	if b.Kind == "spilled" {
		return b.ByteLength
	}
	return int64(len(b.Bytes))
}

// DumpBlobBody identifies a staged blob by its index in the capture session.
type DumpBlobBody struct {
	DumpRequestBody
	BlobIndex int
}

type StoredDumpUpstreamBody struct {
	Type   string
	Events []DumpStreamEvent
	Body   DumpBlobBody
}

// StoredDumpUpstreamResponse is a response in the protocol of its sender.
type StoredDumpUpstreamResponse struct {
	Status  *int // nil if there was none
	Headers []DumpHeader
	Body    StoredDumpUpstreamBody
}

// StoredDumpResponse is the response to a client.
type StoredDumpResponse struct {
	Status  *int
	Headers []DumpHeader
	Body    StoredDumpResponseBody
	// Upstream is set if the response was translated from another protocol and
	// the upstream sent something.
	Upstream *StoredDumpUpstreamResponse
}

// StoredDumpResponseBody is a body in one of three forms.
type StoredDumpResponseBody struct {
	Type   string            // "stream", "bytes" or "none"
	Events []DumpStreamEvent // of a stream
	Bytes  []byte
}

// DumpWriteCapture is the form of [DumpCapture] with raw or spilled bodies.
type DumpWriteCapture struct {
	Exchanges []DumpWriteExchange
	Response  *DumpWriteResponse // may be nil
}

// DumpWriteExchange is an HTTP request to an upstream.
type DumpWriteExchange struct {
	UpstreamID string
	URL        string
	Method     string
	Headers    []DumpHeader
	Body       DumpBlobBody
	Response   *DumpWriteExchangeResponse // nil if there was none
	Error      *string
}

// DumpWriteResponse is a body as far as it was received.
type DumpWriteResponse struct {
	Body     DumpBlobBody
	Complete bool
	Error    *string
}

// DumpWriteExchangeResponse is the response of an upstream.
type DumpWriteExchangeResponse struct {
	DumpWriteResponse
	Status  int
	Headers []DumpHeader
}
