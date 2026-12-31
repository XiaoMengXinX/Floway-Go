package websearch

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const (
	microsoftSearchURL              = "https://api.microsoft.ai/v3/search/web"
	microsoftImageSearchURL         = "https://api.microsoft.ai/v3/search/images"
	microsoftBrowseURL              = "https://api.microsoft.ai/v3/browse"
	microsoftImageMaxResults        = 30
	microsoftBrowseDefaultMaxLength = 50000
	microsoftBrowseMaxLength        = 500000
)

type microsoft struct{ provider }

func NewMicrosoftWebIQ(key string, options BackendOptions) Backend {
	return &microsoft{provider{key, options}}
}

func (m *microsoft) postMicrosoftJSON(ctx context.Context, url string, body *j.Object) (*httpx.Response, error) {
	return m.post(ctx, url, []httpx.HeaderLine{{Name: "content-type", Value: "application/json"}, {Name: "x-apikey", Value: m.key}}, body, true)
}

func toMicrosoftQuery(r *j.Object, query string) string {
	parts := []string{query}
	for _, d := range domains(r, "allowedDomains") {
		parts = append(parts, "site:"+d)
	}
	for _, d := range domains(r, "blockedDomains") {
		parts = append(parts, "-site:"+d)
	}
	return strings.Join(parts, " ")
}

var regionPattern = regexp.MustCompile(`^[a-zA-Z]{2}$`)

func toMicrosoftRegion(r *j.Object) string {
	if s := country(r); regionPattern.MatchString(s) {
		return strings.ToUpper(s)
	}
	return ""
}

func toMicrosoftLanguage(r *j.Object) string {
	lang, _, _ := strings.Cut(languageTag(r), "-")
	if twoLetters(lang) {
		return lang
	}
	return ""
}

func toMicrosoftLocation(r *j.Object) string {
	coords := object(object(r.Field("userLocation")).Field("coordinates"))
	lat, latOK := coords.Number("latitude")
	lon, lonOK := coords.Number("longitude")
	if latOK && lonOK && math.Abs(lat.Float64()) <= 90 && math.Abs(lon.Float64()) <= 180 {
		return "lat:" + j.FormatFloat(lat.Float64()) + ";long:" + j.FormatFloat(lon.Float64())
	}
	return ""
}

func toMicrosoftFreshness(filter *DateFilter) string {
	if filter == nil {
		return ""
	}
	if filter.Range != "" {
		return filter.Range
	}
	from, to := "..", ".."
	if filter.AfterMS != nil {
		from = formatISOUTCWholeSeconds(*filter.AfterMS)
	}
	if filter.BeforeMS != nil {
		to = formatISOUTCWholeSeconds(*filter.BeforeMS)
	}
	return from + "/" + to
}

func normalizeImageResult(o *j.Object) *j.Object {
	row := imageResult(stringField(o, "url"), stringField(o, "hostPageUrl"), stringField(o, "title"), stringField(o, "domain"), stringField(o, "caption"))
	return microsoftRedirect(row, o, "imageUrl")
}

func normalizeMicrosoftResult(o *j.Object) *j.Object {
	return microsoftRedirect(normalizeResult(o, o.Field("content"), "lastUpdatedAt", "crawledAt"), o, "source")
}

// Retain provider-known redirect host only until the shared domain check.
func microsoftRedirect(row, raw *j.Object, urlField string) *j.Object {
	if row == nil {
		return nil
	}
	url := j.Trim(stringField(row, urlField))
	if url != "" && j.Trim(stringField(raw, "clickUrl")) == url {
		if host, ok := NormalizeDomainEntry(stringField(raw, "domain")); ok {
			row.Set("destinationHost", host)
		} else {
			row.Set("destinationHost", nil)
		}
	}
	return row
}

func microsoftLocale(body, r *j.Object) {
	setText(body, "region", toMicrosoftRegion(r))
	setText(body, "language", toMicrosoftLanguage(r))
}

