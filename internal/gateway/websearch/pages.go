package websearch

import (
	"context"
	"sync"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// The reader validates its byte limit only after ruling out a batch-wide failure.
func fetchPages(ctx context.Context, r *j.Object, microsoft bool, read func(context.Context, string, float64) (pageOutcome, error)) (*j.Object, error) {
	urls := stringsOf(array(r.Field("urls")))
	pages, failures := j.NewArray(), j.NewArray()
	if len(urls) == 0 {
		return pageResults(pages, failures), nil
	}
	var size float64
	var err error
	if microsoft {
		size, err = ResolveFetchPageMaxBytes(r.Field("maxBytes"))
		if err != nil {
			return nil, err
		}
	}
	outcomes := make([]pageOutcome, len(urls))
	errs := make([]error, len(urls))
	var wg sync.WaitGroup
	for i, url := range urls {
		wg.Add(1)
		startDispatch(ctx, func(ctx context.Context) {
			defer wg.Done()
			outcome, err := read(ctx, url, size)
			if err != nil {
				outcome = pageOutcome{}
				outcome.message, errs[i] = errorText(err)
			}
			outcomes[i] = outcome
		})
	}
	wg.Wait()
	allHard := true
	for i, o := range outcomes {
		if errs[i] != nil {
			return nil, errs[i]
		}
		if o.status != 0 && o.status < 500 {
			allHard = false
		}
	}
	if allHard {
		return unavailable(outcomes[0].message), nil
	}
	if !microsoft {
		size, err = ResolveFetchPageMaxBytes(r.Field("maxBytes"))
		if err != nil {
			return nil, err
		}
	}
	for i, o := range outcomes {
		if o.page != nil {
			page := pageResult(stringField(o.page, "url"), o.page.Field("title"), stringField(o.page, "content"), size)
			page.Set("requestedUrl", urls[i])
			pages.Append(page)
		} else {
			code := HTTPStatusToErrorCode(o.status)
			if microsoft && o.status == 430 {
				code = "too_many_requests"
			}
			item := pageFailure(urls[i], code)
			item.Set("message", o.message)
			failures.Append(item)
		}
	}
	return pageResults(pages, failures), nil
}
