package contracts

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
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
	Body    PreparedDumpRequestBody
}

// PreparedDumpRequestBody is a body, possibly compressed for storage.
type PreparedDumpRequestBody struct {
	Encoding          string // "identity" or "gzip"
	Bytes             []byte
	DecodedByteLength int64
}

// StoredDumpUpstreamResponse is a response in the protocol of its sender.
type StoredDumpUpstreamResponse struct {
	Status  *int // nil if there was none
	Headers []DumpHeader
	Body    StoredDumpResponseBody
}

// StoredDumpResponse is the response to a client.
type StoredDumpResponse struct {
	StoredDumpUpstreamResponse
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

// DumpWriteCapture is the form of [DumpCapture] in which bodies are streams.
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
	Body       bodysource.Replayable
	Response   *DumpWriteExchangeResponse // nil if there was none
	Error      *string
}

// DumpWriteResponse is a body as far as it was received.
type DumpWriteResponse struct {
	Body     bodysource.Replayable
	Complete bool
	Error    *string
}

// DumpWriteExchangeResponse is the response of an upstream.
type DumpWriteExchangeResponse struct {
	DumpWriteResponse
	Status  int
	Headers []DumpHeader
}
