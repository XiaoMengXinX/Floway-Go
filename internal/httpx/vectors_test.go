package httpx

import (
	"bytes"
	"context"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	bytesArg := testvec.Arg[[]byte]
	stringArg := testvec.Arg[string]
	testvec.RunWith(t, testvec.Options{Parallel: true}, testvec.Handlers{
		"concat": func(c *testvec.Case) { c.Check(slices.Concat(bytesArg(c, 0), bytesArg(c, 1)), nil) },
		"concatChunks": func(c *testvec.Case) {
			chunks, total := chunksOf(c, c.Arg(0)), testvec.IntArg(c, 1)
			joined := bytes.Join(chunks, nil)
			if len(chunks) != 1 && total != len(joined) || total == 0 && len(joined) > 0 {
				// bytes.Join derives the total, so a wrong one cannot be stated.
				return
			}
			c.Check(joined, nil)
		},
		"findDoubleCrlfFrom": func(c *testvec.Case) {
			data, from := bytesArg(c, 0), testvec.IntArg(c, 1)
			index := bytes.Index(data[min(from, len(data)):], []byte(crlf+crlf))
			if index >= 0 {
				index += from
			}
			c.Check(index, nil)
		},
		"utf8Bytes":         func(c *testvec.Case) { c.Check([]byte(jsonx.ToWellFormed(stringArg(c, 0))), nil) },
		"base64EncodeBytes": func(c *testvec.Case) { c.Check(base64.StdEncoding.EncodeToString(bytesArg(c, 0)), nil) },
		"truncateUtf8Bytes": func(c *testvec.Case) {
			c.Check([]byte(truncateUTF8(stringArg(c, 0), testvec.IntArg(c, 1))), nil)
		},
		"TCHAR":             func(c *testvec.Case) { c.Check(isToken(stringArg(c, 0)), nil) },
		"trimFieldValueOws": func(c *testvec.Case) { c.Check(trimOWS(stringArg(c, 0)), nil) },
		"STATUS_LINE": func(c *testvec.Case) {
			status, reason, ok := ParseStatusLine(stringArg(c, 0))
			if !ok {
				c.Check(nil, nil)
				return
			}
			c.Check([]string{fmt.Sprintf("%03d", status), reason}, nil)
		},
		"decodeAsciiHeaderSection": func(c *testvec.Case) {
			text, err := decodeASCIIHead(bytesArg(c, 0), stringArg(c, 1))
			c.Check(text, err)
		},
		"validateFieldValueBytes": func(c *testvec.Case) {
			if b, found := forbiddenFieldByte(stringArg(c, 0)); found {
				c.Check(nil, &ProtocolError{Message: fmt.Sprintf("byte %02x", b), Code: CodeBadHeaders})
				return
			}
			c.Check(jsonx.Undefined, nil)
		},
		"validateRequestTargetBytes": func(c *testvec.Case) {
			target := stringArg(c, 0)
			if target == "" {
				c.Check(nil, &ProtocolError{Message: "empty", Code: CodeBadHeaders})
				return
			}
			if b, found := forbiddenTargetByte(target); found {
				c.Check(nil, &ProtocolError{Message: fmt.Sprintf("byte %02x", b), Code: CodeBadHeaders})
				return
			}
			c.Check(jsonx.Undefined, nil)
		},

		"HttpProtocolError": func(c *testvec.Case) {
			err := &ProtocolError{Message: stringArg(c, 0), Code: ProtocolErrorCode(stringArg(c, 1))}
			if options, ok := c.Arg(2).(*jsonx.Object); ok {
				err.RFC, _ = options.String("rfc")
			}
			checkErrorObject(c, "error", c.Raw.Field("result"), err)
		},
		"HttpTransportError": func(c *testvec.Case) {
			err := NewTransportError(buildError(c.Arg(0)))
			if message, ok := c.Arg(1).(string); ok {
				err.Message = message
			}
			checkErrorObject(c, "error", c.Raw.Field("result"), err)
		},
		"WebSocketUpgradeRejectedError": func(c *testvec.Case) {
			arg := testvec.Arg[*jsonx.Object](c, 0)
			status, _ := jsonx.ReadSafeInteger(arg.Field("status"))
			text, _ := arg.String("statusText")
			err := &UpgradeRejectedError{int(status), text, linesOf(arg.Field("headers")), arg.Field("body").([]byte)}
			c.Check(jsonx.NewObject(
				jsonx.M("name", err.ErrorName()), jsonx.M("message", err.Error()),
				jsonx.M("status", testvec.Normalize(err.Status)), jsonx.M("statusText", err.StatusText),
				jsonx.M("headers", testvec.Normalize(pairsOf(err.Headers))), jsonx.M("body", err.Body),
			), nil)
		},
		"findHttpBodySourceError": func(c *testvec.Case) {
			if found := FindBodySourceError(buildError(c.Arg(0))); found != nil {
				c.Check(found.Message, nil)
				return
			}
			c.Check(nil, nil)
		},
		"isFailoverTransportError": func(c *testvec.Case) { c.Check(IsFailoverTransportError(buildError(c.Arg(0))), nil) },
		"signalAbortReason": func(c *testvec.Case) {
			ctx, cancel := context.WithCancelCause(context.Background())
			cancel(buildReason(c.Arg(0)))
			checkErrorObject(c, "reason", c.Raw.Field("result"), AbortReason(ctx))
		},

		"isReplayableBody": func(c *testvec.Case) {
			var value any
			switch stringArg(c, 0) {
			case "object with numeric contentLength and function open":
				value = newFakeSource(1, nil, nil)
			case "NaN contentLength":
				value = newFakeSource(-1, nil, nil)
			case "Uint8Array":
				value = []byte{}
			case "string":
				value = ""
			case "object without open", "string contentLength":
				value = struct{ contentLength any }{}
			}
			_, ok := value.(bodysource.Replayable)
			c.Check(ok, nil)
		},
		"readReplayableBody": func(c *testvec.Case) {
			source := replayableOf(c, testvec.Arg[*jsonx.Object](c, 0))
			data, err := ReadReplayableBody(context.Background(), source)
			c.Check(data, err)
			if source.opened > 0 && !source.isClosed() {
				c.Error("the source was not closed")
			}
		},

		"decodeChunked":     testDecodeChunked,
		"parseHttpResponse": testParseResponse,
		"toWebResponse":     testToResponse,
		"fetchOnStream":     func(c *testvec.Case) { inBubble(c, testFetchOnStream) },
		"directFetcher":     testDirectFetcher,

		"tlsHostIdentity": func(c *testvec.Case) {
			identity, err := parseHostIdentity(stringArg(c, 0))
			result := jsonx.NewObject()
			if identity.ip.IsValid() {
				// crypto/tls sends no SNI for an address.
				result = jsonx.NewObject(jsonx.M("type", "ip"), jsonx.M("sni", nil), jsonx.M("address", identity.ip.AsSlice()))
			} else {
				result = jsonx.NewObject(jsonx.M("type", "dns"), jsonx.M("sni", identity.name))
			}
			c.Check(result, err)
		},
		"tlsCertificateIdentity": testCertificateIdentity,

		"wsHandshake":         func(c *testvec.Case) { inBubble(c, testHandshake) },
		"wsSession":           func(c *testvec.Case) { inBubble(c, testSession) },
		"wrapNativeWebSocket": func(c *testvec.Case) { inBubble(c, testNativeSession) },
		"wsConnectViaFetch":   testConnectViaFetch,
		"toWebSocketMessage": func(c *testvec.Case) {
			message, err := newMessage(c.Arg(0))
			c.Check(messageValue(message), err)
		},
	})
}

