package dial

import (
	"bytes"
	"context"
	"io"
	"net/url"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func readLines(a *jsonx.Array) []httpx.HeaderLine {
	if a == nil {
		return nil
	}
	lines := make([]httpx.HeaderLine, a.Len())
	for i, v := range a.All() {
		pair := stringsOf(v.(*jsonx.Array))
		lines[i] = httpx.HeaderLine{Name: pair[0], Value: pair[1]}
	}
	return lines
}
func lineValues(lines []httpx.HeaderLine) [][2]string {
	var result [][2]string
	for _, line := range lines {
		result = append(result, [2]string{line.Name, line.Value})
	}
	return result
}

type replayBody struct{ length int64 }

func (r *replayBody) ContentLength() int64 { return r.length }
func (r *replayBody) Open(context.Context) (io.ReadCloser, error) {
	panic("unexpected read of replayable body")
}

func readBody(v any) any {
	o, ok := v.(*jsonx.Object)
	if !ok {
		return v
	}
	switch {
	case o.Has("$bytes"):
		return decode(str(o, "$bytes"))
	case o.Has("$arrayBuffer"):
		return decode(str(o, "$arrayBuffer"))
	case o.Has("$blob"):
		return []byte("abc")[:integer(o, "$blob")]
	case o.Has("$stream"):
		return io.NopCloser(strings.NewReader("stream"))
	case o.Has("$replayable"):
		return &replayBody{integer(o, "$replayable")}
	case o.Has("$urlSearchParams"):
		var params URLSearchParams
		for pair := range strings.SplitSeq(str(o, "$urlSearchParams"), "&") {
			key, value, _ := strings.Cut(pair, "=")
			key, _ = url.QueryUnescape(key)
			value, _ = url.QueryUnescape(value)
			params = append(params, [2]string{key, value})
		}
		return params
	case o.Has("$formData"):
		var form FormData
		for _, v := range array(o, "$formData").All() {
			pair := stringsOf(v.(*jsonx.Array))
			form = append(form, common.HTTPMultipartPart{Name: pair[0], Value: pair[1]})
		}
		return form
	}
	return o
}

func readInit(o *jsonx.Object) *RequestInit {
	init := &RequestInit{Method: str(o, "method"), MethodSet: o.Has("method")}
	if o.Has("body") {
		init.Body = readBody(o.Field("body"))
	}
	switch h := o.Field("headers").(type) {
	case *jsonx.Array:
		init.Headers = readLines(h)
	case *jsonx.Object:
		if h.Has("$headers") {
			init.Headers = httpx.NewHeaders(readLines(array(h, "$headers")))
		} else {
			init.Headers = h
		}
	}
	if str(o, "redirect") == "manual" {
		init.Redirect = httpx.RedirectManual
	}
	return init
}

func targetValue(t proxy.RequestTarget) *jsonx.Object {
	o := obj("host", t.Host, "port", t.Port, "tls", t.TLS)
	if t.ALPN != nil {
		o.Set("alpn", t.ALPN)
	}
	return o
}

func messageValue(method string, headers []httpx.HeaderLine, body any) *jsonx.Object {
	lines := lineValues(headers)
	var boundary string
	for i, line := range lines {
		if prefix, rest, ok := strings.Cut(line[1], "boundary="); ok {
			boundary = rest
			lines[i][1] = prefix + "boundary=BOUNDARY"
		}
	}
	o := obj("headers", lines)
	if method != "" {
		o.Set("method", method)
	}
	switch b := body.(type) {
	case httpx.BytesBody:
		data := []byte(b)
		if boundary != "" {
			data = bytes.ReplaceAll(data, []byte(boundary), []byte("BOUNDARY"))
		}
		o.Set("body", bytesValue(data))
	case *replayBody:
		o.Set("body", obj("$replayable", b.ContentLength()))
	case nil:
	default:
		panic("unexpected body type")
	}
	return o
}

func preparedValue(target proxy.RequestTarget, r *httpx.Request) *jsonx.Object {
	req := messageValue(r.Method, r.Headers, r.Body)
	req.Set("path", r.Path)
	return obj("target", targetValue(target), "request", req)
}

func replayVector(c *testvec.Case) {
	args := array(c.Raw, "args")
	o := args.At(1).(*jsonx.Object)
	init := readInit(o)
	ctx := context.Background()
	if o.Has("signal") {
		ctx = c.Context()
	}
	owner := NewReplayableRequest(ctx, args.At(0).(string), init)
	if owner.FetchInit() != init {
		c.Fatal("initial init changed")
	}
	prepared, err := owner.Prepared()
	if err != nil {
		check(c, "error", errorValue(err))
		if owner.FetchInit() != init {
			c.Error("init changed on failure")
		}
		return
	}
	check(c, "prepared", preparedValue(prepared.Target, &prepared.Request))
	again, err := owner.Prepared()
	check(c, "preparedCached", again == prepared && err == nil)
	after := owner.FetchInit()
	if after == init {
		c.Error("init not rebuilt")
	}
	check(c, "fetchInitStable", after == owner.FetchInit())
	result := messageValue(after.Method, after.Headers.([]httpx.HeaderLine), after.Body)
	if after.Body == nil {
		result.Set("body", nil)
	}
	if after.Redirect == httpx.RedirectManual {
		result.Set("redirect", "manual")
	}
	if owner.Context() != ctx {
		c.Fatal("changed request signal")
	}
	if owner.Context().Done() != nil {
		result.Set("signal", "$signal")
	}
	check(c, "fetchInitAfter", result)
	if b, ok := init.Body.(*replayBody); ok && (prepared.Request.Body != b || after.Body != b) {
		c.Error("replayable body identity lost")
	}
}

func TestPreparedFormAndHeaders(t *testing.T) {
	form := FormData{{Name: "x\ny", Value: "a\nb\rc\r\nd"}}
	init := &RequestInit{MethodSet: true, Headers: httpx.NewHeaders([]httpx.HeaderLine{{Name: "X", Value: " a\t"}}), Body: form}
	replay := NewReplayableRequest(t.Context(), "https://x", init)
	p, err := replay.Prepared()
	if err != nil {
		t.Fatal(err)
	}
	if p.Request.Method != "" || p.Request.Headers[0] != (httpx.HeaderLine{Name: "x", Value: "a"}) {
		t.Fatal(p.Request)
	}
	data := p.Request.Body.(httpx.BytesBody)
	if !bytes.Contains(data, []byte("name=\"x%0D%0Ay\"\r\n\r\na\r\nb\r\nc\r\nd\r\n")) {
		t.Fatalf("%q", data)
	}
	retry := replay.FetchInit()
	if !bytes.Equal(data, retry.Body.(httpx.BytesBody)) || retry.Headers.([]httpx.HeaderLine)[0].Value != "a" || form[0].Name != "x\ny" {
		t.Fatal(retry)
	}
}
func TestUnicodeHeaderName(t *testing.T) {
	got := extractHeaders([]httpx.HeaderLine{{Name: "X-İ", Value: "v"}})
	if got[0].Name != "x-i\u0307" {
		t.Fatal(got)
	}
}
