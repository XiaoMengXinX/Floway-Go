// Package openaitest supplements protocoltest for the vectors of the OpenAI
// protocols, whose format docs/spec/libs-protocols-misc.md describes. It is
// imported by tests only.
package openaitest

import (
	"iter"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/protocoltest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// Counted returns seq and a counter of the elements taken from it.
func Counted[T any](seq iter.Seq2[T, error]) (iter.Seq2[T, error], *int) {
	pulled := new(int)
	return func(yield func(T, error) bool) {
		for value, err := range seq {
			*pulled++
			if !yield(value, err) {
				return
			}
		}
	}, pulled
}

// CheckPulled compares a counter with the vector's "pulled", which it must have.
func CheckPulled(s *protocoltest.Scenario, pulled *int) {
	s.Helper()
	s.Diff("pulled", s.Raw.Field("pulled"), *pulled)
}

// Object returns value as an object, or nil if it is not one.
func Object(value any) *jsonx.Object {
	object, _ := value.(*jsonx.Object)
	return object
}

// ErrorPayloadMessage tests the functions of the protocols that extract the
// message of an error event, all of which are the same.
func ErrorPayloadMessage(c *testvec.Case) {
	message, ok := common.OpenAIErrorPayloadMessage(c.Arg(0))
	if !ok {
		c.Check(nil, nil)
		return
	}
	c.Check(message, nil)
}

// CheckFrame compares an encoded frame, which is null in the vector if there is
// none.
func CheckFrame(c *testvec.Case, frame common.SSEFrame, ok bool) {
	c.Helper()
	if !ok {
		c.Check(nil, nil)
		return
	}
	c.Check(protocoltest.FrameValue(frame), nil)
}

// Item describes a stream item as the vectors write it.
func Item(item openaicommon.StreamItem) any {
	return jsonx.NewObject(jsonx.M("frame", protocoltest.FrameValue(item.Frame)), jsonx.M("event", item.Event))
}

// File converts an UploadedFile from the form it has in vectors.
func File(value any) *common.UploadedFile {
	object := value.(*jsonx.Object)
	file := &common.UploadedFile{}
	file.Name, _ = object.String("name")
	file.MediaType, _ = object.String("mediaType")
	if content, ok := object.Field("lazyBase64").(jsonx.LazyText); ok {
		length, _ := jsonx.ReadSafeInteger(object.Field("byteLength"))
		file.Lazy = &common.LazyFileContent{Base64: content, ByteLength: length}
		return file
	}
	file.Bytes, _ = object.Field("bytes").([]byte)
	return file
}

// Body describes a request body as the vectors write it.
func Body(body common.HTTPRequestBody) any {
	if body.Kind == common.BodyJSON {
		return jsonx.NewObject(jsonx.M("kind", string(body.Kind)), jsonx.M("value", body.Value))
	}
	parts := jsonx.NewArray()
	for _, part := range body.Parts {
		var value any = part.Value
		if file := part.File; file != nil {
			described := jsonx.NewObject(jsonx.M("name", file.Name), jsonx.M("mediaType", file.MediaType))
			if file.IsLazy() {
				described.Set("lazyBase64", file.Lazy.Base64)
				described.Set("byteLength", jsonx.Int(file.Lazy.ByteLength))
			} else {
				described.Set("bytes", file.Bytes)
			}
			value = described
		}
		described := jsonx.NewObject(jsonx.M("name", part.Name), jsonx.M("value", value))
		if part.ContentType != nil {
			described.Set("contentType", *part.ContentType)
		}
		parts.Append(described)
	}
	return jsonx.NewObject(jsonx.M("kind", string(body.Kind)), jsonx.M("parts", parts))
}