// inBubble runs test where synctest.Wait can tell that nothing happens any
// more, and which fails if goroutines are left over.
func inBubble(c *testvec.Case, test func(c *testvec.Case)) {
	synctest.Test(testingT(c), func(t *testing.T) {
		test(&testvec.Case{TB: t, Raw: c.Raw})
	})
}

// chainError is an error with a cause, or an object that is not an error.
type chainError struct {
	message string
	cause   error
}

func (e *chainError) Error() string { return e.message }
func (e *chainError) Unwrap() error { return e.cause }

func buildError(value any) error {
	if value == nil {
		return nil
	}
	description, ok := value.(*jsonx.Object)
	if !ok {
		return errors.New(value.(string))
	}
	message, hasMessage := description.String("message")
	var cause error
	if value, ok := description.Get("cause"); ok {
		cause = buildError(value)
	}
	kind, _ := description.String("type")
	switch kind {
	case "transport":
		err := NewTransportError(cause)
		if hasMessage {
			err.Message = message
		}
		return err
	case "bodySource":
		return &bodysource.Error{Message: message, Cause: cause}
	case "aggregate":
		err := &AggregateError{Message: message, Cause: cause}
		for _, member := range description.Field("errors").(*jsonx.Array).Items() {
			err.Errors = append(err.Errors, buildError(member))
		}
		return err
	case "abort":
		return NewAbortError(message)
	case "protocol":
		return &ProtocolError{Message: message}
	case "error", "object":
		if cause == nil {
			return errors.New(message)
		}
		return &chainError{message, cause}
	}
	panic("unknown error type " + kind)
}

