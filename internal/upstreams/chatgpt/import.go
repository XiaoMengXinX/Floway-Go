package chatgpt

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/shared"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func Stamp() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

func tokenEntry(token, expires, plan any, stamp string) *j.Object {
	o := j.NewObject(j.M("token", token), j.M("expiresAt", expires), j.M("refreshedAt", stamp))
	if plan != nil && plan != j.Undefined {
		o.Set("planType", plan)
		o.Set("planObservedAt", stamp)
	}
	return o
}

func importResult(c *j.Object, err error) (*j.Object, error) {
	if err != nil {
		return nil, err
	}
	stamp := Stamp()
	meta := object(c, "identity")
	token := tokenEntry(c.Field("accessToken"), c.Field("expiresAt"), meta.Field("planType"), stamp)
	a := j.NewObject(
		j.M("chatgptAccountId", meta.Field("chatgptAccountId")),
		j.M("refresh_token", c.Field("refreshToken")),
		j.M("state", "active"),
		j.M("state_updated_at", stamp),
		j.M("openaiDeviceId", randomUUID()),
		j.M("accessToken", token),
		j.M("quotaSnapshot", nil),
	)
	return j.NewObject(j.M("config", j.NewObject(j.M("accounts", j.NewArray(meta)))), j.M("state", j.NewObject(j.M("accounts", j.NewArray(a))))), nil
}

func ImportManual(o *j.Object) (*j.Object, error) {
	expires, err := ParseSourceExpiry(o.Field("expires_at"), "manual expires_at")
	if err != nil {
		return nil, err
	}
	return importResult(NormalizeCredential(j.NewObject(
		j.M("accessToken", o.Field("access_token")),
		j.M("refreshToken", o.Field("refresh_token")),
		j.M("idToken", o.Field("id_token")),
		j.M("chatgptAccountId", o.Field("account_id")),
		j.M("email", o.Field("email")),
		j.M("planType", o.Field("plan_type")),
		j.M("expiresAt", expires),
	)))
}

func ImportCallback(ctx context.Context, f httpx.Fetcher, code, verifier string) (*j.Object, error) {
	o, err := ExchangeAuthorizationCode(ctx, f, code, verifier)
	if err != nil {
		return nil, err
	}
	expires, _ := j.ReadFinite(o.Field("expires_in"))
	return importResult(NormalizeCredential(j.NewObject(
		j.M("accessToken", o.Field("access_token")),
		j.M("refreshToken", o.Field("refresh_token")),
		j.M("idToken", o.Field("id_token")),
		j.M("expiresAt", j.Float(TokenExpiresAt(expires))),
	)))
}

func ParseSourceExpiry(v any, where string) (any, error) {
	return parseSourceExpiry(v, where, time.Local)
}

func parseSourceExpiry(v any, where string, local *time.Location) (any, error) {
	if v == nil || v == j.Undefined || v == "" || v == "0" {
		return nil, nil
	}
	if n, ok := j.ReadFinite(v); ok && !j.IsRawNumber(v) && n >= 0 {
		if n == 0 {
			return nil, nil
		}
		return j.Float(n * 1000), nil
	}
	if str, ok := v.(string); ok {
		if strings.Trim(str, "0123456789") == "" {
			n := zodx.ToNumber(str)
			if math.IsInf(n, 0) {
				return nil, j.TypeErrorf("%s must be a finite unix-seconds value", where)
			}
			return j.Float(n * 1000), nil
		}
		if stamp, ok := s.ParseDateIn(str, local); ok {
			return j.Int(stamp.UnixMilli()), nil
		}
	}
	return nil, j.TypeErrorf("%s must be a unix-seconds number or ISO 8601 string", where)
}

type source struct {
	name      any
	supported bool
	read      func() (*j.Object, error)
}

func parseJSONObject(raw string) (*j.Object, error) {
	v, err := zodx.ParseJSON(raw)
	if err != nil {
		return nil, j.WithCause(errors.New("ChatGPT credential JSON is not valid JSON"), err)
	}
	return shared.RequireObject(v, "ChatGPT credential JSON root")
}

func parseSources(raw string) ([]source, error) {
	o, err := parseJSONObject(raw)
	if err != nil {
		return nil, err
	}
	data := object(o, "data")
	n := 0
	for _, ok := range []bool{o.Has("tokens"), o.Has("credentials"), o.Has("accounts"), data.Has("accounts")} {
		if ok {
			n++
		}
	}
	if n > 1 {
		return nil, errors.New("ChatGPT credential JSON is ambiguous: multiple supported structures are present")
	}
	switch {
	case o.Has("tokens"):
		return []source{{nil, true, func() (*j.Object, error) { return normalizeAuthRoot(o) }}}, nil
	case o.Has("credentials"):
		return []source{accountSource(o, "ChatGPT JSON root")}, nil
	case o.Has("accounts"):
		return accountSources(o.Field("accounts"), "ChatGPT JSON accounts")
	case data.Has("accounts"):
		return accountSources(data.Field("accounts"), "ChatGPT JSON data.accounts")
	}
	return nil, j.TypeErrorf("ChatGPT credential JSON does not match a supported structure")
}

