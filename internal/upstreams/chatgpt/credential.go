package chatgpt

import (
	"errors"
	"fmt"
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const authClaim = "https://api.openai.com/auth"

func decodeSegment(segment string) (string, error) {
	b, ok := j.DecodeCanonicalBase64URL(segment)
	if !ok {
		return "", j.TypeErrorf("Invalid canonical Base64URL JWT segment")
	}
	return decodeText(b), nil
}

func decodeJWTPayload(token, label string) (*j.Object, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("%s must have 3 segments, got %d", label, len(parts))
	}
	raw, err := decodeSegment(parts[1])
	var v any
	if err == nil {
		v, err = zodx.ParseJSON(raw)
	}
	if err != nil {
		return nil, j.WithCause(fmt.Errorf("%s payload is not base64url-encoded JSON", label), err)
	}
	o, ok := v.(*j.Object)
	if !ok {
		return nil, fmt.Errorf("%s payload is not an object", label)
	}
	return o, nil
}

func pickString(o *j.Object, k string) any {
	if s := text(o, k); s != "" {
		return s
	}
	return nil
}

func pickExpiry(o *j.Object) any {
	if n, ok := j.ReadFinite(o.Field("exp")); ok && n > 0 {
		return j.Float(n * 1000)
	}
	return nil
}

func ParseTokenClaims(token, label string) (*j.Object, error) {
	o, err := decodeJWTPayload(token, label)
	if err != nil {
		return nil, err
	}
	auth := object(o, authClaim)
	email := first(pickString(object(o, "https://api.openai.com/profile"), "email"), pickString(o, "email"))
	return j.NewObject(
		j.M("email", email),
		j.M("chatgptAccountId", pickString(auth, "chatgpt_account_id")),
		j.M("chatgptUserId", pickString(auth, "chatgpt_user_id")),
		j.M("planType", pickString(auth, "chatgpt_plan_type")),
		j.M("expiresAt", pickExpiry(o)),
	), nil
}

func TryParseAccessTokenClaims(token string) *j.Object {
	o, _ := ParseTokenClaims(token, "access_token")
	return o
}

func ParseIDTokenPlanType(token string) (any, error) {
	o, err := decodeJWTPayload(token, "id_token")
	if err != nil {
		return nil, err
	}
	if !o.Has(authClaim) {
		return j.Undefined, nil
	}
	a, ok := o.Object(authClaim)
	if !ok {
		return nil, errors.New("id_token " + authClaim + " claim is not an object")
	}
	if !a.Has("chatgpt_plan_type") {
		return j.Undefined, nil
	}
	plan := text(a, "chatgpt_plan_type")
	if plan == "" {
		return nil, errors.New("id_token has malformed chatgpt_plan_type claim")
	}
	return plan, nil
}

func normalizeExpiry(v any) (any, error) {
	if v == nil || v == j.Undefined {
		return nil, nil
	}
	x, ok := j.ReadFinite(v)
	if !ok || j.IsRawNumber(v) || x < 0 {
		return nil, j.TypeErrorf("access token expiry must be a non-negative finite unix timestamp in milliseconds")
	}
	if x == 0 {
		return nil, nil
	}
	return v, nil
}

var emptyClaims = j.NewObject(j.M("email", nil), j.M("chatgptAccountId", nil), j.M("chatgptUserId", nil), j.M("planType", nil), j.M("expiresAt", nil))

func NormalizeCredential(in *j.Object) (*j.Object, error) {
	access, err := shared.RequireString(in.Field("accessToken"), "access token")
	if err != nil {
		return nil, err
	}
	fields := j.NewObject()
	for _, f := range [][2]string{{"refreshToken", "refresh token"}, {"idToken", "id token"}, {"chatgptAccountId", "ChatGPT account ID"}, {"email", "email"}, {"chatgptUserId", "ChatGPT user ID"}, {"planType", "plan type"}} {
		val, err := shared.OptionalString(in.Field(f[0]), f[1])
		if err != nil {
			return nil, err
		}
		fields.Set(f[0], val)
	}
	expiry, err := normalizeExpiry(in.Field("expiresAt"))
	if err != nil {
		return nil, err
	}
	id := emptyClaims
	if token, ok := fields.String("idToken"); ok {
		id, err = ParseTokenClaims(token, "id_token")
		if err != nil {
			return nil, err
		}
	}
	claims := TryParseAccessTokenClaims(access)
	if claims == nil {
		claims = emptyClaims
	}
	const key = "chatgptAccountId"
	if fields.Field(key) == nil && id.Field(key) != nil && claims.Field(key) != nil && id.Field(key) != claims.Field(key) {
		return nil, errors.New("id_token and access_token identify different ChatGPT accounts; provide the intended account ID explicitly")
	}
	identity := j.NewObject()
	for _, k := range []string{key, "email", "chatgptUserId", "planType"} {
		identity.Set(k, first(fields.Field(k), id.Field(k), claims.Field(k)))
	}
	return j.NewObject(
		j.M("accessToken", access),
		j.M("refreshToken", fields.Field("refreshToken")),
		j.M("expiresAt", first(claims.Field("expiresAt"), expiry)),
		j.M("identity", identity),
	), nil
}