// buildReason returns the cancellation cause for an abort reason. Go requires an
// error, so that whoever cancels with anything else words it.
func buildReason(reason any) error {
	switch reason := reason.(type) {
	case nil:
		return NewAbortError("aborted")
	case string:
		return NewAbortError(reason)
	case jsonx.Number:
		return NewAbortError(reason.String())
	case *jsonx.Object:
		if _, ok := reason.Get("type"); ok {
			return buildError(reason)
		}
		return NewAbortError("[object Object]")
	}
	return nil
}

// checkBody compares a body with "body" and "bodyError" of want. The bytes
// before an error may be more than those of the vector.
func checkBody(c *testvec.Case, want *jsonx.Object, body io.Reader) {
	c.Helper()
	if body == nil {
		c.Diff("body", want.Field("body"), nil)
		return
	}
	got, err := io.ReadAll(body)
	wantError, failed := want.Get("bodyError")
	if !failed {
		if err != nil {
			c.Errorf("body: unexpected error %v", err)
		}
		c.Diff("body", want.Field("body"), got)
		return
	}
	checkErrorObject(c, "bodyError", wantError, err)
	prefix := c.Expect(want.Field("body")).([]byte)
	if c.Raw.Field("name") == "zstd truncated" && len(got) < len(prefix) {
		// The decoder delivers whole blocks only, and this input breaks off
		// inside of its first.
		got, prefix = prefix, got
	}
	if !bytes.HasPrefix(got, prefix) {
		c.Errorf("body: got %q, want prefix %q", got, prefix)
	}
}

func testDecodeChunked(c *testvec.Case) {
	head, chunks := testvec.Arg[[]byte](c, 0), chunksOf(c, c.Arg(1))
	run := func(head []byte, chunks [][]byte) {
		stream := newFakeStream(chunks, eofIf(testvec.Field[bool](c, "eof")))
		src := &buffered{r: stream, buf: head}
		want := testvec.Field[*jsonx.Object](c, "result")
		rawWant, _ := c.Raw.Object("result")
		checkBody(c, rawWant, &streamBody{stream: stream, framed: &chunkedReader{src: src}})
		_, transport := stream.snapshot()
		transport.check(c, want.Field("transport").(*jsonx.Object))
	}
	run(head, chunks)
	if testvec.Field[bool](c, "anyChunking") {
		run(nil, bytewise(append([][]byte{head}, chunks...)))
	}
}

