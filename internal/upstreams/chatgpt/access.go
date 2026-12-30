package chatgpt

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const refreshSkewMS = 300000

type AccountRef struct {
	Repo       *core.RuntimeRepo
	UpstreamID string
	AccountID  any
}

func (a AccountRef) missing() string {
	return fmt.Sprintf("ChatGPT account %s not found in upstream %s", common.StringOf(a.AccountID), a.UpstreamID)
}

func (a AccountRef) noCredential() error {
	return j.TypeErrorf("ChatGPT upstream %s state has no credential for account %s", a.UpstreamID, common.StringOf(a.AccountID))
}

func (a AccountRef) load(ctx context.Context, required bool) (*j.Object, error) {
	row, err := a.Repo.Upstreams.GetByID(ctx, a.UpstreamID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		if required {
			return nil, fmt.Errorf("ChatGPT upstream %s not found", a.UpstreamID)
		}
		return nil, nil
	}
	state, err := shared.ReadState(row.State)
	if err != nil {
		return nil, err
	}
	if shared.FindAccountIndex(state, a.AccountID) < 0 {
		if required {
			return nil, errors.New(a.missing())
		}
		return nil, nil
	}
	return shared.Account(state), nil
}

func (a AccountRef) mutate(ctx context.Context, missing error, patch func(*j.Object) *j.Object) error {
	return a.saveAccount(ctx, func(account *j.Object) (*j.Object, error) {
		if account == nil {
			return nil, missing
		}
		return patch(account), nil
	})
}

func (a AccountRef) saveAccount(ctx context.Context, patch func(*j.Object) (*j.Object, error)) error {
	return a.Repo.Upstreams.SaveState(ctx, a.UpstreamID, func(raw any, _ int64) (any, error) {
		state, err := shared.ReadState(raw)
		if err != nil {
			return nil, err
		}
		var account *j.Object
		if shared.FindAccountIndex(state, a.AccountID) >= 0 {
			account = shared.Account(state)
		}
		change, err := patch(account)
		if err != nil || change == nil {
			return raw, err
		}
		return shared.ReplaceAccount(state, 0, change), nil
	})
}

func (a AccountRef) update(ctx context.Context, patch *j.Object, strict bool) error {
	patch.Set("state_updated_at", Stamp())
	var missing error
	if strict {
		missing = a.noCredential()
	}
	return a.mutate(context.WithoutCancel(ctx), missing, func(*j.Object) *j.Object { return patch })
}

func (a AccountRef) PersistRotation(ctx context.Context, token string, strict bool) error {
	return a.update(ctx, j.NewObject(j.M("refresh_token", token)), strict)
}

func (a AccountRef) PersistTerminalState(ctx context.Context, state, msg string, strict bool) error {
	return a.update(ctx, j.NewObject(j.M("state", state), j.M("state_message", msg), j.M("accessToken", nil)), strict)
}

func (a AccountRef) PersistRefreshFailure(ctx context.Context, msg string) error {
	return a.PersistTerminalState(ctx, "refresh_failed", msg, false)
}

func AccessTokenUsable(entry *j.Object, renewable bool) bool {
	if entry == nil {
		return false
	}
	if entry.Field("expiresAt") == nil {
		return !renewable
	}
	cutoff := time.Now().UnixMilli()
	if renewable {
		cutoff += refreshSkewMS
	}
	expiry, _ := j.ReadFinite(entry.Field("expiresAt"))
	return expiry > float64(cutoff)
}

func PlanObservation(entry *j.Object) *j.Object {
	if !entry.Has("planType") {
		return nil
	}
	return j.NewObject(j.M("planType", entry.Field("planType")), j.M("observedAt", first(entry.Field("planObservedAt"), entry.Field("refreshedAt"))))
}

func observationTime(o *j.Object) float64 {
	if t, ok := s.ParseDate(text(o, "observedAt")); ok {
		return float64(t.UnixMilli())
	}
	return math.Inf(-1)
}

func latestPlan(observations ...*j.Object) *j.Object {
	var best *j.Object
	for _, o := range observations {
		if o != nil && (best == nil || observationTime(o) > observationTime(best)) {
			best = o
		}
	}
	return best
}

