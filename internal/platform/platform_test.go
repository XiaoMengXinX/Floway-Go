package platform

import (
	"bytes"
	"context"
	"errors"
	"io"
	"iter"

	"strings"
	"testing"
	"testing/synctest"
	"time"

	"crypto/subtle"
	"encoding/hex"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// uninitialized calls every accessor. It runs before any Init function.
var uninitialized = map[string]func(){
	"timingSafeEqual":            func() { TimingSafeEqual(nil, nil) },
	"getEnvOptional":             func() { EnvOr("X", "") },
	"getExternalResourceFetcher": func() { GetExternalResourceFetcher() },
	"getFetch":                   func() { Fetcher() },
	"getWebSocketFetch":          func() { WebSocketFetch() },
	"getHttpContentDecoders":     func() { ContentDecoders() },
	"getFileStore":               func() { GetFileStore() },
	"getImageCacheStore":         func() { GetImageCacheStore() },
	"getRuntimeKind":             func() { GetRuntimeKind() },
	"getSocketDial":              func() { GetSocketDial() },
}

func recovered(f func()) (err error) {
	defer func() { err, _ = recover().(error) }()
	f()
	return nil
}

func TestVectors(t *testing.T) {
	timingSafeEqual.initialized = false
	env.initialized = false // for repeated runs in one process
	// Later cases register implementations.
	missing := map[string]error{}
	for symbol, access := range uninitialized {
		missing[symbol] = recovered(access)
	}
	testvec.Run(t, testvec.Handlers{
		"uninitialized": func(c *testvec.Case) {
			symbol, _ := c.Raw.String("symbol")
			c.CheckError(missing[symbol])
		},
		"constants": func(c *testvec.Case) {
			if c.Raw.Field("symbol") == "WEBP_QUALITY" {
				c.Check(WebPQuality, nil)
				return
			}
			c.Check(jsonx.NewObject(
				jsonx.M("ttlMs", testvec.Normalize(ImageCacheTTL.Milliseconds())),
				jsonx.M("refreshIfOlderThanMs", testvec.Normalize(ImageCacheRefreshAge.Milliseconds())),
			), nil)
		},
		"getEnvOptional": func(c *testvec.Case) {
			variables := testvec.Field[*jsonx.Object](c, "env")
			InitEnv(variables.String)
			c.Check(EnvOr(testvec.Arg[string](c, 0), testvec.Arg[string](c, 1)), nil)
		},
		"normalizeDialHost": func(c *testvec.Case) { c.Check(NormalizeDialHost(testvec.Arg[string](c, 0)), nil) },
		"sha256Hex":         func(c *testvec.Case) { c.Check(SHA256Hex(testvec.Arg[[]byte](c, 0)), nil) },
		"timingSafeEqual": func(c *testvec.Case) {
			InitTimingSafeEqual(func(a, b []byte) bool { return subtle.ConstantTimeCompare(a, b) == 1 })
			c.Check(TimingSafeEqual(testvec.Arg[[]byte](c, 0), testvec.Arg[[]byte](c, 1)), nil)
		},
		"throwAbort": func(c *testvec.Case) {
			ctx, cancel := context.WithCancelCause(context.Background())
			cancel(abortCause(c.Arg(0), "aborted"))
			c.Check(nil, httpx.AbortReason(ctx))
		},
		"sleep":                 testSleep,
		"iterateReadableStream": testIteration,
		"gunzipBytes": func(c *testvec.Case) {
			got, err := GunzipBytes(testvec.Arg[[]byte](c, 0))
			c.Check(got, err)
		},
		"httpContentEncoders":          testEncoders,
		"initHttpContentEncoders":      testInitEncoders,
		"verifyBlobStream":             testVerifyBlobStream,
		"fitWithin":                    testFitWithin,
		"dimensionsFromBytes":          testImageSize,
		"dimensionsFromBytesMutations": testImageSize,
	})
}

// abortCause returns the cancellation cause for an abort reason. Go requires an
// error, so that whoever cancels with anything else words it; none is what null
// becomes.
func abortCause(reason any, none string) error {
	switch reason := reason.(type) {
	case nil:
		return httpx.NewAbortError(none)
	case string:
		if message, ok := strings.CutPrefix(reason, "E:"); ok {
			return errors.New(message)
		}
		return httpx.NewAbortError(reason)
	case jsonx.Number:
		return httpx.NewAbortError(reason.String())
	}
	return nil // the default reason
}

func testSleep(c *testvec.Case) {
	synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
		delay := time.Duration(testvec.IntArg(c, 0)) * time.Millisecond
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)
		start, want := time.Now(), delay
		if after, ok := jsonx.ReadSafeInteger(c.Field("abortAfterMs")); ok {
			want = time.Duration(after) * time.Millisecond
			cause := abortCause(c.Arg(1), "Aborted")
			if after == 0 {
				cancel(cause)
			} else {
				time.AfterFunc(want, func() { cancel(cause) })
			}
		}
		err := Sleep(ctx, delay)
		if elapsed := time.Since(start); elapsed != want {
			t.Errorf("returned after %v, want %v", elapsed, want)
		}
		if failure, _ := c.Raw.Object("error"); failure != nil && failure.Has("thrown") {
			if err == nil || err.Error() != failure.Field("thrown") {
				t.Errorf("got %v", err)
			}
			return
		}
		c.Check(jsonx.Undefined, err)
	})
}