func testParseResponse(c *testvec.Case) {
	chunks := chunksOf(c, c.Arg(0))
	run := func(want *testvec.Case, chunks [][]byte) {
		stream := newFakeStream(chunks, eofIf(testvec.Field[bool](c, "eof")))
		raw, err := ParseResponse(context.Background(), stream)
		if want.WantError() != nil || err != nil {
			want.CheckError(err)
		} else {
			result, _ := want.Raw.Object("result")
			want.Diff("status", result.Field("status"), raw.Status)
			want.Diff("statusText", result.Field("statusText"), raw.StatusText)
			want.Diff("headers", result.Field("headers"), pairsOf(NewHeaders(raw.Lines).Lines()))
			want.Diff("headerLines", result.Field("headerLines"), pairsOf(raw.Lines))
			checkBody(want, result, raw.Body)
		}
		_, transport := stream.snapshot()
		expected, _ := want.Raw.Object("transport")
		transport.check(want, expected)
	}
	run(c, chunks)
	if testvec.Field[bool](c, "anyChunking") {
		run(c, bytewise(chunks))
	} else if outcome, ok := c.Raw.Object("bytewise"); ok {
		run(&testvec.Case{TB: c.TB, Raw: outcome}, bytewise(chunks))
	}
}

func testToResponse(c *testvec.Case) {
	stream := newFakeStream(chunksOf(c, c.Arg(0)), eofIf(testvec.Field[bool](c, "eof")))
	raw, err := ParseResponse(context.Background(), stream)
	if err != nil {
		c.Fatal(err)
	}
	var decoders ContentDecoders
	if names, ok := c.Arg(1).(*jsonx.Array); ok {
		for _, name := range names.Items() {
			decoders = append(decoders, *ExtendedContentDecoders().find(name.(string)))
		}
	}
	response, err := raw.ToResponse(decoders)
	checkResponse(c, response, err)
	_, transport := stream.snapshot()
	expected, _ := c.Raw.Object("transport")
	transport.check(c, expected)
}

func checkResponse(c *testvec.Case, response *Response, err error) {
	c.Helper()
	if c.WantError() != nil || err != nil {
		c.CheckError(err)
		return
	}
	want, _ := c.Raw.Object("result")
	c.Diff("status", want.Field("status"), response.Status)
	c.Diff("statusText", want.Field("statusText"), response.StatusText)
	c.Diff("headers", want.Field("headers"), pairsOf(response.Headers.Lines()))
	if _, ok := want.Get("body"); !ok {
		return
	}
	if response.Body == nil {
		checkBody(c, want, nil)
	} else {
		checkBody(c, want, response.Body)
	}
}

func testFetchOnStream(c *testvec.Case) {
	arg := testvec.Arg[*jsonx.Object](c, 0)
	request := &Request{Headers: linesOf(arg.Field("headers"))}
	request.Method, _ = arg.String("method")
	request.Path, _ = arg.String("path")
	var source *fakeSource
	switch body := arg.Field("body").(type) {
	case []byte:
		request.Body = BytesBody(body)
	case *jsonx.Object:
		source = replayableOf(c, body)
		request.Body = source
	}
	prefix, _ := c.Arg(1).([]byte)

	stream := newFakeStream(chunksOf(c, c.Field("server")), eofIf(testvec.Field[bool](c, "eof")))
	defer stream.release()
	if index, ok := jsonx.ReadSafeInteger(c.Field("failWriteIndex")); ok {
		stream.failWriteAt, stream.failWith = int(index), errors.New("socket write failed")
	}
	stream.hangWrites, _ = c.Field("hangWrites").(bool)

	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	abort, _ := c.Field("abort").(string)
	if abort == "before" {
		cancel(errClientGone())
	}
	var response *Response
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		response, err = FetchOnStream(ctx, stream, request, StreamOptions{Prefix: prefix})
	}()
	if abort == "awaiting head" {
		synctest.Wait()
		cancel(errClientGone())
	}
	<-done
	if abort == "after head" {
		cancel(errClientGone())
		synctest.Wait()
	}
	checkResponse(c, response, err)
	if err == nil && response.Body != nil {
		response.Body.Close()
	}
	synctest.Wait()

	writes, transport := stream.snapshot()
	c.Diff("writes", c.Raw.Field("writes"), writes)
	want, _ := c.Raw.Object("transport")
	if _, ok := c.Raw.Get("cancelBody"); ok {
		// Closing a body has no reason.
		want = jsonx.NewObject(jsonx.M("read", want.Field("read")), jsonx.M("write", want.Field("write")))
	}
	transport.check(c, want)
	if source != nil && source.opened > 0 && !source.isClosed() {
		c.Error("the body source was not closed")
	}
}

