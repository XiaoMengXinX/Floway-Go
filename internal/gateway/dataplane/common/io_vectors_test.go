package common_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func queueVector(c *testvec.Case) {
	q := common.NewAsyncMessageQueue[any]()
	out := j.NewArray()
	var pending <-chan common.MessageStep[any]
	for _, raw := range c.Arg(0).(*j.Array).All() {
		op := asObject(raw)
		switch op.Field("op") {
		case "push":
			out.Append(obj("push", q.Push(op.Field("value"))))
		case "close":
			q.Close()
			out.Append("closed")
		case "abort":
			q.Abort()
			out.Append("aborted")
		case "fail":
			q.Fail(errors.New(str(op.Field("error"))))
			out.Append("failed")
		case "shiftPending":
			pending = q.Shift()
			out.Append("pending-shift")
		case "shift", "settle":
			key := "settled"
			if op.Field("op") == "shift" {
				key = "shift"
				pending = q.Shift()
			}
			select {
			case step := <-pending:
				if step.Err != nil {
					out.Append(obj("rejected", errorOut(step.Err)))
					continue
				}
				value := obj("done", step.Done)
				if !step.Done {
					value.Set("value", step.Value)
				}
				out.Append(obj(key, value))
			default:
				c.Fatal("shift has not settled")
			}
		default:
			c.Fatal(op)
		}
	}
	c.Check(out, nil)
}

func imageVector(c *testvec.Case) {
	var mime string
	switch c.Field("symbol") {
	case "editSupportedMime":
		mime = common.EditSupportedMIME(str(c.Arg(0)))
	case "editFileExt":
		mime = common.EditFileExt(str(c.Arg(0)))
	case "sniffImageMimeFromPrefix":
		mime = common.SniffImageMIMEFromPrefix(c.Arg(0).([]byte))
	case "singleBinaryBlob":
		var chunks []j.LazyChunk
		raw, _ := asObject(c.Arg(0)).Array("chunks")
		for _, v := range raw.All() {
			o := asObject(v)
			if b, ok := o.Object("blob"); ok {
				chunks = append(chunks, j.BlobChunk(j.BlobRef{FileKey: str(b.Field("fileKey")), RawByteLength: int64(integer(b.Field("rawByteLength"))), Encoding: j.BlobEncoding(str(b.Field("encoding")))}))
			} else {
				chunks = append(chunks, j.InlineChunk(str(o.Field("text"))))
			}
		}
		if b := common.SingleBinaryBlob(j.NewText(chunks...)); b != nil {
			c.Check(obj("fileKey", b.FileKey, "rawByteLength", b.RawByteLength, "encoding", b.Encoding), nil)
			return
		}
	default:
		c.Fatal(c.Field("symbol"))
	}
	if mime == "" {
		c.Check(nil, nil)
	} else {
		c.Check(mime, nil)
	}
}

