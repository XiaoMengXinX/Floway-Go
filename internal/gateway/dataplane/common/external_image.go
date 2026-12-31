package common

import (
	"context"
	"io"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const (
	maxRedirects         = 5
	defaultMaxImageBytes = 50 * 1024 * 1024
	defaultFetchTimeout  = 30 * time.Second
)

type ExternalImageFetchResult struct {
	Type       string
	FinalURL   *weburl.URL
	Status     int
	MediaType  *string
	Data       []byte
	LimitBytes int64
	Reason     string
	Err        error
}

type ExternalImageFetcherOptions struct {
	MaxBytes      *int64
	Timeout       *time.Duration
	AllowRedirect func(*weburl.URL) bool
}

type ExternalImageFetcher func(context.Context, string) (ExternalImageFetchResult, error)

func parseExternalURL(value string, base *weburl.URL) *weburl.URL {
	var u *weburl.URL
	var err error
	if base == nil {
		u, err = weburl.Parse(value)
	} else {
		u, err = base.Resolve(value)
	}
	if err != nil || (u.Protocol() != "http:" && u.Protocol() != "https:") || u.Username() != "" || u.Password() != "" {
		return nil
	}
	if clean, _, found := strings.Cut(u.String(), "#"); found {
		u, _ = weburl.Parse(clean)
	}
	return u
}

func contentLengthExceedsLimit(response *httpx.Response, maxBytes int64) bool {
	raw, ok := response.Headers.Get("content-length")
	if !ok {
		return false
	}
	n := zodx.ToNumber(raw)
	return !math.IsInf(n, 0) && n > float64(maxBytes)
}

func readBoundedBody(r *httpx.Response, maxBytes int64) (result ExternalImageFetchResult, err error) {
	tooLarge := ExternalImageFetchResult{Type: "too-large", LimitBytes: maxBytes}
	if r.Body != nil {
		defer func() {
			if closeErr := r.Body.Close(); result.Type == "too-large" {
				err = closeErr
			}
		}()
	}
	if contentLengthExceedsLimit(r, maxBytes) {
		return tooLarge, nil
	}
	if r.Body == nil {
		return ExternalImageFetchResult{Type: "empty-body"}, nil
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if int64(len(data)) > maxBytes {
		return tooLarge, nil
	}
	if err != nil {
		return ExternalImageFetchResult{}, err
	}
	if len(data) == 0 {
		return ExternalImageFetchResult{Type: "empty-body"}, nil
	}
	return ExternalImageFetchResult{Type: "success", Data: data}, nil
}

func fetchExternalImage(ctx context.Context, u *weburl.URL, fetch platform.ExternalResourceFetcher, maxBytes int64, timeout time.Duration, allowRedirect func(*weburl.URL) bool) (ExternalImageFetchResult, error) {
	signal, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	failed := func(err error) (ExternalImageFetchResult, error) {
		if ctx.Err() != nil {
			return ExternalImageFetchResult{}, context.Cause(ctx)
		}
		if signal.Err() != nil {
			return ExternalImageFetchResult{Type: "timeout"}, nil
		}
		return ExternalImageFetchResult{Type: "transport-error", Err: err}, nil
	}
	for redirects := 0; ; redirects++ {
		if ctx.Err() != nil {
			return ExternalImageFetchResult{}, context.Cause(ctx)
		}
		response, err := fetch(signal, u)
		if err != nil {
			return failed(err)
		}
		status := response.Status
		if status >= 200 && status < 300 {
			result, err := readBoundedBody(response, maxBytes)
			if err != nil {
				return failed(err)
			}
			if result.Type == "success" {
				result.FinalURL = u
				result.Status = status
				if mediaType, ok := response.Headers.Get("content-type"); ok {
					result.MediaType = &mediaType
				}
			}
			return result, nil
		}
		if response.Body != nil {
			if err := response.Body.Close(); err != nil {
				return failed(err)
			}
		}
		switch status {
		case 301, 302, 303, 307, 308:
		default:
			return ExternalImageFetchResult{Type: "http-error", Status: status}, nil
		}
		invalid := ExternalImageFetchResult{Type: "invalid-redirect", Status: status}
		if redirects >= maxRedirects {
			invalid.Reason = "too-many-redirects"
			return invalid, nil
		}
		location, ok := response.Headers.Get("location")
		if !ok {
			invalid.Reason = "missing-location"
			return invalid, nil
		}
		u = parseExternalURL(location, u)
		if u == nil {
			invalid.Reason = "invalid-location"
			return invalid, nil
		}
		if allowRedirect != nil && !allowRedirect(u) {
			invalid.Reason = "blocked-location"
			return invalid, nil
		}
	}
}

// The first caller owns the cancellation signal for all requests sharing a URL.
func NewExternalImageFetcher(fetch platform.ExternalResourceFetcher, options ExternalImageFetcherOptions) ExternalImageFetcher {
	limit := int64(defaultMaxImageBytes)
	if options.MaxBytes != nil {
		limit = *options.MaxBytes
	}
	timeout := defaultFetchTimeout
	if options.Timeout != nil {
		timeout = *options.Timeout
	}
	type request struct {
		done   chan struct{}
		result ExternalImageFetchResult
		err    error
	}
	var mu sync.Mutex
	cache := make(map[string]*request)
	return func(ctx context.Context, value string) (ExternalImageFetchResult, error) {
		if ctx.Err() != nil {
			return ExternalImageFetchResult{}, context.Cause(ctx)
		}
		u := parseExternalURL(value, nil)
		if u == nil {
			return ExternalImageFetchResult{Type: "invalid-url"}, nil
		}
		active := fetch
		if active == nil {
			active = platform.GetExternalResourceFetcher()
		}
		key := u.String()
		mu.Lock()
		if req := cache[key]; req != nil {
			mu.Unlock()
			<-req.done
			return req.result, req.err
		}
		req := &request{done: make(chan struct{})}
		cache[key] = req
		mu.Unlock()
		req.result, req.err = fetchExternalImage(ctx, u, active, limit, timeout, options.AllowRedirect)
		if req.err != nil {
			mu.Lock()
			delete(cache, key)
			mu.Unlock()
		}
		close(req.done)
		return req.result, req.err
	}
}