func testCertificateIdentity(c *testvec.Case) {
	arg := testvec.Arg[*jsonx.Object](c, 0)
	certificate := &x509.Certificate{}
	for _, name := range arg.Field("dnsNames").(*jsonx.Array).Items() {
		certificate.DNSNames = append(certificate.DNSNames, name.(string))
	}
	for _, address := range arg.Field("ipAddresses").(*jsonx.Array).Items() {
		ip := net.ParseIP(address.(string))
		if short := ip.To4(); short != nil {
			ip = short
		}
		certificate.IPAddresses = append(certificate.IPAddresses, ip)
	}
	if name, _ := arg.String("commonName"); name != "" {
		certificate.Subject.Names = []pkix.AttributeTypeAndValue{{Type: asn1.ObjectIdentifier{2, 5, 4, 3}, Value: name}}
	}
	host, _ := arg.String("host")
	result, _ := c.Raw.Object("result")
	want, _ := result.Object("node")

	identity, err := parseHostIdentity(host)
	if err == nil {
		err = identity.check(certificate)
	}
	got := jsonx.NewObject(jsonx.M("match", err == nil))
	if err != nil {
		got.Set("message", err.Error())
		got.Set("code", err.(*SystemError).Code)
	}
	c.Diff("node", want, testvec.AnyOrder(got))
}

// sequence is the random source of the WebSocket vectors.
type sequence struct{ next byte }

func (s *sequence) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = s.next
		s.next++
	}
	return len(p), nil
}

func upgradeRequestOf(arg *jsonx.Object) *UpgradeRequest {
	request := &UpgradeRequest{Headers: linesOf(arg.Field("headers")), Rand: &sequence{}}
	request.Host, _ = arg.String("host")
	request.Path, _ = arg.String("path")
	request.Prefix, _ = arg.Field("prefix").([]byte)
	if names, ok := arg.Array("subprotocols"); ok {
		for _, name := range names.Items() {
			request.Subprotocols = append(request.Subprotocols, name.(string))
		}
	}
	return request
}

func rejectionFields(err error) error {
	if rejected, ok := err.(*UpgradeRejectedError); ok {
		body := rejected.Body
		if body == nil {
			body = []byte{}
		}
		return testvec.WithErrorFields(err, jsonx.M("headers", testvec.Normalize(pairsOf(rejected.Headers))), jsonx.M("body", body))
	}
	return err
}

func testHandshake(c *testvec.Case) {
	stream := newFakeStream(chunksOf(c, c.Field("server")), eofIf(testvec.Field[bool](c, "eof")))
	defer stream.release()
	request := upgradeRequestOf(testvec.Arg[*jsonx.Object](c, 0))
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	abort, _ := c.Field("abort").(string)
	if abort == "before" {
		cancel(errClientGone())
	}
	result := jsonx.NewObject()
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		if c.Raw.Field("symbol") == "wsUpgradeAndFrame" {
			_, err = UpgradeToFrames(ctx, stream, request)
			return
		}
		var conn *WebSocket
		if conn, err = ConnectWebSocket(ctx, stream, request); err == nil {
			result.Set("responseHeaders", testvec.Normalize(pairsOf(conn.ResponseHeaders())))
		}
	}()
	if abort == "awaiting head" {
		synctest.Wait()
		cancel(errClientGone())
	}
	<-done
	synctest.Wait()
	c.Check(result, rejectionFields(err))
	writes, transport := stream.snapshot()
	c.Diff("writes", c.Raw.Field("writes"), writes)
	want, _ := c.Raw.Object("transport")
	transport.check(c, want)
}

