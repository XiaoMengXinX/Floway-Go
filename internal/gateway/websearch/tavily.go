package websearch

import (
	"context"
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const (
	tavilySearchURL  = "https://api.tavily.com/search"
	tavilyExtractURL = "https://api.tavily.com/extract"
)

type tavily struct{ provider }

func NewTavily(key string, options BackendOptions) Backend { return &tavily{provider{key, options}} }

func (t *tavily) send(ctx context.Context, url string, body *j.Object) (*httpx.Response, error) {
	return t.post(ctx, url, []httpx.HeaderLine{{Name: "authorization", Value: "Bearer " + t.key}, {Name: "content-type", Value: "application/json"}}, body, false)
}

func tavilyDomainList(body *j.Object, key string, list []string) {
	if len(list) > 0 {
		body.Set(key, stringArray(list))
	}
}

func toTavilyLanguage(tag string) string {
	if zh := chineseTag(tag); zh != "" {
		return zh
	}
	lang, _, _ := strings.Cut(tag, "-")
	if twoLetters(lang) {
		return lang
	}
	return ""
}

func normalizeTavilyResult(o *j.Object) *j.Object {
	return normalizeResult(o, o.Field("content"), "published_date")
}

func (t *tavily) Search(ctx context.Context, r *j.Object) (*j.Object, error) {
	return t.search(ctx, r, false)
}

func (t *tavily) SearchImages(ctx context.Context, r *j.Object) (*j.Object, error) {
	return t.search(ctx, r, true)
}

func (t *tavily) search(ctx context.Context, r *j.Object, images bool) (*j.Object, error) {
	query, invalid := validateWebSearchQuery(stringField(r, "query"))
	if invalid != nil {
		return invalid, nil
	}
	limit := resultLimit(r)
	if images {
		limit = min(limit, 20)
	}
	body := j.NewObject(j.M("query", query), j.M("max_results", j.Float(limit)))
	if r.Field("indexOnly") == true {
		body.Set("max_age_hours", j.Int(-1))
	}
	setText(body, "country", country(r))
	setText(body, "language", toTavilyLanguage(languageTag(r)))
	tavilyDomainList(body, "include_domains", domains(r, "allowedDomains"))
	tavilyDomainList(body, "exclude_domains", domains(r, "blockedDomains"))
	if images {
		body.Set("include_images", true)
		body.Set("include_image_descriptions", true)
	}
	filter, err := ResolveWebSearchDateFilter(r)
	if err != nil {
		return nil, err
	}
	if filter != nil {
		setText(body, "time_range", filter.Range)
		if filter.AfterMS != nil {
			body.Set("start_date", formatISOUTCWholeSeconds(*filter.AfterMS)[:10])
		}
		if filter.BeforeMS != nil {
			body.Set("end_date", formatISOUTCWholeSeconds(*filter.BeforeMS)[:10])
		}
	}
	const fallback = "Tavily search failed."
	res, err := t.send(ctx, tavilySearchURL, body)
	if err != nil {
		return caught(err, fallback), nil
	}
	if !statusOK(res.Status) {
		return searchFailure(res, "Tavily"), nil
	}
	payload, err := readJSON(res)
	if err != nil {
		return caught(err, fallback), nil
	}
	rows, ok := payload.Array("results")
	if !ok {
		return unexpectedShape("Tavily"), nil
	}
	if images {
		return collectTavilyImages(rows, array(payload.Field("images")), limit), nil
	}
	return normalizedResults("results", rows, limit, normalizeTavilyResult), nil
}

func collectTavilyImages(results, rawImages *j.Array, limit float64) *j.Object {
	out := j.NewArray()
	seen := map[string]bool{}
	collect := func(items *j.Array, source, title string) {
		for _, v := range items.All() {
			if float64(out.Len()) >= limit {
				return
			}
			url, ok := v.(string)
			if !ok {
				url = stringField(object(v), "url")
			}
			url = j.Trim(url)
			if url == "" || seen[url] {
				continue
			}
			seen[url] = true
			out.Append(imageResult(url, source, title, "", stringField(object(v), "description")))
		}
	}
	for _, v := range results.All() {
		row := object(v)
		collect(array(row.Field("images")), stringField(row, "url"), stringField(row, "title"))
	}
	collect(rawImages, "", "")
	return success("images", out)
}

func (t *tavily) FetchPage(ctx context.Context, r *j.Object) (*j.Object, error) {
	size, err := ResolveFetchPageMaxBytes(r.Field("maxBytes"))
	if err != nil {
		return nil, err
	}
	body := j.NewObject(j.M("urls", r.Field("urls")), j.M("extract_depth", "basic"), j.M("format", "markdown"))
	const fallback = "Tavily extract failed."
	res, err := t.send(ctx, tavilyExtractURL, body)
	if err != nil {
		return caught(err, fallback), nil
	}
	if !statusOK(res.Status) {
		return httpFailure(res, fmt.Sprintf("Tavily extract failed (HTTP %d).", res.Status), fallback), nil
	}
	payload, err := readJSON(res)
	if err != nil {
		return caught(err, fallback), nil
	}
	if payload == nil {
		return unavailable("Tavily extract returned an unexpected payload."), nil
	}
	rows, ok := payload.Array("results")
	failed, hasFailed := payload.Array("failed_results")
	if !ok && !hasFailed {
		return unexpectedShape("Tavily extract"), nil
	}
	pages, failures := j.NewArray(), j.NewArray()
	for _, v := range rows.All() {
		row := object(v)
		if url, ok := row.String("url"); ok {
			title := row.Field("title")
			if title == "" {
				title = nil
			}
			pages.Append(pageResult(url, title, stringField(row, "raw_content"), size))
		}
	}
	for _, v := range failed.All() {
		row := object(v)
		if url, ok := row.String("url"); ok {
			item := pageFailure(url, "unavailable")
			setText(item, "message", stringField(row, "error"))
			failures.Append(item)
		}
	}
	return pageResults(pages, failures), nil
}
