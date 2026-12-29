package core

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"iter"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

const (
	crlf             = "\r\n"
	maxSafeInteger   = 1<<53 - 1
	blobReadBytes    = 65536
	base64StepUnits  = 65536 // text decoded at once, in UTF-16 code units
	invalidBase64    = "Invalid canonical base64 in lazy multipart file"
	defaultMediaType = "application/octet-stream"
)

var readRandom = rand.Read

// LazyFileLength reads a decoded length before converting a wire file to
// common.LazyFileContent.
func LazyFileLength(length jsonx.Number) (int64, error) {
	n, ok := length.SafeInteger()
	if !ok || n < 0 {
		return 0, jsonx.RangeErrorf("Invalid lazy multipart file byteLength: %s", length.String())
	}
	return n, nil
}

// EncodeMultipartBody encodes a form. Files in a blob store are streamed from
// store whenever the body is sent; store may be nil if there are none. Read
// errors of the body are *bodysource.Error, or the cancellation cause of the
// context given to Open.
func EncodeMultipartBody(parts []common.HTTPMultipartPart, store jsonx.BlobStore) (body bodysource.Replayable, contentType string, err error) {
	var random [16]byte
	if _, err := readRandom(random[:]); err != nil {
		return nil, "", err
	}
	boundary := hex.EncodeToString(random[:])
	form := &multipartBody{store: store}
	for _, part := range parts {
		header, err := multipartHeader(part)
		if err != nil {
			return nil, "", err
		}
		content, length, err := multipartContent(part, store)
		if err != nil {
			return nil, "", err
		}
		form.addText("--" + boundary + crlf)
		form.addText(header + crlf + crlf)
		form.add(content, length)
		form.addText(crlf)
	}
	form.addText("--" + boundary + "--" + crlf)
	if form.length > maxSafeInteger {
		return nil, "", jsonx.RangeErrorf("Multipart body exceeds safe content length")
	}
	return form, "multipart/form-data; boundary=" + boundary, nil
}

func multipartHeader(part common.HTTPMultipartPart) (string, error) {
	header := `Content-Disposition: form-data; name="` + escapeQuotedParameter(part.Name) + `"`
	if part.File == nil {
		return header, nil
	}
	mediaType := part.File.MediaType
	if mediaType == "" {
		mediaType = defaultMediaType
	}
	if strings.ContainsAny(mediaType, crlf) {
		return "", jsonx.TypeErrorf("Invalid multipart Content-Type value: %s", jsonx.Quote(mediaType))
	}
	return header + `; filename="` + escapeQuotedParameter(part.File.Name) + `"` + crlf + "Content-Type: " + mediaType, nil
}

func escapeQuotedParameter(value string) string {
	return strings.NewReplacer("\r", "%0D", "\n", "%0A", `"`, "%22").Replace(value)
}

func multipartContent(part common.HTTPMultipartPart, store jsonx.BlobStore) (multipartSegment, int64, error) {
	switch {
	case part.File == nil:
		text := []byte(jsonx.ToWellFormed(part.Value))
		return multipartSegment{bytes: text}, int64(len(text)), nil
	case !part.File.IsLazy():
		return multipartSegment{bytes: part.File.Bytes}, int64(len(part.File.Bytes)), nil
	}
	file := part.File.Lazy
	if store == nil {
		return multipartSegment{}, 0, errors.New("Cannot serialize lazy multipart file part without a fileStore")
	}
	if _, err := LazyFileLength(jsonx.Int(file.ByteLength)); err != nil {
		return multipartSegment{}, 0, err
	}
	if blob := soleBinaryBlob(file); blob != nil && blob.RawByteLength != file.ByteLength {
		return multipartSegment{}, 0, errors.New("Lazy multipart file byteLength mismatch for " + blob.FileKey +
			": expected " + jsonx.Int(blob.RawByteLength).String() + ", got " + jsonx.Int(file.ByteLength).String())
	}
	return multipartSegment{file: file}, file.ByteLength, nil
}

// soleBinaryBlob returns the blob that holds the bytes of a file as they are, or
// nil if the content has to be decoded.
func soleBinaryBlob(file *common.LazyFileContent) *jsonx.BlobRef {
	chunks := file.Base64.Chunks()
	if len(chunks) == 1 && chunks[0].Blob != nil && chunks[0].Blob.Encoding == jsonx.BlobBase64Binary {
		return chunks[0].Blob
	}
	return nil
}

type multipartBody struct {
	segments []multipartSegment
	length   int64
	store    jsonx.BlobStore
}