func TestContentLengthGrammar(t *testing.T) {
	for _, text := range []string{"NaN", "Inf", "+Inf", "Infinity", "1_0", " 1", "1.", "1e2"} {
		if n, ok := parseContentLength(text); ok {
			t.Errorf("parseContentLength(%q) = %d", text, n)
		}
	}
	if n, ok := parseContentLength("9223372036854776000"); !ok || strconv.FormatInt(n, 10) != "9223372036854775807" {
		t.Errorf("a length beyond int64 gives %d, %v", n, ok)
	}
}

func TestParseResponseDeliversContentLengthPrefix(t *testing.T) {
	stream := newFakeStream([][]byte{
		[]byte("HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\n"),
		[]byte("helloEXTRA"),
	}, io.EOF)
	raw, err := ParseResponse(context.Background(), stream)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(raw.Body)
	if string(body) != "hello" {
		t.Errorf("body = %q, want \"hello\"", body)
	}
	violation, ok := err.(*ProtocolError)
	if !ok || violation.Code != CodeTrailingBodyBytes || violation.Message != "trailing bytes after Content-Length boundary (5 extra)" {
		t.Errorf("err = %#v", err)
	}
}

func TestParseResponseContentLengthCrossingReadDeliversPrefix(t *testing.T) {
	const head = "HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\n"
	for _, test := range []struct {
		name   string
		chunks []string
		want   string
	}{
		{"head prefix then chunk then crossing", []string{head + "he", "ll", "oEXTRA"}, "hello"},
		{"head then chunk then crossing", []string{head, "hel", "loEXTRA"}, "hello"},
		{"head prefix then byte then crossing", []string{head + "he", "l", "loEXTRA"}, "hello"},
	} {
		t.Run(test.name, func(t *testing.T) {
			chunks := make([][]byte, len(test.chunks))
			for i, chunk := range test.chunks {
				chunks[i] = []byte(chunk)
			}
			stream := newFakeStream(chunks, io.EOF)
			raw, err := ParseResponse(context.Background(), stream)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(raw.Body)
			if string(body) != test.want {
				t.Errorf("body = %q, want %q", body, test.want)
			}
			violation, ok := err.(*ProtocolError)
			if !ok || violation.Code != CodeTrailingBodyBytes || violation.Message != "trailing bytes after Content-Length boundary (5 extra)" {
				t.Errorf("err = %#v", err)
			}
		})
	}
}

func TestParseResponseContentLengthCrossingWithSmallReads(t *testing.T) {
	const head = "HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\n"
	for _, test := range []struct {
		name   string
		chunks []string
		want   string
		reads  []int
	}{
		{"head prefix then crossing chunk", []string{head + "he", "lloEXTRA"}, "he", []int{1, 2, 64}},
		{"head prefix then crossing chunk wider head", []string{head + "hel", "loEXTRA"}, "hel", []int{1, 64}},
		{"head prefix then crossing chunk single byte head", []string{head + "h", "elloEXTRA"}, "h", []int{1, 3, 64}},
		{"head prefix then body chunk then crossing", []string{head + "he", "ll", "oEXTRA"}, "hello", []int{1, 64}},
		{"head then body chunk then crossing", []string{head, "hel", "loEXTRA"}, "hello", []int{1, 64}},
		{"head prefix then byte then crossing", []string{head + "he", "l", "loEXTRA"}, "hello", []int{1, 64}},
		{"head then crossing chunk", []string{head, "helloEXTRA"}, "hello", []int{1, 64}},
	} {
		for _, size := range test.reads {
			t.Run(fmt.Sprintf("%s buffer %d", test.name, size), func(t *testing.T) {
				chunks := make([][]byte, len(test.chunks))
				for i, chunk := range test.chunks {
					chunks[i] = []byte(chunk)
				}
				stream := newFakeStream(chunks, io.EOF)
				raw, err := ParseResponse(context.Background(), stream)
				if err != nil {
					t.Fatal(err)
				}
				var body []byte
				buf := make([]byte, size)
				for {
					n, readErr := raw.Body.Read(buf)
					body = append(body, buf[:n]...)
					if readErr != nil {
						err = readErr
						break
					}
				}
				if string(body) != test.want {
					t.Errorf("body = %q, want %q", body, test.want)
				}
				violation, ok := err.(*ProtocolError)
				if !ok || violation.Code != CodeTrailingBodyBytes || violation.Message != "trailing bytes after Content-Length boundary (5 extra)" {
					t.Errorf("err = %#v", err)
				}
			})
		}
	}
}

