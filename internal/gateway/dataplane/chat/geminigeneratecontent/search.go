package geminigeneratecontent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	translation "github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

const (
	maxSnippet   = 2048
	maxQueries   = 10
	maxURLs      = 20
	maxPageBytes = 65536
	urlOK        = "URL_RETRIEVAL_STATUS_SUCCESS"
	urlFailed    = "URL_RETRIEVAL_STATUS_ERROR"
)

type backend = websearch.ConfiguredBackend
type searchService interface {
	ResolveBackend(context.Context) (*backend, error)
	execute(context.Context, *backend, string, string, object, chan<- struct{}) (object, error)
}

// The service is synchronous. Signal dispatch when it enters the backend,
// so the next request can start while this one is still waiting for I/O.
type dispatchedBackend struct {
	websearch.Backend
	started chan<- struct{}
}

func (b dispatchedBackend) Search(ctx context.Context, q object) (object, error) {
	close(b.started)
	return b.Backend.Search(ctx, q)
}

func (b dispatchedBackend) SearchImages(ctx context.Context, q object) (object, error) {
	close(b.started)
	return b.Backend.SearchImages(ctx, q)
}

func (b dispatchedBackend) FetchPage(ctx context.Context, q object) (object, error) {
	close(b.started)
	return b.Backend.FetchPage(ctx, q)
}

type localService struct{ *websearch.Service }

func (s localService) execute(ctx context.Context, b *backend, id, kind string, q object, started chan<- struct{}) (object, error) {
	target := *b
	target.Impl = dispatchedBackend{b.Impl, started}
	switch kind {
	case urlType:
		return s.FetchPage(ctx, &target, id, q)
	case imageType:
		return s.SearchImages(ctx, &target, id, q)
	default:
		return s.Search(ctx, &target, id, q)
	}
}

type execution struct {
	result, grounding object
	metadata          *j.Array
}
type toolRunner struct {
	search     searchService
	keyID      string
	images     platform.ImageProcessor
	fetch      func() c.ExternalImageFetcher
	options    object
	usedURLs   int
	dispatchMu sync.Mutex
	previous   *slot
}

func httpURL(s string) bool {
	u, err := weburl.Parse(s)
	return err == nil && (u.Protocol() == "http:" || u.Protocol() == "https:")
}
func canonical(s string) string {
	if u, err := weburl.Parse(s); err == nil {
		s, _, _ = strings.Cut(u.String(), "#")
	}
	return s
}
func extract(args object, browse bool) (*j.Array, string) {
	key, alt := "queries", "query"
	if browse {
		key, alt = "urls", "url"
	}
	if args == nil {
		if browse {
			return nil, "Arguments must be a JSON object with a non-empty `urls` array of HTTP(S) URLs."
		}
		return nil, "Arguments must be a JSON object with a non-empty `queries` array."
	}
	raw := args.Field(key)
	if raw == nil || raw == j.Undefined {
		raw = args.Field(alt)
	}
	a, _ := raw.(*j.Array)
	if s, ok := raw.(string); ok {
		a = j.NewArray(s)
	}
	if a == nil && browse {
		return nil, "Missing required `urls` array of HTTP(S) URLs."
	}
	values := j.NewArray()
	seen := map[string]bool{}
	for _, v := range a.All() {
		s, _ := v.(string)
		s = j.Trim(s)
		if s == "" || seen[s] || browse && !httpURL(s) {
			continue
		}
		seen[s] = true
		values.Append(s)
		if !browse && values.Len() == maxQueries {
			break
		}
	}
	if values.Len() == 0 {
		if browse {
			return nil, "`urls` must contain at least one valid HTTP or HTTPS URL."
		}
		return nil, "`queries` must contain at least one non-empty search query string."
	}
	return values, ""
}
func failureResult(kind string, args object, message string) execution {
	if args == nil {
		args = j.NewObject()
	}
	o := j.NewObject(j.M("error", message))
	return execution{result: buildResult(kind, args, o, o, nil)}
}
func backendMessage(b *backend, browse bool) string {
	switch b.Type {
	case "disabled":
		if browse {
			return "URL context retrieval requires an enabled web search backend in Floway search settings."
		}
		return "Web search is not enabled in Floway search settings."
	case "missing-credential":
		return "Configured web search backend '" + string(b.Backend) + "' is missing its API credential."
	}
	return ""
}