func accountSources(v any, path string) ([]source, error) {
	list, ok := v.(*j.Array)
	if !ok {
		return nil, j.TypeErrorf("%s must be an array", path)
	}
	out := make([]source, list.Len())
	for i, v := range list.All() {
		label := fmt.Sprintf("%s[%d]", path, i)
		o, err := shared.RequireObject(v, label)
		if err != nil {
			return nil, err
		}
		out[i] = accountSource(o, label)
	}
	return out, nil
}

func accountSource(o *j.Object, path string) source {
	return source{pickString(o, "name"), supportedAccount(o), func() (*j.Object, error) { return normalizeAccount(o, path) }}
}

func supportedAccount(o *j.Object) bool {
	return (!o.Has("platform") || cases.Lower(language.Und).String(text(o, "platform")) == "openai") && (!o.Has("type") || cases.Lower(language.Und).String(text(o, "type")) == "oauth")
}

func normalizeAuthRoot(o *j.Object) (*j.Object, error) {
	const path = "Codex auth JSON tokens"
	t, err := shared.RequireObject(o.Field("tokens"), path)
	if err != nil {
		return nil, err
	}
	return sourceCredential(t, path, first(t.Field("account_id"), o.Field("account_id")), "Codex auth JSON account_id", false)
}

func normalizeAccount(o *j.Object, path string) (*j.Object, error) {
	path += ".credentials"
	t, err := shared.RequireObject(o.Field("credentials"), path)
	if err != nil {
		return nil, err
	}
	return sourceCredential(t, path, first(t.Field("chatgpt_account_id"), t.Field("account_id")), path+".chatgpt_account_id", true)
}

func sourceCredential(t *j.Object, path string, account any, idPath string, extra bool) (*j.Object, error) {
	at, err := shared.RequireString(t.Field("access_token"), path+".access_token")
	if err != nil {
		return nil, err
	}
	input := j.NewObject(j.M("accessToken", at))
	for _, pair := range [][2]string{{"refresh_token", "refreshToken"}, {"id_token", "idToken"}, {"account_id", "chatgptAccountId"}, {"email", "email"}, {"chatgpt_user_id", "chatgptUserId"}, {"plan_type", "planType"}} {
		key, out := pair[0], pair[1]
		raw, where := t.Field(key), path+"."+key
		if key == "account_id" {
			raw, where = account, idPath
		}
		v, err := shared.OptionalString(raw, where)
		if err != nil {
			return nil, err
		}
		input.Set(out, v)
		if key == "account_id" && !extra {
			break
		}
	}
	exp, err := ParseSourceExpiry(t.Field("expires_at"), path+".expires_at")
	if err != nil {
		return nil, err
	}
	input.Set("expiresAt", exp)
	return NormalizeCredential(input)
}

func PreviewJSON(raw string) (*j.Array, error) {
	sources, err := parseSources(raw)
	if err != nil {
		return nil, err
	}
	out := j.NewArray()
	for i, src := range sources {
		if !src.supported {
			continue
		}
		c, err := src.read()
		issues := j.NewArray()
		if err != nil {
			issues.Append(err.Error())
		}
		candidate := j.NewObject(j.M("sourceIndex", j.Int(int64(i))), j.M("name", src.name))
		for _, key := range identityKeys {
			candidate.Set(key, first(object(c, "identity").Field(key)))
		}
		candidate.Set("renewable", first(c.Field("refreshToken")) != nil)
		candidate.Set("expiresAt", first(c.Field("expiresAt")))
		candidate.Set("issues", issues)
		out.Append(candidate)
	}
	return out, nil
}

func ImportJSON(raw string, index any) (*j.Object, error) {
	i, ok := j.ReadFinite(index)
	if !ok || i < 0 || i != math.Trunc(i) {
		return nil, j.TypeErrorf("ChatGPT JSON source index must be a non-negative integer")
	}
	sources, err := parseSources(raw)
	if err != nil {
		return nil, err
	}
	if i >= float64(len(sources)) {
		return nil, fmt.Errorf("ChatGPT JSON source index %s does not exist", j.FormatFloat(i))
	}
	src := sources[int(i)]
	if !src.supported {
		return nil, fmt.Errorf("ChatGPT JSON source index %d is not an OpenAI OAuth account", int(i))
	}
	return importResult(src.read())
}