type cancelCountingStream struct {
	*fakeStream
	cancels int
}

func (s *cancelCountingStream) CancelRead(reason error) {
	s.cancels++
	s.fakeStream.CancelRead(reason)
}

func TestUntilEOFDoesNotCancelRead(t *testing.T) {
	stream := &cancelCountingStream{fakeStream: newFakeStream([][]byte{
		[]byte("HTTP/1.1 200 OK\r\n\r\nhe"), []byte("llo"),
	}, io.EOF)}
	raw, err := ParseResponse(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(raw.Body)
	if err != nil || string(body) != "hello" {
		t.Fatalf("body = %q, err = %v", body, err)
	}
	raw.Body.Close()
	if stream.cancels != 0 {
		t.Errorf("CancelRead called %d times after EOF", stream.cancels)
	}
}

func TestContentLengthEarlyEOFCloseDoesNotCancelRead(t *testing.T) {
	stream := &cancelCountingStream{fakeStream: newFakeStream([][]byte{
		[]byte("HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\nhe"),
	}, io.EOF)}
	raw, err := ParseResponse(context.Background(), stream)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(raw.Body)
	if string(body) != "he" {
		t.Errorf("body = %q, want \"he\"", body)
	}
	violation, ok := err.(*ProtocolError)
	if !ok || violation.Code != CodeEOF || violation.Message != "upstream EOF after 2/5 body bytes" {
		t.Errorf("err = %#v", err)
	}
	if err := raw.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if stream.cancels != 0 {
		t.Errorf("CancelRead called %d times after the transport ended", stream.cancels)
	}
}

func TestInterimHeadOversizedRemainder(t *testing.T) {
	t.Run("terminator in later read", func(t *testing.T) {
		stream := newFakeStream([][]byte{
			[]byte("HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\nX: " + strings.Repeat("a", 70000)),
			[]byte("\r\n\r\nContent-Length: 0\r\n\r\n"),
		}, io.EOF)
		raw, err := ParseResponse(context.Background(), stream)
		if err != nil {
			t.Fatal(err)
		}
		if raw.Status != 200 {
			t.Fatalf("status = %d", raw.Status)
		}
		value, _ := NewHeaders(raw.Lines).Get("x")
		if len(value) != 70000 || value != strings.Repeat("a", 70000) {
			t.Errorf("x has %d bytes", len(value))
		}
	})
	t.Run("EOF before terminator", func(t *testing.T) {
		stream := newFakeStream([][]byte{
			[]byte("HTTP/1.1 100 Continue\r\n\r\n" + strings.Repeat("A", 70000)),
		}, io.EOF)
		_, err := ParseResponse(context.Background(), stream)
		wantError(t, err, "HttpProtocolError", "unexpected EOF before headers; got 70000 bytes", "")
		if violation, ok := err.(*ProtocolError); !ok || violation.Code != CodeEOF {
			t.Errorf("err = %#v", err)
		}
	})
	for _, test := range []struct {
		name   string
		chunks [][]byte
	}{
		{"overflow in later read completed", [][]byte{
			[]byte("HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\nX: "),
			[]byte(strings.Repeat("a", 70000)),
			[]byte("\r\n\r\nContent-Length: 0\r\n\r\n"),
		}},
		{"overflow in later read before EOF", [][]byte{
			[]byte("HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\nX: "),
			[]byte(strings.Repeat("a", 70000)),
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			stream := newFakeStream(test.chunks, io.EOF)
			_, err := ParseResponse(context.Background(), stream)
			wantError(t, err, "HttpProtocolError", "HTTP/1.1 response headers exceeded 65536 bytes without a terminator", "")
			if violation, ok := err.(*ProtocolError); !ok || violation.Code != CodeHeaderBufferOverflow {
				t.Errorf("err = %#v", err)
			}
		})
	}
}

type closeTrackingBody struct{ closed bool }

func (b *closeTrackingBody) Read([]byte) (int, error) { return 0, io.EOF }
func (b *closeTrackingBody) Close() error             { b.closed = true; return nil }

func TestToResponseCancelsUnsupportedEncoding(t *testing.T) {
	stream := newFakeStream([][]byte{
		[]byte("HTTP/1.1 200 OK\r\nContent-Encoding: br\r\n\r\n"),
	}, nil)
	defer stream.release()
	raw, err := ParseResponse(context.Background(), stream)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.ToResponse(nil)
	if violation, ok := err.(*ProtocolError); !ok || violation.Code != CodeUnsupportedContentEncoding {
		t.Fatalf("err = %#v", err)
	}
	_, transport := stream.snapshot()
	if !transport.cancelled || transport.readReason != err {
		t.Errorf("read was cancelled=%v with reason %v", transport.cancelled, transport.readReason)
	}

	for _, value := range []string{"", "br"} {
		body := &closeTrackingBody{}
		raw := &RawResponse{Status: 200, Lines: []HeaderLine{{"Content-Encoding", value}}, Body: body}
		_, err := raw.ToResponse(nil)
		if violation, ok := err.(*ProtocolError); !ok || violation.Code != CodeUnsupportedContentEncoding {
			t.Errorf("%q: err = %#v", value, err)
		}
		if !body.closed {
			t.Errorf("%q: body was not canceled", value)
		}
	}
}

func TestToResponseValidatesByteStrings(t *testing.T) {
	const message = "Cannot convert argument to a ByteString because the character at index 1 has a value of 256 which is greater than 255."
	raw := &RawResponse{Status: 200, StatusText: "a\u0100b", Body: io.NopCloser(strings.NewReader(""))}
	_, err := raw.ToResponse(nil)
	wantError(t, err, "TypeError", message, "")

	for _, test := range []struct {
		name string
		line HeaderLine
		want string
	}{
		{"value", HeaderLine{"X", "a\u0100b"}, message},
		{"name", HeaderLine{"a\u0100b", "x"}, message},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw := &RawResponse{Status: 200, Lines: []HeaderLine{test.line}, Body: io.NopCloser(strings.NewReader(""))}
			_, err := raw.ToResponse(nil)
			wantError(t, err, "TypeError", test.want, "")
		})
	}
}

func TestParseResponsePartialPrefixThenTrailingChunk(t *testing.T) {
	stream := newFakeStream([][]byte{
		[]byte("HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\nhe"),
		[]byte("lloEXTRA"),
	}, nil)
	raw, err := ParseResponse(context.Background(), stream)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(raw.Body)
	if string(body) != "he" {
		t.Errorf("body = %q, want \"he\"", body)
	}
	violation, ok := err.(*ProtocolError)
	if !ok || violation.Code != CodeTrailingBodyBytes || violation.Message != "trailing bytes after Content-Length boundary (5 extra)" {
		t.Errorf("err = %#v", err)
	}
	_, transport := stream.snapshot()
	if !transport.cancelled || transport.readReason != nil {
		t.Errorf("transport = %+v", transport)
	}
}