func mergeToken(incoming, current, fallback *j.Object) *j.Object {
	entry := incoming
	if t, ok := s.ParseDate(text(current, "refreshedAt")); ok {
		if newTime, valid := s.ParseDate(text(incoming, "refreshedAt")); !valid || !newTime.After(t) {
			entry = current
		}
	}
	return withPlan(entry, latestPlan(PlanObservation(incoming), PlanObservation(current), fallback))
}

func mergeRetryPlan(entry, plan *j.Object) *j.Object {
	if entry.Has("planType") {
		return entry
	}
	return withPlan(entry, plan)
}

func withPlan(entry, plan *j.Object) *j.Object {
	if plan == nil {
		return entry
	}
	out := entry.ShallowCopy()
	out.Delete("planType")
	out.Delete("planObservedAt")
	out.Set("planType", plan.Field("planType"))
	observedAt := plan.Field("observedAt")
	if observedAt == nil || observedAt == j.Undefined {
		observedAt = entry.Field("refreshedAt")
	}
	out.Set("planObservedAt", observedAt)
	return out
}

var logMessage = func(level string, args ...any) {
	out := os.Stdout
	if level == "warn" {
		out = os.Stderr
	}
	fmt.Fprintln(out, j.ToWellFormed(fmt.Sprint(args...)))
}

func (a AccountRef) persistToken(ctx context.Context, entry, fallback *j.Object) (*j.Object, error) {
	const where = "ensureChatGPTAccessToken: "
	result := entry
	var missing bool
	err := a.saveAccount(context.WithoutCancel(ctx), func(account *j.Object) (*j.Object, error) {
		missing = account == nil
		if missing {
			return nil, nil
		}
		current := object(account, "accessToken")
		result = mergeToken(entry, current, fallback)
		if current != nil && common.JSONText(result) == common.JSONText(current) {
			return nil, nil
		}
		return j.NewObject(j.M("accessToken", result)), nil
	})
	var gone *s.UpstreamGoneError
	switch {
	case err == nil && missing:
		logMessage("warn", where+a.missing())
		return result, nil
	case errors.As(err, &gone):
		logMessage("warn", where+"ChatGPT upstream "+a.UpstreamID+" disappeared mid-request")
		return result, nil
	}
	return result, err
}

func (a AccountRef) Invalidate(ctx context.Context, expected string) (*j.Object, error) {
	var retained *j.Object
	err := a.mutate(context.WithoutCancel(ctx), errors.New("invalidateChatGPTAccessToken: "+a.missing()), func(account *j.Object) *j.Object {
		retained = object(account, "accessToken")
		if retained == nil || text(retained, "token") != expected {
			return nil
		}
		retained = nil
		return j.NewObject(j.M("accessToken", nil))
	})
	return retained, err
}

type AccessOnlyCredentialError struct{ message string }

func (e *AccessOnlyCredentialError) ErrorName() string { return "ChatGPTAccessOnlyCredentialError" }
func (e *AccessOnlyCredentialError) Error() string     { return e.message }

func accessOnlyError(entry *j.Object, force bool) *AccessOnlyCredentialError {
	reason := "access-only credential has no usable access token"
	if force {
		reason = "access-only credentials cannot be refreshed"
	} else if expiry, ok := j.ReadFinite(entry.Field("expiresAt")); ok && expiry <= float64(time.Now().UnixMilli()) {
		reason = "access token has expired and cannot be refreshed"
	}
	return &AccessOnlyCredentialError{"ChatGPT " + reason + "; re-import the credential"}
}

type AccessOptions struct {
	Fetcher               httpx.Fetcher
	InitialAccount        *j.Object
	Force, StrictRotation bool
	Detach                core.DetachFunc
	Timeout               *time.Duration
	RetryPlan             *j.Object
}

func MintAccessToken(ctx context.Context, refresh string, f httpx.Fetcher, persist func(string) error) (*j.Object, error) {
	tokens, err := RefreshAccessToken(ctx, f, refresh)
	if err != nil {
		return nil, err
	}
	if err := persist(text(tokens, "refresh_token")); err != nil {
		return nil, err
	}
	var plan any
	if id, ok := tokens.String("id_token"); ok {
		plan, err = ParseIDTokenPlanType(id)
		if err != nil {
			return nil, err
		}
	}
	seconds, _ := j.ReadFinite(tokens.Field("expires_in"))
	return tokenEntry(tokens.Field("access_token"), j.Float(TokenExpiresAt(seconds)), plan, Stamp()), nil
}

type oauthState = core.OAuthAccountState[*j.Object, *j.Object]
type oauthToken = core.OAuthAccessToken[*j.Object]

