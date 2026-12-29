package common

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

// BodyKind says which field of a body struct is in use.
type BodyKind string

const (
	BodyNone      BodyKind = "none"
	BodyJSON      BodyKind = "json"
	BodyText      BodyKind = "text"      // only in BufferedHTTPBody
	BodyBytes     BodyKind = "bytes"     // only in BufferedHTTPBody
	BodyMultipart BodyKind = "multipart" // only in HTTPRequestBody
)

// HTTPRequestBody is a request body before it is encoded.
type HTTPRequestBody struct {
	Kind  BodyKind
	Value jsonx.Value
	Parts []HTTPMultipartPart
}

// BufferedHTTPBody is a body that has been read completely.
type BufferedHTTPBody struct {
	Kind  BodyKind
	Value jsonx.Value
	Text  string
	Bytes []byte
}

// HTTPMultipartPart is a field of a multipart form: a file if File is set, and
// Value otherwise.
type HTTPMultipartPart struct {
	Name  string
	Value string
	File  *UploadedFile
	// ContentType is the header of the part, nil unless present on the wire.
	// UploadedFile.MediaType in contrast defaults to text/plain.
	ContentType *string
}

// UploadedFile is a file whose content is held in memory or in a blob store.
type UploadedFile struct {
	Name      string
	MediaType string
	Bytes     []byte
	Lazy      *LazyFileContent // replaces Bytes if set
}

// LazyFileContent refers to file content in a blob store.
type LazyFileContent struct {
	Base64     jsonx.LazyText
	ByteLength int64 // decoded
}

// IsLazy reports whether the content has to be read from a blob store.
func (f *UploadedFile) IsLazy() bool { return f.Lazy != nil }