func (m *microsoft) Search(ctx context.Context, r *j.Object) (*j.Object, error) {
	query, invalid := validateWebSearchQuery(stringField(r, "query"))
	if invalid != nil {
		return invalid, nil
	}
	limit := resultLimit(r)
	body := j.NewObject(j.M("query", toMicrosoftQuery(r, query)), j.M("count", j.Float(limit)), j.M("contentFormat", "passage"))
	microsoftLocale(body, r)
	setText(body, "location", toMicrosoftLocation(r))
	filter, err := ResolveWebSearchDateFilter(r)
	if err != nil {
		return nil, err
	}
	setText(body, "freshness", toMicrosoftFreshness(filter))
	const fallback = "Microsoft Web IQ search failed."
	res, err := m.postMicrosoftJSON(ctx, microsoftSearchURL, body)
	if err != nil {
		return caught(err, fallback), nil
	}
	if !statusOK(res.Status) {
		return searchFailure(res, "Microsoft Web IQ"), nil
	}
	payload, err := readJSON(res)
	if err != nil {
		return caught(err, fallback), nil
	}
	rows, ok := payload.Array("webResults")
	if !ok {
		return unexpectedShape("Microsoft Web IQ"), nil
	}
	return normalizedResults("results", rows, limit, normalizeMicrosoftResult), nil
}

func (m *microsoft) SearchImages(ctx context.Context, r *j.Object) (*j.Object, error) {
	query, invalid := validateWebSearchQuery(stringField(r, "query"))
	if invalid != nil {
		return invalid, nil
	}
	limit := min(resultLimit(r), microsoftImageMaxResults)
	body := j.NewObject(j.M("query", query), j.M("maxResults", j.Float(limit)))
	microsoftLocale(body, r)
	const fallback = "Microsoft Web IQ image search failed."
	res, err := m.postMicrosoftJSON(ctx, microsoftImageSearchURL, body)
	if err != nil {
		return caught(err, fallback), nil
	}
	if !statusOK(res.Status) {
		return httpFailure(res, fmt.Sprintf("Microsoft Web IQ image search failed (HTTP %d).", res.Status), fallback), nil
	}
	payload, err := readJSON(res)
	if err != nil {
		return caught(err, fallback), nil
	}
	rows, ok := payload.Array("imageResults")
	if !ok {
		return unexpectedShape("Microsoft Web IQ image search"), nil
	}
	return normalizedResults("images", rows, limit, normalizeImageResult), nil
}

func (m *microsoft) browseOneURL(ctx context.Context, url string, size float64, liveCrawl string) (pageOutcome, error) {
	maxLength := min(microsoftBrowseMaxLength, max(microsoftBrowseDefaultMaxLength, size))
	body := j.NewObject(j.M("url", url), j.M("maxLength", j.Float(maxLength)), j.M("liveCrawl", liveCrawl), j.M("contentFormat", "markdown"))
	if liveCrawl != "none" {
		body.Set("renderDynamicPages", true)
	}
	res, err := m.postMicrosoftJSON(ctx, microsoftBrowseURL, body)
	if err != nil {
		return pageOutcome{}, err
	}
	if res.Status == 202 {
		return pageOutcome{status: 202, message: "live crawl pending"}, nil
	}
	if !statusOK(res.Status) {
		return failedPage(res)
	}
	payload, err := readJSON(res)
	if err != nil {
		return pageOutcome{}, err
	}
	if _, ok := payload.String("url"); !ok {
		return pageOutcome{status: res.Status, message: "Microsoft Web IQ browse returned an unexpected payload."}, nil
	}
	return pageOutcome{status: res.Status, page: payload}, nil
}

func (m *microsoft) FetchPage(ctx context.Context, r *j.Object) (*j.Object, error) {
	return fetchPages(ctx, r, true, func(ctx context.Context, url string, size float64) (pageOutcome, error) {
		return m.browseOneURL(ctx, url, size, "fallback")
	})
}

func (m *microsoft) FetchIndexedPage(ctx context.Context, r *j.Object) (*j.Object, error) {
	return fetchPages(ctx, r, true, func(ctx context.Context, url string, size float64) (pageOutcome, error) {
		return m.browseOneURL(ctx, url, size, "none")
	})
}