// Begin each task in input order. Input errors wait for all tasks and return
// the first by input index; other errors reject without canceling siblings.
func parallel[T any](ctx context.Context, n int, run func(context.Context, int) (T, error)) ([]T, error) {
	results := make([]T, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	failures := make(chan error, n)
	for i := range n {
		sent := make(chan struct{})
		wg.Go(func() {
			close(sent)
			v, err := run(ctx, i)
			if err != nil {
				if _, input := errors.AsType[*translation.InputError](err); !input {
					failures <- err
					return
				}
			}
			results[i], errs[i] = v, err
		})
		<-sent
	}
	go func() { wg.Wait(); close(failures) }()
	if err, ok := <-failures; ok {
		return nil, err
	}
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return results, nil
}

func dispatchBatch[T any](parent context.Context, n int, started chan<- struct{}, run func(context.Context, int, chan<- struct{}) (T, error)) ([]T, error) {
	results := make([]T, n)
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	var wg sync.WaitGroup
	for i := 0; i < n && parent.Err() == nil; i++ {
		sent := make(chan struct{})
		done := make(chan struct{})
		wg.Go(func() {
			defer close(done)
			v, err := run(ctx, i, sent)
			if err != nil {
				cancel(err)
				return
			}
			results[i] = v
		})
		// Validation can finish a query before it reaches the backend.
		select {
		case <-sent:
		case <-done:
		case <-parent.Done():
		}
	}
	if started != nil {
		close(started)
	}
	wg.Wait()
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	return results, nil
}
func renderWebGroup(query string, data object, turn, pos int, chunks *j.Array) object {
	rows := j.NewArray()
	prefix := fmt.Sprintf("%d.%d.", turn, pos)
	if str(data, "type") == "error" {
		msg, ok := data.String("message")
		if !ok {
			msg = str(data, "errorCode")
		}
		rows.Append(resultRow(prefix+"1", "Search failed: "+msg, "", ""))
	} else {
		for i, v := range arr(data, "results").All() {
			entry := as(v)
			var lines []string
			for _, block := range arr(entry, "content").All() {
				lines = append(lines, str(as(block), "text"))
			}
			snippet := websearch.TruncatePreservingCodePoints(j.Trim(strings.Join(lines, "\n")), maxSnippet)
			url, title := str(entry, "source"), str(entry, "title")
			chunks.Append(webChunk(url, title))
			if title == "" {
				title, _ = websearch.ExtractURLHostname(url)
				if title == "" {
					title = url
				}
			}
			row := resultRow(fmt.Sprintf("%s%d", prefix, i+1), snippet, title, url)
			row.Set("publicationTime", entry.Field("pageAge"))
			rows.Append(row)
		}
	}
	return j.NewObject(j.M("query", query), j.M("results", rows))
}
func (r *toolRunner) runSearch(ctx context.Context, b *backend, kind string, queries *j.Array, turn int, started chan<- struct{}) (execution, error) {
	args := j.NewObject(j.M("queries", queries))
	key := "webSearchQueries"
	if kind == imageType {
		key = "imageSearchQueries"
	}
	grounding := j.NewObject(j.M(key, queries))
	if msg := backendMessage(b, false); msg != "" {
		res := failureResult(kind, args, msg)
		res.grounding = grounding
		return res, nil
	}
	data, err := dispatchBatch(ctx, queries.Len(), started, func(ctx context.Context, i int, sent chan<- struct{}) (object, error) {
		request := j.NewObject(j.M("query", queries.At(i)))
		request.Assign(r.options)
		return r.search.execute(ctx, b, r.keyID, kind, request, sent)
	})
	if err != nil {
		return execution{}, err
	}
	chunks := j.NewArray()
	grounding.Set("groundingChunks", chunks)
	var response object
	var parts *j.Array
	if kind == imageType {
		response, parts, err = r.imageResults(ctx, queries, data, chunks)
		if err != nil {
			return execution{}, err
		}
	} else {
		groups := j.NewArray()
		for i, d := range data {
			groups.Append(renderWebGroup(queries.At(i).(string), d, turn, i+1, chunks))
		}
		response = j.NewObject(j.M("result", formatSearchResults(groups)))
	}
	return execution{result: buildResult(kind, args, response, args, parts), grounding: grounding}, nil
}
func (r *toolRunner) runURLs(ctx context.Context, b *backend, urls *j.Array, turn, skipped int, started chan<- struct{}) (execution, error) {
	args := j.NewObject(j.M("urls", urls))
	metadata, chunks := j.NewArray(), j.NewArray()
	add := func(url, status string) {
		metadata.Append(j.NewObject(j.M("retrievedUrl", url), j.M("urlRetrievalStatus", status)))
	}
	msg := backendMessage(b, true)
	var batch object
	if msg == "" {
		var err error
		batch, err = r.search.execute(ctx, b, r.keyID, urlType, with(args, "maxBytes", j.Int(maxPageBytes)), started)
		if err != nil {
			return execution{}, err
		}
		if str(batch, "type") == "error" {
			msg = str(batch, "message")
			if !has(batch, "message") || batch.Field("message") == nil {
				msg = "URL retrieval failed (" + str(batch, "errorCode") + ")."
			}
		}
	}
	if msg != "" || str(batch, "type") == "error" {
		for _, v := range urls.All() {
			add(v.(string), urlFailed)
		}
		res := failureResult(urlType, args, msg)
		res.metadata = metadata
		return res, nil
	}
	exact, normalized, failures := map[string]object{}, map[string]object{}, map[string]object{}
	pages := arr(batch, "pages")
	for _, v := range pages.All() {
		page := as(v)
		url := str(page, "url")
		exact[url] = page
		normalized[canonical(url)] = page
	}
	for _, v := range arr(batch, "failures").All() {
		failures[str(as(v), "url")] = as(v)
	}
	rows := j.NewArray()
	for i, v := range urls.All() {
		url := v.(string)
		page := exact[url]
		if page == nil {
			page = normalized[canonical(url)]
		}
		if page == nil && urls.Len() == 1 && pages.Len() == 1 {
			page = as(pages.At(0))
		}
		index := fmt.Sprintf("%d.%d", turn, i+1)
		if page == nil {
			f := failures[url]
			reason, ok := f.String("message")
			if !ok {
				reason, ok = f.String("errorCode")
			}
			if !ok {
				reason = "unavailable"
			}
			rows.Append(resultRow(index, "I'm sorry. I'm not able to access the website(s) you've provided ("+reason+").", url, url))
			add(url, urlFailed)
		} else {
			title, source := str(page, "title"), str(page, "url")
			chunks.Append(webChunk(source, title))
			if title == "" {
				title = source
			}
			snippet := str(page, "content")
			if page.Field("truncated") == true {
				snippet += "\n\n[Content truncated at 65536 bytes.]"
			}
			rows.Append(resultRow(index, snippet, title, source))
			add(url, urlOK)
		}
	}
	response := j.NewObject(j.M("result", formatSearchResults(j.NewArray(j.NewObject(j.M("results", rows))))))
	if skipped > 0 {
		response.Set("warning", fmt.Sprintf("Skipped %d URL(s) due to the 20-URL per-request limit.", skipped))
	}
	visible := j.NewObject(j.M("urlMetadata", metadata))
	return execution{buildResult(urlType, args, response, visible, nil), j.NewObject(j.M("groundingChunks", chunks)), metadata}, nil
}