// testIteration shows that a sequence function covers the vectors: it ends after
// an error, and its deferred cleanup runs when the consumer stops.
func testIteration(c *testvec.Case) {
	released := false
	var sequence iter.Seq2[string, error] = func(yield func(string, error) bool) {
		defer func() { released = true }()
		for _, item := range testvec.Arg[*jsonx.Array](c, 0).Items() {
			if !yield(item.(string), nil) {
				return
			}
		}
		if message, ok := c.Arg(1).(string); ok {
			yield("", errors.New(message))
		}
	}
	got := &testvec.Stream{Items: []any{}}
	stopAfter, limited := jsonx.ReadSafeInteger(c.Field("stopAfter"))
	for item, err := range sequence {
		if err != nil {
			got.Err = testvec.ErrorOf(err)
			break
		}
		got.Items = append(got.Items, item)
		if limited && len(got.Items) == int(stopAfter) {
			break
		}
	}
	if !limited {
		c.Check(got, nil)
	}
	if !released {
		c.Error("the source was not released")
	}
}

func testEncoders(c *testvec.Case) {
	coding, data := testvec.Arg[string](c, 0), testvec.Arg[[]byte](c, 1)
	for _, encoder := range ContentEncoders() {
		if encoder.Coding != coding {
			continue
		}
		encoded := encoder.Encode(data)
		result := testvec.Field[*jsonx.Object](c, "result")
		header, _ := result.String("headerHex")
		if len(header) == 20 {
			header = header[:18] // without the operating system
		}
		if !strings.HasPrefix(hex.EncodeToString(encoded), header) {
			c.Errorf("got header %x, want %s", encoded[:10], header)
		}
		for _, compressed := range [][]byte{encoded, result.Field("reference").([]byte)} {
			if got := decode(c, coding, compressed); !bytes.Equal(got, data) {
				c.Errorf("decodes to %q", got)
			}
		}
		return
	}
	c.Errorf("no encoder for %s", coding)
}

func decode(t testing.TB, coding string, data []byte) []byte {
	t.Helper()
	raw := httpx.RawResponse{Status: 200, Lines: []httpx.HeaderLine{{Name: "content-encoding", Value: coding}}, Body: io.NopCloser(bytes.NewReader(data))}
	response, err := raw.ToResponse(nil)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return decoded
}

func testInitEncoders(c *testvec.Case) {
	if c.Raw.Field("symbol") == "createEncodedResponse" {
		init := testvec.Arg[*jsonx.Object](c, 1)
		headers := httpx.NewHeaders(nil)
		for name, value := range init.Field("headers").(*jsonx.Object).All() {
			headers.Set(name, value.(string))
		}
		status, _ := jsonx.ReadSafeInteger(init.Field("status"))
		resp, err := CreateEncodedResponse(testvec.Arg[[]byte](c, 0), httpx.Response{Status: int(status), Headers: headers})
		if err != nil {
			c.Check(nil, err)
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		pairs := [][]string{}
		for _, line := range resp.Headers.Lines() {
			pairs = append(pairs, []string{line.Name, line.Value})
		}
		c.Check(jsonx.NewObject(jsonx.M("status", testvec.Normalize(resp.Status)), jsonx.M("headers", testvec.Normalize(pairs)), jsonx.M("body", body)), err)
		return
	}
	defer InitContentEncoders(nil)
	codings := func() (names []string) {
		for _, encoder := range ContentEncoders() {
			names = append(names, encoder.Coding)
		}
		return names
	}
	before := codings()
	var added []ContentEncoder
	for _, name := range testvec.Arg[*jsonx.Array](c, 0).Items() {
		added = append(added, ContentEncoder{name.(string), func([]byte) []byte { return []byte("mine") }})
	}
	InitContentEncoders(added)
	c.Check(jsonx.NewObject(
		jsonx.M("before", testvec.Normalize(before)), jsonx.M("after", testvec.Normalize(codings())),
		jsonx.M("gzipOverridden", string(ContentEncoders()[0].Encode(nil)) == "mine"),
	), nil)
	InitContentEncoders(nil)
	if got := codings(); len(got) != len(before) || string(ContentEncoders()[0].Encode(nil)) == "mine" {
		c.Errorf("registering again keeps %v", got)
	}
}

// chunkReader returns one chunk per Read.
type chunkReader struct {
	chunks [][]byte
	err    error
	closed bool
}

func (r *chunkReader) Read(p []byte) (int, error) {
	if len(r.chunks) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		return 0, io.EOF
	}
	n := copy(p, r.chunks[0])
	r.chunks = r.chunks[1:]
	return n, nil
}

