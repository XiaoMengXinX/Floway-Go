package websearch

import (
	"context"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func fetchSuccess(cached *j.Object) *j.Object {
	return j.NewObject(j.M("ok", true), j.M("cached", cached))
}

func fetchFailure(url, reason string) *j.Object {
	return j.NewObject(j.M("ok", false), j.M("output", openFailedText(url, reason)))
}

func StartBatchFetch(ctx context.Context, parsed ParsedOperations, s *Session) (*j.Object, error) {
	var allowed, blocked []string
	seen := map[string]bool{}
	for _, op := range parsed.Ops {
		if (op.Kind != "open" && op.Kind != "find") || op.Error != "" || op.URL == "" || seen[op.URL] {
			continue
		}
		seen[op.URL] = true
		if IsURLAllowed(op.URL, s.Filters) {
			allowed = append(allowed, op.URL)
		} else {
			blocked = append(blocked, op.URL)
		}
	}
	batch, err := fetchAndCacheManyPages(ctx, allowed, s)
	if err != nil {
		return nil, err
	}
	for _, url := range blocked {
		batch.Set(url, fetchFailure(url, "Blocked by tool filters"))
	}
	return batch, nil
}

func fetchAndCacheManyPages(ctx context.Context, urls []string, s *Session) (*j.Object, error) {
	batch := j.NewInsertionOrderedObject()
	var need []string
	for _, url := range urls {
		if cached, ok := s.PageCache.Object(url); ok {
			batch.Set(url, fetchSuccess(cached))
		} else {
			need = append(need, url)
		}
	}
	if len(need) > 0 {
		if err := runBatchFetch(ctx, need, s, batch); err != nil {
			return nil, err
		}
	}
	return batch, nil
}

// A page or failure may satisfy only one request, even for equivalent URLs.
type fetchOutcome struct {
	row        *j.Object
	failed     bool
	comparable string
	claimed    bool
}

func outcomes(rows *j.Array, failed bool) []fetchOutcome {
	items := make([]fetchOutcome, rows.Len())
	for i, v := range rows.All() {
		row := object(v)
		items[i] = fetchOutcome{row: row, failed: failed, comparable: comparablePageURL(stringField(row, "url"))}
	}
	return items
}

func claimFetchOutcome(items []fetchOutcome, url, comparable string) *fetchOutcome {
	var match *fetchOutcome
	for i := range items {
		item := &items[i]
		if item.claimed {
			continue
		}
		if item.row.Field("url") == url {
			match = item
			break
		}
		if match == nil && item.comparable == comparable {
			match = item
		}
	}
	if match != nil {
		match.claimed = true
	}
	return match
}

func matchPages(urls []string, result *j.Object) []*fetchOutcome {
	failures := outcomes(array(result.Field("failures")), true)
	pages := outcomes(array(result.Field("pages")), false)
	matches := make([]*fetchOutcome, len(urls))
	missing, index := 0, 0
	for i, url := range urls {
		comparable := comparablePageURL(url)
		matches[i] = claimFetchOutcome(failures, url, comparable)
		if matches[i] == nil {
			matches[i] = claimFetchOutcome(pages, url, comparable)
		}
		if matches[i] == nil {
			missing++
			index = i
		}
	}
	// A single unpaired response identifies a redirect unambiguously.
	if missing == 1 && len(pages)+len(failures) == len(urls) {
		for _, group := range [][]fetchOutcome{failures, pages} {
			for i := range group {
				if !group[i].claimed {
					matches[index] = &group[i]
					return matches
				}
			}
		}
	}
	return matches
}

func runBatchFetch(ctx context.Context, urls []string, s *Session, batch *j.Object) error {
	fail := func(reason string) {
		for _, url := range urls {
			batch.Set(url, fetchFailure(url, reason))
		}
	}
	b, reason, err := resolveActiveBackend(ctx, s)
	if err != nil {
		return err
	}
	if reason != "" {
		fail(reason)
		return nil
	}
	result, err := s.service.FetchPage(ctx, b, s.APIKeyID, j.NewObject(j.M("urls", stringArray(urls))))
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		msg, err := errorText(err)
		if err != nil {
			return err
		}
		fail(msg)
		return nil
	}
	if result.Field("type") == "error" {
		fail(backendMessage(result))
		return nil
	}
	for i, match := range matchPages(urls, result) {
		url := urls[i]
		switch {
		case match == nil:
			batch.Set(url, fetchFailure(url, "No page returned"))
		case match.failed:
			batch.Set(url, fetchFailure(url, backendMessage(match.row)))
		default:
			cached := j.NewObject()
			for _, key := range []string{"content", "truncated", "fullContentBytes", "title"} {
				cached.Set(key, match.row.Field(key))
			}
			s.PageCache.Set(url, cached)
			batch.Set(url, fetchSuccess(cached))
		}
	}
	return nil
}