func externalVector(c *testvec.Case) {
	name := str(c.Field("name"))
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00")
	if name == "concurrent same url deduped (fragment ignored)" {
		var calls atomic.Int32
		started := make(chan struct{})
		release := make(chan struct{})
		fetch := common.NewExternalImageFetcher(func(context.Context, *weburl.URL) (*httpx.Response, error) {
			if calls.Add(1) == 1 {
				close(started)
			}
			<-release
			return &httpx.Response{Status: 200, Headers: httpx.NewHeaders(nil), Body: io.NopCloser(bytes.NewReader(png))}, nil
		}, common.ExternalImageFetcherOptions{})
		results := make(chan string, 2)
		run := func(fragment string) {
			r, err := fetch(c.Context(), "https://example.test/image#"+fragment)
			if err != nil {
				c.Error(err)
			}
			results <- r.Type
		}
		go run("first")
		<-started
		go run("second")
		close(release)
		types := []string{<-results, <-results}
		c.Check(obj("calls", calls.Load(), "types", types), nil)
		return
	}
	var requests []string
	ctx, cancel := context.WithCancelCause(c.Context())
	defer cancel(nil)
	var options common.ExternalImageFetcherOptions
	switch name {
	case "content-length exceeds limit":
		limit := int64(10)
		options.MaxBytes = &limit
	case "streamed body exceeds limit":
		limit := int64(8)
		options.MaxBytes = &limit
	case "downstream aborted before call":
		cancel(errors.New("client gone"))
	case "timeout":
		timeout := time.Millisecond
		options.Timeout = &timeout
	}
	fetch := common.NewExternalImageFetcher(func(ctx context.Context, u *weburl.URL) (*httpx.Response, error) {
		requests = append(requests, u.String())
		h := httpx.NewHeaders(nil)
		r := &httpx.Response{Status: 200, Headers: h, Body: io.NopCloser(bytes.NewReader(png))}
		switch name {
		case "success json png":
			h.Set("content-type", "image/png")
		case "success with fragment stripped":
			h.Set("content-type", "image/webp")
		case "http error 404":
			r.Status = 404
		case "content-length exceeds limit":
			h.Set("content-length", "11")
		case "content-length invalid ignored":
			h.Set("content-length", "not-a-number")
		case "empty body":
			r.Body = nil
		case "zero-length stream body":
			r.Body = io.NopCloser(bytes.NewReader(nil))
		case "redirect missing location":
			r.Status = 302
		case "redirect invalid location scheme":
			r.Status = 301
			h.Set("location", "ftp://example.test/x")
		case "redirect relative followed":
			if len(requests) == 1 {
				r.Status = 302
				h.Set("location", "final.png")
			} else {
				h.Set("content-type", "image/png")
			}
		case "too many redirects":
			r.Status = 307
			h.Set("location", "/loop")
		case "308 counted as redirect":
			if len(requests) == 1 {
				r.Status = 308
				h.Set("location", "/end")
			}
		case "305 not redirect -> http error":
			r.Status = 305
		case "transport error":
			return nil, j.TypeErrorf("fetch failed")
		case "timeout":
			<-ctx.Done()
			return nil, context.Cause(ctx)
		}
		return r, nil
	}, options)
	r, err := fetch(ctx, str(c.Arg(0)))
	result := obj("type", r.Type)
	if err != nil {
		result = obj("rejected", errorOut(err))
	} else {
		switch r.Type {
		case "success":
			result.Set("finalUrl", r.FinalURL.String())
			result.Set("status", j.Int(int64(r.Status)))
			result.Set("mediaType", testvec.Normalize(r.MediaType))
			result.Set("data", r.Data)
		case "invalid-redirect":
			result.Set("status", j.Int(int64(r.Status)))
			result.Set("reason", r.Reason)
		case "http-error":
			result.Set("status", j.Int(int64(r.Status)))
		case "too-large":
			result.Set("limitBytes", j.Int(r.LimitBytes))
		case "transport-error":
			result.Set("error", errorOut(r.Err))
		}
	}
	c.Check(obj("results", j.NewArray(result), "requests", requests), nil)
}

func TestExternalImageBlockedRedirectStopsBeforeFetch(t *testing.T) {
	calls := 0
	fetch := common.NewExternalImageFetcher(func(_ context.Context, u *weburl.URL) (*httpx.Response, error) {
		calls++
		if u.Hostname() != "allowed.test" {
			t.Fatal("blocked destination contacted", u)
		}
		headers := httpx.NewHeaders(nil)
		headers.Set("location", "https://blocked.test/image.png")
		return &httpx.Response{Status: 302, Headers: headers}, nil
	}, common.ExternalImageFetcherOptions{AllowRedirect: func(u *weburl.URL) bool { return u.Hostname() == "allowed.test" }})
	result, err := fetch(t.Context(), "https://allowed.test/image.png")
	if err != nil || calls != 1 || result.Type != "invalid-redirect" || result.Reason != "blocked-location" {
		t.Fatal(result, err, calls)
	}
}
