package hosts

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func inboundHeaders(r *http.Request, raw bool) http.Header {
	h := requestHeaders(r)
	if raw && r.ContentLength > 0 && len(h.Values("Content-Length")) == 0 {
		h = h.Clone()
		h.Set("Content-Length", strconv.FormatInt(r.ContentLength, 10))
	}
	return h
}

func (o *inboundOffload) stopUpload() {
	if o.stop != nil {
		o.stop()
	}
}

func (o *inboundOffload) rawBody(host *pipeline.Host, r *http.Request) (*pipeline.Stream[[]byte], error) {
	if r.Body == nil || r.Body == http.NoBody {
		return nil, nil
	}
	body := r.Body
	remaining := r.ContentLength
	var stopped atomic.Bool
	o.stop = sync.OnceFunc(func() {
		stopped.Store(true)
		body.Close()
	})
	stream, err := pipeline.NewStream(&host.Scope, pipeline.StreamOptions{OnDisposeUnopened: func() func() error { o.stop(); return nil }}, func(ctx context.Context, _ *pipeline.Scope, y pipeline.Yield[[]byte]) error {
		defer o.stop()
		size := int(readSize)
		if remaining > 0 && remaining < int64(size) {
			size = int(remaining)
		}
		for !stopped.Load() && ctx.Err() == nil {
			buf := make([]byte, size)
			n, err := body.Read(buf)
			if stopped.Load() {
				return nil
			}
			if n > 0 {
				remaining -= int64(n)
				if remaining < 0 {
					size = int(readSize)
				}
				y.Ok(buf[:n])
			}
			if err != nil {
				if err != io.EOF {
					y.Err(err)
				}
				break
			}
		}
		return nil
	})
	return &stream, err
}

type streamFailure struct{ error }

type inboundReader struct {
	stop    func()
	reader  *pipeline.Reader[[]byte]
	pending []byte
}

func (r *inboundReader) Read(buf []byte) (int, error) {
	for len(r.pending) == 0 {
		item, ok, err := r.reader.Next()
		if err != nil {
			return 0, streamFailure{err}
		}
		if !ok {
			return 0, io.EOF
		}
		if item.Err != nil {
			return 0, item.Err
		}
		r.pending = item.Value
	}
	n := copy(buf, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}
func (r *inboundReader) Close() error {
	// Discard resumes a suspended producer to drain it in the background.
	r.stop()
	return r.reader.Discard()
}

var errBodyLimit = errors.New("request body exceeds limit")

func (o inboundOffload) readAndRegister(r *http.Request, d *dump.DumpAccumulator, limit *int64, packs *connectionPacks) (common.HTTPRequestBody, error) {
	body, err := o.readLimitedBody(r, d, limit)
	if err == nil && o.pack != nil {
		if err = packs.register(&o); err != nil {
			o.discard(r.Context(), err)
		}
	}
	return body, err
}

func (o *inboundOffload) bodyStage(request *http.Request, packs *connectionPacks) func(*pipeline.StepScope, pipeline.Record) (pipeline.Record, error) {
	return func(scope *pipeline.StepScope, req pipeline.Record) (pipeline.Record, error) {
		services := pipeline.ServicesOf[*common.GatewayServices](scope)
		r := request.WithContext(scope.Context())
		r.Header = make(http.Header)
		r.ContentLength = -1
		headers := core.InboundHTTPHeaders.Get(req)
		for _, key := range []string{"Content-Type", "Content-Length"} {
			value, ok, err := headers.Get(key)
			if err != nil {
				return pipeline.Record{}, err
			}
			if ok {
				r.Header.Set(key, value)
			}
		}
		var limit *int64
		if raw, ok := common.MaxBodyBytes.Lookup(req); ok {
			n, err := jsonx.RequireNonNegativeSafeInteger(raw, "inbound.http.maxBodyBytes")
			if err != nil {
				return pipeline.Record{}, err
			}
			limit = &n
		}
		tooLarge := func() pipeline.Record {
			if services.Dump != nil {
				services.Dump.Error("gateway")
			}
			msg := fmt.Sprintf("Request body exceeds the maximum allowed size of %d bytes.", *limit)
			return pipeline.NewRecord(common.InboundHTTPResponseKey.Of(common.HTTPResponseValue{Head: core.ResponseHead{Status: 413}, GatewayError: &msg}))
		}
		raw := common.InboundHTTPRaw.Get(req)
		r.Body = nil
		if limit != nil && declaredContentLength(r) > *limit {
			if raw != nil {
				if err := scope.Discard(raw); err != nil {
					return pipeline.Record{}, err
				}
			}
			return tooLarge(), nil
		}
		if raw != nil {
			reader, err := raw.Open(scope)
			if err != nil {
				return pipeline.Record{}, err
			}
			r.Body = &inboundReader{reader: reader, stop: o.stopUpload}
		}
		parsed, err := o.readAndRegister(r, services.Dump, limit, packs)
		if errors.Is(err, errBodyLimit) {
			return tooLarge(), nil
		}
		if err != nil {
			return pipeline.Record{}, err
		}
		next := req.Without(common.InboundHTTPRaw, common.MaxBodyBytes).With(common.InboundHTTPBody.Of(parsed))
		var options pipeline.CallOptions
		if packs.size() > 0 {
			services.OnAfterDrain(packs.discardAll)
			options.ServiceSnapshot = services.WithInboundFiles(packs)
		}
		return scope.NextWithOptions(next, options).Wait()
	}
}
