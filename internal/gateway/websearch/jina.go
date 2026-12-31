package websearch

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const (
	jinaSearchURL                = "https://s.jina.ai/"
	jinaReaderURL                = "https://r.jina.ai/"
	jinaSearchMaxTokensPerResult = 500
	jinaSearchMaxCount           = 20
)

var jinaWorldLanguages = strings.Fields(`
af ak sq am ar hy az eu be bem bn bh bs br bg km ca chr ny zh-cn zh-tw co hr cs da nl en eo et ee fo
tl fi fr fy gaa gl ka de el gn gu ht ha haw iw hi hu is ig id ia ga it ja jw kn kk rw rn kg ko kri
ku ckb ky lo la lv ln lt loz lg ach mk mg ms ml mt mi mr mfe mo mn sr-ME ne pcm nso no nn oc or om ps
fa pl pt pt-br pt-pt pa qu ro rm nyn ru gd sr sh st tn crs sn sd si sk sl so es es-419 su sw sv tg ta
tt te th ti to lua tum tr tk tw ug uk ur uz vi cy wo xh yi yo zu`)

func toJinaLanguage(tag string) string {
	if tag == "sr-me" {
		return "sr-ME"
	}
	if zh := chineseTag(tag); zh != "" {
		return zh
	}
	lang, _, _ := strings.Cut(tag, "-")
	if lang == "he" {
		return "iw"
	}
	if slices.Contains(jinaWorldLanguages, tag) {
		return tag
	}
	if slices.Contains(jinaWorldLanguages, lang) {
		return lang
	}
	return ""
}

func normalizeImageSearchResult(o *j.Object) *j.Object {
	return imageResult(stringField(o, "imageUrl"), stringField(o, "url"), stringField(o, "title"), "", stringField(o, "description"))
}

func normalizeSearchResult(o *j.Object) *j.Object {
	content := stringField(o, "content")
	if j.Trim(content) == "" {
		content = stringField(o, "description")
	}
	return normalizeResult(o, content, "publishedTime")
}

func parseEnvelope(payload *j.Object) *j.Object {
	code, ok := payload.Number("code")
	if !ok {
		return nil
	}
	o := j.NewObject(j.M("code", code))
	if status, ok := payload.Number("status"); ok {
		o.Set("status", status)
	}
	o.Set("data", payload.Field("data"))
	for _, key := range []string{"name", "message"} {
		if s, ok := payload.String(key); ok {
			o.Set(key, s)
		}
	}
	return o
}

func isAssertionEmptyResults(o *j.Object) bool {
	if stringField(o, "name") != "AssertionFailureError" {
		return false
	}
	message := strings.Map(func(c rune) rune {
		if c >= 'A' && c <= 'Z' {
			return c + 32
		}
		return c
	}, stringField(o, "message"))
	return strings.Contains(message, "no search results")
}

func buildSiteHeader(r *j.Object) string { return strings.Join(domains(r, "allowedDomains"), ", ") }

type jina struct{ provider }

func NewJina(key string, options BackendOptions) Backend { return &jina{provider{key, options}} }

func (b *jina) headers() []httpx.HeaderLine {
	return []httpx.HeaderLine{{Name: "authorization", Value: "Bearer " + b.key}, {Name: "accept", Value: "application/json"}}
}

func (b *jina) Search(ctx context.Context, r *j.Object) (*j.Object, error) {
	return b.runSearch(ctx, r, false), nil
}

func (b *jina) SearchImages(ctx context.Context, r *j.Object) (*j.Object, error) {
	return b.runSearch(ctx, r, true), nil
}

func (b *jina) runSearch(ctx context.Context, r *j.Object, images bool) *j.Object {
	query, invalid := validateWebSearchQuery(stringField(r, "query"))
	if invalid != nil {
		return invalid
	}
	limit := min(resultLimit(r), jinaSearchMaxCount)
	encoded := strings.NewReplacer("~", "%7E", "%2A", "*").Replace(url.QueryEscape(j.ToWellFormed(query)))
	target := jinaSearchURL + "?q=" + encoded + "&count=" + j.FormatFloat(limit)
	key, normalize := "results", normalizeSearchResult
	if images {
		target += "&type=images"
		key, normalize = "images", normalizeImageSearchResult
	}
	if gl := toMicrosoftRegion(r); gl != "" {
		target += "&gl=" + strings.ToLower(gl)
	}
	if hl := toJinaLanguage(languageTag(r)); hl != "" {
		target += "&hl=" + hl
	}
	headers := append(b.headers(), httpx.HeaderLine{Name: "x-max-tokens", Value: strconv.Itoa(jinaSearchMaxTokensPerResult)})
	if r.Field("indexOnly") == true {
		headers = append(headers, httpx.HeaderLine{Name: "x-respond-with", Value: "no-content"})
	}
	if site := buildSiteHeader(r); site != "" {
		headers = append(headers, httpx.HeaderLine{Name: "x-site", Value: site})
	}
	res, err := b.fetchWithRetry(ctx, target, httpx.FetchInit{Method: "GET", Headers: headers}, false)
	if err != nil {
		return caught(err, "Jina search failed.")
	}
	payload, _ := readJSON(res)
	env := parseEnvelope(payload)
	if !statusOK(res.Status) {
		if isAssertionEmptyResults(env) {
			return success(key, j.NewArray())
		}
		return failure(HTTPStatusToErrorCode(res.Status), stringOr(env, "message", fmt.Sprintf("Jina search failed (HTTP %d).", res.Status)))
	}
	data, ok := env.Array("data")
	if !ok {
		return unexpectedShape("Jina search")
	}
	return normalizedResults(key, data, limit, normalize)
}

func extractReaderPage(env *j.Object, url string) *j.Object {
	code, _ := env.Number("code")
	data, ok := env.Object("data")
	if code.Float64() != 200 || !ok {
		return nil
	}
	page := j.NewObject(j.M("url", stringOr(data, "url", url)), j.M("content", stringField(data, "content")))
	setText(page, "title", stringField(data, "title"))
	return page
}

func (b *jina) readOneURL(ctx context.Context, url string) (pageOutcome, error) {
	headers := append(b.headers(), httpx.HeaderLine{Name: "content-type", Value: "application/json"})
	res, err := b.post(ctx, jinaReaderURL, headers, j.NewObject(j.M("url", url)), true)
	if err != nil {
		return pageOutcome{}, err
	}
	if !statusOK(res.Status) {
		return failedPage(res)
	}
	payload, err := readJSON(res)
	if err != nil {
		return pageOutcome{}, err
	}
	env := parseEnvelope(payload)
	if env == nil {
		return pageOutcome{status: res.Status, message: "Jina reader returned an unexpected payload shape."}, nil
	}
	page := extractReaderPage(env, url)
	if page == nil {
		return pageOutcome{status: res.Status, message: stringOr(env, "message", "Jina reader returned no content.")}, nil
	}
	return pageOutcome{status: res.Status, page: page}, nil
}

func (b *jina) FetchPage(ctx context.Context, r *j.Object) (*j.Object, error) {
	return fetchPages(ctx, r, false, func(ctx context.Context, url string, _ float64) (pageOutcome, error) { return b.readOneURL(ctx, url) })
}