func toOAuthState(account *j.Object) oauthState {
	state := oauthState{Account: account, Active: account.Field("state") == "active"}
	if token, ok := account.String("refresh_token"); ok {
		state.RefreshToken = &token
	}
	if entry, ok := account.Object("accessToken"); ok {
		state.AccessToken = &entry
		state.AccessTokenUsable = AccessTokenUsable(entry, state.RefreshToken != nil)
	}
	return state
}

func (a AccountRef) resolve(ctx context.Context, opt AccessOptions) (oauthToken, error) {
	initial := opt.InitialAccount
	source := core.OAuthTokenSource[*j.Object, *j.Object, *j.Object]{
		Key: common.JSONText(j.NewArray(Kind, a.UpstreamID, a.AccountID)), Force: opt.Force, Detach: opt.Detach,
		Load: func(ctx context.Context) (oauthState, error) {
			account := initial
			initial = nil
			if account == nil {
				var err error
				// A timed-out refresh can still recover a concurrent rotation.
				account, err = a.load(context.WithoutCancel(ctx), true)
				if err != nil {
					return oauthState{}, err
				}
			}
			return toOAuthState(account), nil
		},
		LoadForRecovery: func(ctx context.Context) (*oauthState, error) {
			account, err := a.load(context.WithoutCancel(ctx), false)
			if err != nil || account == nil {
				return nil, err
			}
			state := toOAuthState(account)
			return &state, nil
		},
		OnUnrefreshable: func(_ context.Context, state oauthState, force bool) (oauthToken, error) {
			return oauthToken{}, accessOnlyError(object(state.Account, "accessToken"), force)
		},
		Mint: func(ctx context.Context, token string, _ oauthState) (*j.Object, error) {
			entry, err := MintAccessToken(ctx, token, opt.Fetcher, func(next string) error { return a.PersistRotation(ctx, next, opt.StrictRotation) })
			if err != nil {
				return nil, err
			}
			return mergeRetryPlan(entry, opt.RetryPlan), nil
		},
		Persist: func(ctx context.Context, entry *j.Object, state oauthState) (*j.Object, error) {
			return a.persistToken(ctx, entry, PlanObservation(object(state.Account, "accessToken")))
		},
		IsRefreshRaceError: func(err error) bool {
			var terminal *OAuthSessionTerminatedError
			return errors.As(err, &terminal) && terminal.Code == "invalid_grant"
		},
		OnRefreshRaceRecovered: func(oauthState) {
			logMessage("info", fmt.Sprintf("ChatGPT refresh-race recovered for upstream %s account %s: sibling rotated, using their access token", a.UpstreamID, common.StringOf(a.AccountID)))
		},
	}
	if opt.Timeout != nil {
		source.Timeout = *opt.Timeout
		source.TimeoutSet = true
	}
	return core.ResolveOAuthAccessToken(ctx, source)
}

func (a AccountRef) EnsureAccessToken(ctx context.Context, opt AccessOptions) (*j.Object, error) {
	result, err := a.resolve(ctx, opt)
	return result.Entry, err
}

type AccessLease struct {
	oauthToken
	AuthorizationHeader       p.Secret[string]
	InvalidateAndCheckSibling func(context.Context) (*j.Object, error)
}

func (a AccountRef) AcquireLease(ctx context.Context, opt AccessOptions) (AccessLease, error) {
	result, err := a.resolve(ctx, opt)
	if err != nil {
		return AccessLease{}, err
	}
	token := text(result.Entry, "token")
	return AccessLease{result, p.NewSecret("Bearer " + token), func(ctx context.Context) (*j.Object, error) {
		other, err := a.Invalidate(ctx, token)
		if err != nil || !AccessTokenUsable(other, true) {
			return nil, err
		}
		return other, nil
	}}, nil
}

func (a AccountRef) serviceToken(ctx context.Context, f httpx.Fetcher, strict bool) (*j.Object, error) {
	entry, err := a.EnsureAccessToken(ctx, AccessOptions{Fetcher: f, StrictRotation: strict})
	var terminal *OAuthSessionTerminatedError
	if errors.As(err, &terminal) {
		if saveErr := a.PersistTerminalState(ctx, "refresh_failed", terminal.UpstreamMessage, true); saveErr != nil {
			return nil, saveErr
		}
	}
	return entry, err
}
