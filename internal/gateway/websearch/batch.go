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
		if isURL(op.URL) && IsURLAllowed(op.URL, s.Filters) {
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
		if cached, ok := s.PageCache.Object(s.PageCacheKey(url)); ok {
			if target, ok := cached.String("destination"); ok && (!isURL(target) || !IsURLAllowed(target, s.Filters)) {
				batch.Set(url, fetchFailure(url, "Blocked by tool filters"))
			} else {
				batch.Set(url, fetchSuccess(cached))
			}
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

// Prefer exact request identity and consume distinct responses before sharing fragment aliases.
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
		items[i] = fetchOutcome{row: row, failed: failed, comparable: comparablePageURL(stringOr(row, "requestedUrl", stringField(row, "url")))}
	}
	return items
}

func claimFetchOutcome(items []fetchOutcome, url string, canonical bool) *fetchOutcome {
	key := url
	if canonical {
		key = comparablePageURL(url)
	}
	for i := range items {
		item := &items[i]
		if item.claimed {
			continue
		}
		candidate := stringOr(item.row, "requestedUrl", stringField(item.row, "url"))
		if canonical {
			candidate = item.comparable
		}
		if candidate == key {
			item.claimed = true
			return item
		}
	}
	return nil
}

func matchPages(urls []string, result *j.Object) []*fetchOutcome {
	failures := outcomes(array(result.Field("failures")), true)
	pages := outcomes(array(result.Field("pages")), false)
	matches := make([]*fetchOutcome, len(urls))

	// Provider-supplied original identities take precedence over returned
	// URLs, so a redirect to another requested URL cannot claim its result.
	for i, url := range urls {
		for n := range pages {
			page := &pages[n]
			if !page.claimed && page.row.Field("requestedUrl") == url {
				page.claimed = true
				matches[i] = page
				break
			}
		}
	}
	for _, canonical := range []bool{false, true} {
		for i, url := range urls {
			if matches[i] != nil {
				continue
			}
			match := claimFetchOutcome(failures, url, canonical)
			if match == nil {
				match = claimFetchOutcome(pages, url, canonical)
			}
			matches[i] = match
		}
	}
	// A backend may fetch a resource only once even when several callers
	// supplied different fragments. Reuse only the same normalized request
	// resource, never a distinct URL merely sharing a redirect destination.
	for i, url := range urls {
		if matches[i] != nil {
			continue
		}
		key := comparablePageURL(url)
		for n, other := range urls {
			if matches[n] != nil && comparablePageURL(other) == key {
				matches[i] = matches[n]
				if matches[n].failed {
					break
				}
			}
		}
	}
	// One unpaired result is unambiguous only when one request remains.
	missing, index := 0, 0
	for i, match := range matches {
		if match == nil {
			missing++
			index = i
		}
	}
	if missing == 1 {
		var leftover *fetchOutcome
		count := 0
		for _, group := range [][]fetchOutcome{failures, pages} {
			for i := range group {
				if !group[i].claimed {
					count++
					leftover = &group[i]
				}
			}
		}
		if count == 1 {
			matches[index] = leftover
		}
	}
	return matches
}

// PageMatch associates a provider page or operation failure with its original
// request position. A missing outcome has neither Page nor Failure.
type PageMatch struct {
	Page    *j.Object
	Failure *j.Object
}

func MatchPageResults(urls []string, result *j.Object) []PageMatch {
	matches := matchPages(urls, result)
	out := make([]PageMatch, len(matches))
	for i, matched := range matches {
		if matched == nil {
			continue
		}
		if matched.failed {
			out[i].Failure = matched.row
		} else {
			out[i].Page = matched.row
		}
	}
	return out
}

// PageCacheKey separates live and indexed-only results within a tool session.
func (s *Session) PageCacheKey(url string) string {
	if s.Filters.Field("indexOnly") == true {
		return "indexed:" + url
	}
	return url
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
	fetch := s.service.FetchPage
	if s.Filters.Field("indexOnly") == true {
		fetch = s.service.fetchIndexedPages
	}
	result, err := fetch(ctx, b, s.APIKeyID, j.NewObject(j.M("urls", stringArray(urls))))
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
	for i, match := range MatchPageResults(urls, result) {
		url := urls[i]
		switch {
		case match.Page == nil && match.Failure == nil:
			batch.Set(url, fetchFailure(url, "No page returned"))
		case match.Failure != nil:
			batch.Set(url, fetchFailure(url, backendMessage(match.Failure)))
		case !isURL(stringField(match.Page, "url")) || !IsURLAllowed(stringField(match.Page, "url"), s.Filters):
			batch.Set(url, fetchFailure(url, "Blocked by tool filters"))
		default:
			cached := j.NewObject()
			for _, key := range []string{"content", "truncated", "fullContentBytes", "title"} {
				cached.Set(key, match.Page.Field(key))
			}
			if destination := stringField(match.Page, "url"); comparablePageURL(destination) != comparablePageURL(url) {
				cached.Set("destination", destination)
			}
			s.PageCache.Set(s.PageCacheKey(url), cached)
			batch.Set(url, fetchSuccess(cached))
		}
	}
	return nil
}
