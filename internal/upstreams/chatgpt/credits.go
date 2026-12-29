package chatgpt

import (
	"context"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type ResetRequestError struct {
	Operation    string
	Status       int
	ResponseBody string
}

func (e *ResetRequestError) ErrorName() string { return "ChatGPTRateLimitResetRequestError" }

func (e *ResetRequestError) Error() string {
	head, _ := j.CutUTF16(e.ResponseBody, 200)
	return fmt.Sprintf("ChatGPT reset-credit %s failed: %d %s", e.Operation, e.Status, head)
}

func requiredString(v any, path string) (any, error) {
	str, _ := v.(string)
	if j.Trim(str) == "" {
		return nil, j.TypeErrorf("%s must be a non-empty string", path)
	}
	return str, nil
}

func nullableString(v any, path string) (any, error) {
	if first(v) == nil {
		return nil, nil
	}
	if _, ok := v.(string); !ok {
		return nil, j.TypeErrorf("%s must be a string or null", path)
	}
	return v, nil
}

func instantString(v any, path string, optional bool) (any, error) {
	read, suffix := requiredString, ""
	if optional {
		read, suffix = nullableString, " or null"
	}
	str, err := read(v, path)
	if err != nil || str == nil {
		return nil, err
	}
	if _, valid := s.ParseDate(str.(string)); !valid {
		return nil, j.TypeErrorf("%s must be a valid date-time string%s", path, suffix)
	}
	return str, nil
}

func ParseResetCredits(v any) (*j.Object, error) {
	const path = "ChatGPT reset-credit response"
	o, ok := v.(*j.Object)
	if !ok {
		return nil, j.TypeErrorf("%s must be an object", path)
	}
	n, ok := j.ReadSafeInteger(o.Field("available_count"))
	if !ok || n < 0 {
		return nil, j.TypeErrorf("%s.available_count must be a non-negative integer", path)
	}
	list, ok := o.Array("credits")
	if !ok {
		return nil, j.TypeErrorf("%s.credits must be an array", path)
	}
	result := j.NewArray()
	for i, v := range list.All() {
		where := fmt.Sprintf("%s.credits[%d]", path, i)
		item, ok := v.(*j.Object)
		if !ok {
			return nil, j.TypeErrorf("%s must be an object", where)
		}
		credit := j.NewObject()
		for _, k := range []string{"id", "reset_type", "status", "granted_at", "expires_at", "title", "description"} {
			val, label := item.Field(k), where+"."+k
			var err error
			switch k {
			case "granted_at", "expires_at":
				val, err = instantString(val, label, k == "expires_at")
			case "title", "description":
				val, err = nullableString(val, label)
			default:
				val, err = requiredString(val, label)
			}
			if err != nil {
				return nil, err
			}
			credit.Set(k, val)
		}
		result.Append(credit)
	}
	return j.NewObject(j.M("available_count", j.Int(n)), j.M("credits", result)), nil
}

func ParseResetOutcome(v any) (*j.Object, error) {
	const where = "ChatGPT reset-credit consume response"
	o, ok := v.(*j.Object)
	if !ok {
		return nil, j.TypeErrorf("%s must be an object", where)
	}
	code, err := requiredString(o.Field("code"), where+".code")
	if err != nil {
		return nil, err
	}
	return j.NewObject(j.M("code", code)), nil
}

func headersFor(token string, id any) []httpx.HeaderLine {
	h := []httpx.HeaderLine{{Name: "authorization", Value: "Bearer " + token}}
	if id != nil {
		h = append(h, httpx.HeaderLine{Name: "chatgpt-account-id", Value: id.(string)})
	}
	return append(h,
		httpx.HeaderLine{Name: "user-agent", Value: UserAgent},
		httpx.HeaderLine{Name: "accept", Value: "application/json"},
	)
}

func jsonFrom(resp *httpx.Response, op string) (any, error) {
	b, err := readBytes(resp)
	if err != nil {
		return nil, err
	}
	raw := decodeText(b)
	if resp.Status < 200 || resp.Status >= 300 {
		return nil, &ResetRequestError{op, resp.Status, raw}
	}
	v, err := zodx.ParseJSON(raw)
	if err != nil {
		return nil, j.WithCause(fmt.Errorf("ChatGPT reset-credit %s returned malformed JSON", op), err)
	}
	return v, nil
}

type API struct {
	Fetcher     httpx.Fetcher
	AccessToken string
	AccountID   any
}

func (api API) FetchResetCredits(ctx context.Context) (*j.Object, error) {
	resp, err := api.Fetcher(ctx, BackendBase+ResetPath, httpx.FetchInit{Method: "GET", Headers: httpx.NewHeaders(headersFor(api.AccessToken, api.AccountID)).Lines()})
	if err != nil {
		return nil, err
	}
	v, err := jsonFrom(resp, "list")
	if err != nil {
		return nil, err
	}
	return ParseResetCredits(v)
}

func (api API) ConsumeResetCredit(ctx context.Context, creditID, idempotencyKey string) (*j.Object, error) {
	body := j.NewObject(j.M("redeem_request_id", idempotencyKey), j.M("credit_id", creditID))
	h := httpx.NewHeaders(headersFor(api.AccessToken, api.AccountID))
	h.Set("content-type", "application/json")
	resp, err := api.Fetcher(ctx, BackendBase+ConsumePath, httpx.FetchInit{Method: "POST", Headers: h.Lines(), Body: httpx.TextBody(common.JSONText(body))})
	if err != nil {
		return nil, err
	}
	v, err := jsonFrom(resp, "consume")
	if err != nil {
		return nil, err
	}
	return ParseResetOutcome(v)
}
