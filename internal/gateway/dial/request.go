package dial

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

// RequestInit accepts the ordered headers and body types of httpx.FetchInit,
// plus header records, Headers, strings, byte slices and form fields.
type RequestInit struct {
	Method    string
	MethodSet bool // Set for an explicitly empty method.
	Headers   any  // []httpx.HeaderLine, *jsonx.Object or *httpx.Headers
	Body      any
	Redirect  httpx.RedirectMode
}

type URLSearchParams [][2]string
type FormData []common.HTTPMultipartPart

type PreparedRequest struct {
	Target  proxy.RequestTarget
	Request httpx.Request
}

// ReplayableRequest owns the init for one serial chain of attempts.
type ReplayableRequest struct {
	ctx      context.Context
	url      string
	init     *RequestInit
	prepared *PreparedRequest
	rebuild  bool
}

func NewReplayableRequest(ctx context.Context, rawURL string, init *RequestInit) *ReplayableRequest {
	return &ReplayableRequest{ctx: ctx, url: rawURL, init: init}
}

func (r *ReplayableRequest) Context() context.Context { return r.ctx }

func (r *ReplayableRequest) Prepared() (*PreparedRequest, error) {
	if r.prepared == nil {
		prepared, err := buildPreparedRequest(r.ctx, r.url, r.init)
		if err != nil {
			return nil, err
		}
		r.prepared = prepared
		init := *r.init
		init.Body = nil
		r.init = &init
		r.rebuild = true
	}
	return r.prepared, nil
}

func (r *ReplayableRequest) FetchInit() *RequestInit {
	if r.rebuild {
		r.init = rebuildInitFromPrepared(r.init, r.prepared)
		r.rebuild = false
	}
	return r.init
}

func targetFor(u *weburl.URL, tls bool) proxy.RequestTarget {
	port := 80
	if tls {
		port = 443
	}
	if u.Port() != "" {
		port, _ = strconv.Atoi(u.Port())
	}
	return proxy.RequestTarget{Target: proxy.Target{Host: platform.NormalizeDialHost(u.Hostname()), Port: port}, TLS: tls}
}

func buildPreparedRequest(ctx context.Context, rawURL string, init *RequestInit) (*PreparedRequest, error) {
	u, err := weburl.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	request := httpx.Request{Method: init.Method, Path: u.Pathname() + u.Search(), Headers: extractHeaders(init.Headers)}
	if request.Method == "" && !init.MethodSet {
		request.Method = "GET"
	}
	body, contentType, err := prepareBody(ctx, init.Body)
	if err != nil {
		return nil, err
	}
	request.Body = body
	if contentType != "" && !slices.ContainsFunc(request.Headers, isContentType) {
		request.Headers = append(request.Headers, httpx.HeaderLine{Name: "content-type", Value: contentType})
	}
	return &PreparedRequest{Target: targetFor(u, u.Protocol() == "https:"), Request: request}, nil
}

func isContentType(line httpx.HeaderLine) bool { return strings.EqualFold(line.Name, "content-type") }

func cloneHeaderLines(headers any) []httpx.HeaderLine {
	switch h := headers.(type) {
	case nil:
		return []httpx.HeaderLine{}
	case []httpx.HeaderLine:
		return append([]httpx.HeaderLine{}, h...)
	case *httpx.Headers:
		lines := h.Lines()
		for i := range lines {
			lines[i].Value = strings.Trim(lines[i].Value, " \t\r\n")
		}
		return lines
	case *jsonx.Object:
		lines := make([]httpx.HeaderLine, 0, h.Len())
		for name, value := range h.All() {
			lines = append(lines, httpx.HeaderLine{Name: name, Value: value.(string)})
		}
		return lines
	default:
		panic("invalid request headers")
	}
}

func extractHeaders(input any) []httpx.HeaderLine {
	lines := cloneHeaderLines(input)
	for i := range lines {
		lines[i].Name = jsonx.LowerCase(lines[i].Name)
	}
	return lines
}

func rebuildInitFromPrepared(original *RequestInit, prepared *PreparedRequest) *RequestInit {
	init := *original
	lines := cloneHeaderLines(original.Headers)
	if !slices.ContainsFunc(lines, isContentType) {
		if i := slices.IndexFunc(prepared.Request.Headers, isContentType); i >= 0 {
			lines = append(lines, prepared.Request.Headers[i])
		}
	}
	init.Headers = lines
	init.Body = prepared.Request.Body
	if b, ok := init.Body.(httpx.BytesBody); ok {
		init.Body = slices.Clone(b)
	}
	return &init
}

func prepareBody(ctx context.Context, body any) (bodysource.Replayable, string, error) {
	switch v := body.(type) {
	case nil:
		return nil, "", nil
	case string:
		return httpx.BytesBody(jsonx.ToWellFormed(v)), "", nil
	case httpx.TextBody:
		return httpx.BytesBody(jsonx.ToWellFormed(string(v))), "", nil
	case []byte:
		return httpx.BytesBody(v), "", nil
	case httpx.FormBody:
		return v.BytesBody, v.ContentType, nil
	case bodysource.Replayable:
		return v, "", nil
	case URLSearchParams:
		form := v.Encode()
		return form.BytesBody, form.ContentType, nil
	case FormData:
		form, err := v.Encode(ctx)
		return form.BytesBody, form.ContentType, err
	default:
		return nil, "", errors.New("unsupported BodyInit shape for dial request")
	}
}

func (params URLSearchParams) Encode() httpx.FormBody {
	var b strings.Builder
	escape := func(s string) string {
		return strings.ReplaceAll(strings.ReplaceAll(url.QueryEscape(jsonx.ToWellFormed(s)), "%2A", "*"), "~", "%7E")
	}
	for i, pair := range params {
		if i != 0 {
			b.WriteByte('&')
		}
		b.WriteString(escape(pair[0]))
		b.WriteByte('=')
		b.WriteString(escape(pair[1]))
	}
	return httpx.FormBody{BytesBody: httpx.BytesBody(b.String()), ContentType: "application/x-www-form-urlencoded;charset=UTF-8"}
}

var formLineBreaks = strings.NewReplacer("\r\n", "\r\n", "\r", "\r\n", "\n", "\r\n")

func (form FormData) Encode(ctx context.Context) (httpx.FormBody, error) {
	parts := slices.Clone(form)
	for i := range parts {
		parts[i].Name = formLineBreaks.Replace(parts[i].Name)
		if parts[i].File == nil {
			parts[i].Value = formLineBreaks.Replace(parts[i].Value)
		}
	}
	body, contentType, err := core.EncodeMultipartBody(parts, nil)
	if err != nil {
		return httpx.FormBody{}, err
	}
	data, err := httpx.ReadReplayableBody(ctx, body)
	return httpx.FormBody{BytesBody: data, ContentType: contentType}, err
}
