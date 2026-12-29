package claudecode

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var directClient = httpx.NewClient(httpx.ClientOptions{})

func bearerHeaders(token string) []httpx.HeaderLine {
	return []httpx.HeaderLine{{Name: "authorization", Value: "Bearer " + token}, {Name: "accept", Value: "application/json"}}
}

func deriveDegradedAccountUUID(token string) string {
	digest := sha256.Sum256([]byte(j.ToWellFormed(token)))
	return fmt.Sprintf("%x-%x-%x-%x-%x", digest[:4], digest[4:6], digest[6:8], digest[8:10], digest[10:16])
}

func deriveSubscriptionType(orgType any) any {
	if orgType == nil {
		return nil
	}
	if plan, ok := strings.CutPrefix(orgType.(string), "claude_"); ok && knownSubscription(plan) {
		return plan
	}
	LogWarn("claude_code_unknown_organization_type", j.NewObject(j.M("organization_type", orgType)))
	return nil
}

func FetchIdentity(ctx context.Context, token string, f httpx.Fetcher) (*j.Object, error) {
	if f == nil {
		f = directClient.Fetch
	}
	r, err := f(ctx, ProfileURL, httpx.FetchInit{Method: "GET", Headers: bearerHeaders(token)})
	if err != nil {
		return nil, err
	}
	_, raw, err := readResponse(r)
	if err != nil {
		return nil, err
	}
	const prefix = "Claude Code /api/oauth/profile"
	var v any
	if raw != "" {
		v, err = zodx.ParseJSON(raw)
		if err != nil {
			return nil, j.WithCause(fmt.Errorf(prefix+" returned non-JSON body (%d)", r.Status), err)
		}
	}
	root, _ := v.(*j.Object)
	problem := object(root, "error")
	var email, uuid any
	if r.Status == 403 && problem.Field("type") == "permission_error" {
		uuid = deriveDegradedAccountUUID(token)
		LogWarn("claude_code_identity_degraded_fallback", j.NewObject(j.M("account_uuid", uuid), j.M("reason", "profile_403_missing_user_profile_scope")))
		root = nil
	} else {
		if r.Status < 200 || r.Status >= 300 {
			msg, ok := problem.String("message")
			if !ok {
				msg = snippet(raw)
			}
			return nil, fmt.Errorf(prefix+" returned %d: %s", r.Status, msg)
		}
		if _, array := v.(*j.Array); root == nil && !array {
			return nil, errors.New(prefix + " response is not an object")
		}
		account := object(root, "account")
		if _, array := root.Field("account").(*j.Array); account == nil && !array {
			return nil, errors.New(prefix + " response missing `account`")
		}
		uuid = optionalText(account, "uuid")
		if uuid == nil {
			return nil, errors.New(prefix + " response missing `account.uuid`")
		}
		email = optionalText(account, "email")
		if email == nil {
			return nil, errors.New(prefix + " response missing `account.email`")
		}
	}
	org := object(root, "organization")
	return j.NewObject(j.M("email", email), j.M("accountUuid", uuid), j.M("organizationUuid", optionalText(org, "uuid")),
		j.M("subscriptionType", deriveSubscriptionType(optionalText(org, "organization_type"))), j.M("rateLimitTier", optionalText(org, "rate_limit_tier"))), nil
}

func iso(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }
func accessEntry(token string, expires float64, now time.Time) *j.Object {
	return j.NewObject(j.M("token", token), j.M("expiresAt", j.Float(expires)), j.M("refreshedAt", iso(now)))
}

func buildImportResult(identity, entry *j.Object, kind string, refresh any) *j.Object {
	account := j.NewObject(j.M("accountUuid", identity.Field("accountUuid")), j.M("state", "active"), j.M("stateUpdatedAt", entry.Field("refreshedAt")),
		j.M("accessToken", entry), j.M("quotaSnapshot", nil), j.M("usageProbeSnapshot", nil), j.M("tokenKind", kind), j.M("refreshToken", refresh))
	return j.NewObject(j.M("config", j.NewObject(j.M("accounts", j.NewArray(identity)))), j.M("state", j.NewObject(j.M("accounts", j.NewArray(account)))))
}

func ImportFromCallback(ctx context.Context, f httpx.Fetcher, code, verifier, state, kind string) (*j.Object, error) {
	tokens, err := ExchangeAuthorizationCode(ctx, f, code, verifier, state, kind)
	if err != nil {
		return nil, err
	}
	var refresh any
	if kind == "oauth" {
		if !tokens.Has("refresh_token") {
			return nil, errors.New("Claude Code OAuth /token response missing refresh_token on full-scope exchange")
		}
		refresh = tokens.Field("refresh_token")
	}
	token := text(tokens, "access_token")
	identity, err := FetchIdentity(ctx, token, f)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	return buildImportResult(identity, accessEntry(token, float64(now.UnixMilli())+number(tokens, "expires_in")*1000, now), kind, refresh), nil
}

func pickNonEmptyString(o *j.Object, key string) (string, error) {
	value := text(o, key)
	if value == "" {
		return "", j.TypeErrorf("credentials.json.claudeAiOauth.%s must be a non-empty string", key)
	}
	return value, nil
}

func ImportFromCredentialsJSON(ctx context.Context, raw string, f httpx.Fetcher) (*j.Object, error) {
	v, err := zodx.ParseJSON(raw)
	if err != nil {
		return nil, j.WithCause(errors.New("credentials.json is not valid JSON"), err)
	}
	root, ok := v.(*j.Object)
	if !ok {
		return nil, j.TypeErrorf("credentials.json must be a JSON object")
	}
	o, ok := root.Object("claudeAiOauth")
	if !ok {
		return nil, j.TypeErrorf("credentials.json missing `claudeAiOauth` object")
	}
	token, err := pickNonEmptyString(o, "accessToken")
	if err != nil {
		return nil, err
	}
	refresh, err := pickNonEmptyString(o, "refreshToken")
	if err != nil {
		return nil, err
	}
	expires, ok := j.ReadFinite(o.Field("expiresAt"))
	if !ok {
		return nil, j.TypeErrorf("credentials.json.claudeAiOauth.expiresAt must be a finite number (unix ms)")
	}
	if expires < 1e12 {
		return nil, j.TypeErrorf("credentials.json.claudeAiOauth.expiresAt looks like seconds, expected milliseconds")
	}
	identity, err := FetchIdentity(ctx, token, f)
	if err != nil {
		return nil, err
	}
	if plan := o.Field("subscriptionType"); knownSubscription(plan) {
		identity.Set("subscriptionType", plan)
	}
	if tier := optionalText(o, "rateLimitTier"); tier != nil {
		identity.Set("rateLimitTier", tier)
	}
	return buildImportResult(identity, accessEntry(token, expires, time.Now()), "oauth", refresh), nil
}