func (r *chunkReader) Close() error {
	r.closed = true
	return errors.New("close failed")
}

func testVerifyBlobStream(c *testvec.Case) {
	description := testvec.Arg[*jsonx.Object](c, 0)
	source := &chunkReader{}
	for _, chunk := range description.Field("chunks").(*jsonx.Array).Items() {
		data, ok := chunk.([]byte)
		if !ok {
			return // a Go reader cannot yield anything but bytes
		}
		source.chunks = append(source.chunks, data)
	}
	if message, ok := description.String("error"); ok {
		source.err = errors.New(message)
	}
	want := testvec.Arg[*jsonx.Object](c, 1)
	identity := bodysource.BlobIdentity{}
	identity.FileKey, _ = want.String("fileKey")
	identity.SHA256, _ = want.String("sha256")
	length, _ := jsonx.ReadSafeInteger(want.Field("byteLength"))
	identity.ByteLength = int64(length)

	stream := bodysource.VerifyBlobStream(source, identity)
	reads, cancelled := jsonx.ReadSafeInteger(c.Field("cancelAfterReads"))
	chunks := [][]byte{}
	var err error
	for err == nil && (!cancelled || len(chunks) < int(reads)) {
		buf := make([]byte, 100)
		var n int
		if n, err = stream.Read(buf); n > 0 {
			chunks = append(chunks, buf[:n])
		}
	}
	if cancelled {
		stream.Close()
		if !source.closed {
			c.Error("the source was not closed")
		}
		return
	}
	if err == io.EOF {
		err = nil
	}
	c.CheckError(err)
	result, _ := c.Raw.Object("result")
	c.Diff("chunks", result.Field("chunks"), chunks)
	stream.Close()
	if !source.closed {
		c.Error("the source was not closed")
	}
}

func imageSizeValue(size ImageSize) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("width", testvec.Normalize(size.Width)), jsonx.M("height", testvec.Normalize(size.Height)))
}

func testFitWithin(c *testvec.Case) {
	number := func(object *jsonx.Object, key string) *float64 {
		value, ok := object.Field(key).(jsonx.Number)
		if !ok {
			return nil
		}
		return new(value.Float64())
	}
	size, limits := testvec.Arg[*jsonx.Object](c, 0), testvec.Arg[*jsonx.Object](c, 1)
	c.Check(imageSizeValue(FitWithin(
		ImageSize{*number(size, "width"), *number(size, "height")},
		SizeLimits{number(limits, "maxLongEdge"), number(limits, "maxShortEdge"), number(limits, "maxArea")},
	)), nil)
}

func testImageSize(c *testvec.Case) {
	size, ok := DetectImageSize(testvec.Arg[[]byte](c, 0))
	if !ok {
		c.Check(nil, nil)
		return
	}
	c.Check(imageSizeValue(size), nil)
}

func FuzzDetectImageSize(f *testing.F) {
	for _, seed := range []string{
		"\x89PNG\r\n\x1a\n", "\xff\xd8\xff\xe0\x00\x10", "RIFF\x00\x00\x00\x00WEBPVP8L", "II*\x00\x08\x00\x00\x00", "II+\x00\x08\x00\x00\x00\xff\xff\xff\xff\xff\xff\xff\xff",
		"\x00\x00\x00\x14ftypheic", "\x00\x00\x00\x0cJXL ", "P7\nWIDTH 5\nHEIGHT 6\n", "<svg width='1' height=\"2\">", "icns\x00\x00\x00\x20", "\x00\x00\x01\x00\x01\x00",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) { DetectImageSize(data) })
}

func TestPlatformCapabilityOverrides(t *testing.T) {
	old := timingSafeEqual
	defer func() { timingSafeEqual = old; InitContentEncoders(nil) }()
	InitTimingSafeEqual(func(a, b []byte) bool {
		if len(a) != len(b) {
			t.Fatal("unequal length")
		}
		return true
	})
	if !TimingSafeEqual([]byte{1}, []byte{2}) || TimingSafeEqual(nil, []byte{1}) {
		t.Fatal("compare")
	}
	InitSocketDial(nil)
	GetSocketDial()
	ResetSocketDialForTesting()
	if recovered(func() { GetSocketDial() }) == nil {
		t.Fatal("dial still initialized")
	}
	InitContentEncoders(nil, func([]byte, httpx.Response) (*httpx.Response, error) { return &httpx.Response{Status: 201}, nil })
	if r, err := CreateEncodedResponse(nil, httpx.Response{}); err != nil || r.Status != 201 {
		t.Fatal("factory")
	}
	InitContentEncoders(nil)
	r, err := CreateEncodedResponse(nil, httpx.Response{})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.Status != 200 {
		t.Fatal(r.Status)
	}
}