// multipartSegment holds bytes, or a file to be read from the blob store.
type multipartSegment struct {
	bytes []byte
	file  *common.LazyFileContent
}

func (b *multipartBody) add(segment multipartSegment, length int64) {
	b.segments = append(b.segments, segment)
	if b.length <= maxSafeInteger {
		b.length += length
	}
}

func (b *multipartBody) addText(text string) {
	encoded := []byte(jsonx.ToWellFormed(text))
	b.add(multipartSegment{bytes: encoded}, int64(len(encoded)))
}

func (b *multipartBody) ContentLength() int64 { return b.length }

func (b *multipartBody) Open(ctx context.Context) (io.ReadCloser, error) {
	return newChunkReader(ctx, b.chunks), nil
}

func (b *multipartBody) chunks(ctx context.Context) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		for _, segment := range b.segments {
			if segment.file == nil {
				if !yield(segment.bytes, nil) {
					return
				}
				continue
			}
			for chunk, err := range b.fileChunks(ctx, segment.file) {
				if !yield(chunk, err) || err != nil {
					return
				}
			}
		}
	}
}

// fileChunks returns the content of a file. A failure is a *bodysource.Error.
func (b *multipartBody) fileChunks(ctx context.Context, file *common.LazyFileContent) iter.Seq2[[]byte, error] {
	if blob := soleBinaryBlob(file); blob != nil {
		return blobChunks(ctx, b.store, blob)
	}
	return func(yield func([]byte, error) bool) {
		decoder := lazyBase64Decoder{want: file.ByteLength}
		for text, err := range base64Text(ctx, b.store, file.Base64) {
			if err != nil {
				yield(nil, err)
				return
			}
			for text != "" {
				var step string
				step, text = jsonx.CutUTF16(text, base64StepUnits)
				data, err := decoder.decode(step, text != "")
				if !yield(data, err) || err != nil {
					return
				}
			}
		}
		if err := decoder.finish(); err != nil {
			yield(nil, err)
		}
	}
}

// lazyBase64Decoder decodes text that arrives in steps.
type lazyBase64Decoder struct {
	want, got int64
	group     string // the incomplete group at the end of the last step
	padded    bool
}

func (d *lazyBase64Decoder) decode(step string, more bool) ([]byte, error) {
	if d.padded {
		return nil, sourceError(invalidBase64 + ": unexpected characters after padding")
	}
	text := d.group + step
	units := jsonx.UTF16Len(text)
	complete, tail := jsonx.CutUTF16(text, units-units%4)
	d.group = tail
	d.padded = strings.HasSuffix(complete, "=")
	if d.padded && (more || d.group != "") {
		return nil, sourceError(invalidBase64 + ": unexpected characters after padding")
	}
	data, ok := jsonx.DecodeCanonicalBase64(complete)
	if !ok {
		return nil, sourceError(invalidBase64)
	}
	d.got += int64(len(data))
	if d.got > d.want {
		return nil, d.lengthError("more than " + jsonx.Int(d.want).String())
	}
	return data, nil
}

func (d *lazyBase64Decoder) finish() error {
	if d.group != "" {
		return sourceError(invalidBase64 + ": truncated base64 group")
	}
	if d.got != d.want {
		return d.lengthError(jsonx.Int(d.got).String())
	}
	return nil
}

func (d *lazyBase64Decoder) lengthError(got string) error {
	return sourceError("Lazy multipart file decoded byteLength mismatch: expected " + jsonx.Int(d.want).String() + ", got " + got)
}

// base64Text returns the text of a file in the pieces in which it is read.
func base64Text(ctx context.Context, store jsonx.BlobStore, text jsonx.LazyText) iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		for _, chunk := range text.Chunks() {
			if ctx.Err() != nil {
				return
			}
			pieces := func(yield func(string, error) bool) { yield(chunk.Text, nil) }
			if blob := chunk.Blob; blob != nil {
				pieces = utf8BlobText(ctx, store, blob)
				if blob.Encoding == jsonx.BlobBase64Binary {
					pieces = binaryBlobText(ctx, store, blob)
				}
			}
			for piece, err := range pieces {
				if !yield(piece, err) || err != nil {
					return
				}
			}
		}
	}
}

