// Package hosts connects authenticated gateway requests to compiled pipelines.
package hosts

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/models"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
	"golang.org/x/net/http/httpguts"
)

type WithUpstreamKind func(context.Context, string, *gwruntime.Bindings, func(context.Context) error) error

type WithPipelineStages func(context.Context, string, *gwruntime.Bindings, func() error) error

type Options struct {
	ModelsCatalog      *models.Registry
	WithModelsCatalog  func(*http.Request, func() error) error
	WithPipelineStages WithPipelineStages
	Assertions         pipeline.AssertionMode
	Now                func() time.Time
	Resolvers          gwruntime.Resolvers
	WithUpstreamKind   WithUpstreamKind
}

func (o Options) bind(b *gwruntime.Bindings) catalog.WithUpstreamKind {
	if o.WithUpstreamKind == nil {
		return nil
	}
	return func(ctx context.Context, kind string, f func(context.Context) error) error {
		return o.WithUpstreamKind(ctx, kind, b, f)
	}
}

func requestURL(r *http.Request) string {
	u := *r.URL
	if u.Scheme == "" {
		u.Scheme = "http"
		if r.TLS != nil {
			u.Scheme = "https"
		}
	}
	if u.Host == "" {
		u.Host = r.Host
	}
	return u.String()
}

func requestHeaders(r *http.Request) http.Header {
	if r.Host == "" || r.Header.Get("Host") != "" {
		return r.Header
	}
	// net/http moves Host out of the header map for incoming requests.
	h := r.Header.Clone()
	h.Set("Host", r.Host)
	return h
}

func fatalUTF8(data []byte) (string, error) {
	return jsonx.DecodeUTF8(bytes.TrimPrefix(data, []byte("\ufeff")))
}

func forgivingUTF8(data []byte) string {
	return shared.DecodeUTF8Lossy(bytes.TrimPrefix(data, []byte("\ufeff")))
}

var flowayAuthHeaders = map[string]bool{
	"authorization": true, "x-api-key": true, "x-goog-api-key": true, "x-floway-admin-key": true, "x-floway-session": true,
}

func StripFlowayAuthHeaders(headers pipeline.Headers) pipeline.Headers {
	return headers.Filter(func(h pipeline.Header) bool { return !flowayAuthHeaders[strings.ToLower(h.Name)] })
}

func WebHeaderPairs(headers http.Header) []contracts.DumpHeader {
	pairs, _ := pipeline.HeadersFromHTTP(headers).PlainEntries()
	slices.SortStableFunc(pairs, func(a, b [2]string) int { return strings.Compare(a[0], b[0]) })
	return dumpHeaders(pairs)
}

func dumpHeaders(pairs [][2]string) []contracts.DumpHeader {
	headers := make([]contracts.DumpHeader, len(pairs))
	for i, p := range pairs {
		headers[i] = contracts.DumpHeader{Name: p[0], Value: p[1]}
	}
	return headers
}

func allowsBody(status int) bool {
	return status != 204 && status != 205 && status != 304 && (status < 100 || status >= 200)
}

func responseInit(status int, lines [][2]string) (gwruntime.ResponseInit, error) {
	if status < 200 || status > 599 {
		return gwruntime.ResponseInit{}, jsonx.RangeErrorf(`init["status"] must be in the range of 200 to 599, inclusive.`)
	}
	h := make(http.Header)
	for _, p := range lines {
		if !httpguts.ValidHeaderFieldName(p[0]) {
			return gwruntime.ResponseInit{}, jsonx.TypeErrorf(`Headers.append: "%s" is an invalid header name.`, p[0])
		}
		value := strings.Trim(p[1], " \t\r\n")
		if strings.ContainsAny(value, "\x00\r\n") {
			return gwruntime.ResponseInit{}, jsonx.TypeErrorf("Headers.append: \"%s\" is an invalid header value.", value)
		}
		h.Add(p[0], value)
	}
	headers := make(http.Header)
	for _, field := range pipeline.HeadersFromHTTP(h) {
		headers.Add(field.Name, field.Reveal())
	}
	return gwruntime.ResponseInit{Status: status, Header: headers}, nil
}

var errBuffered = errors.New("renderHostError must return a buffered InboundHttpResponse")

func allowedBytes(v common.HTTPResponseValue) ([]byte, error) {
	if !allowsBody(v.Head.Status) {
		return nil, nil
	}
	data, defined, err := common.SerializeBufferedHTTPResponseBody(v.Body)
	if !defined && err == nil {
		return nil, errBuffered
	}
	return data, err
}

func bufferedResponse(status int, lines [][2]string, data []byte) (*gwruntime.BufferedResponse, error) {
	init, err := responseInit(status, lines)
	if err != nil {
		return nil, err
	}
	return &gwruntime.BufferedResponse{ResponseInit: init, Body: data}, nil
}

func RenderBufferedInboundHTTPResponse(response pipeline.Record) (*gwruntime.BufferedResponse, error) {
	v := common.InboundHTTPResponseKey.Get(response)
	if v.Stream != nil || v.Bytes != nil {
		return nil, errBuffered
	}
	lines, err := v.Head.Headers.PlainEntries()
	if err != nil {
		return nil, err
	}
	data, err := allowedBytes(v)
	if err != nil {
		return nil, err
	}
	return bufferedResponse(v.Head.Status, lines, data)
}

func authenticate(rs gwruntime.Resolvers, r *http.Request) (authenticated *http.Request, failure common.HostError) {
	defer func() {
		if cause := recover(); cause != nil {
			failure.Error = cause
		}
	}()
	if rejected := gwruntime.CheckDataPlaneCredentials(r); rejected != nil {
		return nil, common.HostError{Failure: rejected}
	}
	b, err := rs.GatewayRuntimeBindingsFromContext(r)
	if err != nil {
		return nil, common.HostError{Error: err}
	}
	authenticated, rejected, err := gwruntime.AuthenticateDataPlaneRequest(r, b.Repo)
	return authenticated, common.HostError{Error: err, Failure: rejected}
}

func CreateDataPlaneAuthMiddleware(rs gwruntime.Resolvers, resolve func(*http.Request) common.HostErrorRenderer, next gwruntime.Handler) gwruntime.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		authenticated, failure := authenticate(rs, r)
		if authenticated != nil {
			return next(w, authenticated)
		}
		response, err := RenderBufferedInboundHTTPResponse(resolve(r)(failure))
		if err != nil {
			return err
		}
		return response.Write(w, r)
	}
}