func utf8BlobText(ctx context.Context, store jsonx.BlobStore, blob *jsonx.BlobRef) iter.Seq2[string, error] {
	invalid := func(where string) error {
		return &bodysource.Error{
			Message: "External lazy-text blob contains invalid UTF-8" + where + ": " + blob.FileKey,
			Cause:   jsonx.TypeErrorf("The encoded data was not valid for encoding utf-8"),
		}
	}
	return func(yield func(string, error) bool) {
		var partial []byte // the incomplete character at the end of the last chunk
		for chunk, err := range blobChunks(ctx, store, blob) {
			if err != nil {
				yield("", err)
				return
			}
			chunk = append(partial, chunk...)
			complete := len(chunk)
			for n := 1; n < utf8.UTFMax && n <= len(chunk); n++ {
				if tail := chunk[len(chunk)-n:]; utf8.RuneStart(tail[0]) {
					if !utf8.FullRune(tail) {
						complete -= n
					}
					break
				}
			}
			if !utf8.Valid(chunk[:complete]) {
				yield("", invalid(""))
				return
			}
			partial = chunk[complete:len(chunk):len(chunk)]
			if !yield(string(chunk[:complete]), nil) {
				return
			}
		}
		if len(partial) > 0 {
			yield("", invalid(" at EOF"))
		}
	}
}

func binaryBlobText(ctx context.Context, store jsonx.BlobStore, blob *jsonx.BlobRef) iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		var length int64
		var rest []byte // fewer than 3 bytes
		for chunk, err := range blobChunks(ctx, store, blob) {
			if err != nil {
				yield("", err)
				return
			}
			chunk = append(rest, chunk...)
			complete := len(chunk) - len(chunk)%3
			text := base64.StdEncoding.EncodeToString(chunk[:complete])
			rest = chunk[complete:len(chunk):len(chunk)]
			length += int64(len(text))
			if !yield(text, nil) {
				return
			}
		}
		if len(rest) > 0 {
			text := base64.StdEncoding.EncodeToString(rest)
			length += int64(len(text))
			if !yield(text, nil) {
				return
			}
		}
		if length != blob.TextByteLength {
			yield("", sourceError("External lazy-text base64 length mismatch for "+blob.FileKey+
				": expected "+jsonx.Int(blob.TextByteLength).String()+", got "+jsonx.Int(length).String()))
		}
	}
}

// blobChunks checks the raw length of one blob. Each chunk is valid until
// the next read.
func blobChunks(ctx context.Context, store jsonx.BlobStore, blob *jsonx.BlobRef) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		blobCtx, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		source, err := openBlob(blobCtx, store, blob.FileKey)
		if err != nil {
			yield(nil, &bodysource.Error{Message: "Failed to open external lazy-text blob stream " + blob.FileKey, Cause: err})
			return
		}
		if source == nil {
			yield(nil, sourceError("External lazy-text blob missing: "+blob.FileKey))
			return
		}
		stop := context.AfterFunc(ctx, func() { source.Close() })
		defer func() {
			if stop() {
				source.Close()
			}
		}()
		buffer := make([]byte, blobReadBytes)
		var size int64
		for ctx.Err() == nil {
			n, err := source.Read(buffer)
			if ctx.Err() != nil {
				return
			}
			size += int64(n)
			if size > blob.RawByteLength {
				mismatch := sourceError(fmt.Sprintf("Blob size mismatch for %s: exceeded expected %d bytes", blob.FileKey, blob.RawByteLength))
				cancel(mismatch)
				yield(nil, mismatch)
				return
			}
			if n > 0 && !yield(buffer[:n], nil) {
				return
			}
			switch err {
			case nil:
			case io.EOF:
				if size != blob.RawByteLength {
					yield(nil, sourceError(fmt.Sprintf("Blob size mismatch for %s: expected %d, got %d", blob.FileKey, blob.RawByteLength, size)))
				}
				return
			default:
				yield(nil, &bodysource.Error{Message: "Failed reading external lazy-text blob stream " + blob.FileKey, Cause: err})
				return
			}
		}
	}
}

// openBlob waits for a stream no longer than ctx. A stream that comes later is
// closed.
func openBlob(ctx context.Context, store jsonx.BlobStore, key string) (io.ReadCloser, error) {
	type opened struct {
		stream io.ReadCloser
		err    error
	}
	result := make(chan opened)
	go func() {
		stream, err := store.GetStream(ctx, key)
		select {
		case result <- opened{stream, err}:
		case <-ctx.Done():
			if stream != nil {
				stream.Close()
			}
		}
	}()
	select {
	case o := <-result:
		return o.stream, o.err
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
}

func sourceError(message string) error { return &bodysource.Error{Message: message} }
