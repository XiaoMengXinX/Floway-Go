package claudecode

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const refreshSkewMS = 300000

type TokenRequest struct {
	UpstreamID     string
	Repo           *core.RuntimeRepo
	Fetcher        httpx.Fetcher
	Force          bool
	Detach         core.DetachFunc
	Timeout        *time.Duration
	InitialAccount *j.Object
}

type TokenLease struct {
	Entry               *j.Object
	TokenKind           string
	FreshlyMinted       bool
	AuthorizationHeader p.Secret[string]
	Invalidate          func(context.Context) error
}

type accessToken struct {
	entry *j.Object
	kind  string
}
type accountState = core.OAuthAccountState[*j.Object, accessToken]
type resolvedToken = core.OAuthAccessToken[accessToken]

func isAccessTokenFresh(entry *j.Object) bool {
	return number(entry, "expiresAt") > float64(time.Now().UnixMilli())+refreshSkewMS
}

func toOAuthAccountState(a *j.Object) accountState {
	state := accountState{Account: a, Active: a.Field("state") == "active"}
	kind := text(a, "tokenKind")
	if kind == "oauth" {
		token := text(a, "refreshToken")
		state.RefreshToken = &token
	}
	if entry, ok := a.Object("accessToken"); ok {
		state.AccessToken = &accessToken{entry, kind}
		state.AccessTokenUsable = isAccessTokenFresh(entry)
	}
	return state
}

func loadAccount(ctx context.Context, repo *core.RuntimeRepo, id string) (*j.Object, error) {
	row, err := repo.Upstreams.GetByID(ctx, id)
	if err != nil || row == nil {
		return nil, err
	}
	state, err := shared.ReadUpstreamState(row.State)
	if err != nil {
		return nil, err
	}
	return shared.Account(state), nil
}

func saveAccount(ctx context.Context, repo *core.RuntimeRepo, id string, patch func(*j.Object) *j.Object) error {
	return repo.Upstreams.SaveState(ctx, id, func(raw any, _ int64) (any, error) {
		state, err := shared.ReadUpstreamState(raw)
		if err != nil {
			return nil, err
		}
		a := shared.Account(state)
		next := patch(a)
		if next == a {
			return state, nil
		}
		return shared.ReplaceSoleAccount(state, func(*j.Object) *j.Object { return next }), nil
	})
}

func failedAccount(a *j.Object, message, at string) *j.Object {
	next := a.ShallowCopy()
	next.Set("state", "refresh_failed")
	next.Set("stateMessage", message)
	next.Set("stateUpdatedAt", at)
	next.Set("accessToken", nil)
	return next
}

func logStateFlip(id string, previous *j.Object, reason string, code j.Member, message string) {
	LogWarn("claude_code_account_state_flip", j.NewObject(j.M("upstream_id", id), j.M("account_uuid", previous.Field("accountUuid")),
		j.M("from_state", previous.Field("state")), j.M("to_state", "refresh_failed"), j.M("reason", reason), code, j.M("message", message)))
}

func (r TokenRequest) persistTerminalState(ctx context.Context, previous *j.Object, reason, message string, code any) error {
	at := iso(time.Now())
	err := saveAccount(context.WithoutCancel(ctx), r.Repo, r.UpstreamID, func(a *j.Object) *j.Object { return failedAccount(a, message, at) })
	if err != nil {
		return err
	}
	logStateFlip(r.UpstreamID, previous, reason, j.M("oauth_code", code), message)
	return nil
}

func (r TokenRequest) persist(ctx context.Context, minted *j.Object, state accountState) (accessToken, error) {
	now := time.Now()
	entry := accessEntry(text(minted, "access_token"), float64(now.UnixMilli())+number(minted, "expires_in")*1000, now)
	err := saveAccount(context.WithoutCancel(ctx), r.Repo, r.UpstreamID, func(a *j.Object) *j.Object {
		if a.Field("tokenKind") == "setup-token" {
			// A concurrent import still produces a write, preserving the new credentials.
			return a.ShallowCopy()
		}
		next := a.ShallowCopy()
		next.Set("refreshToken", minted.Field("refresh_token"))
		next.Set("accessToken", entry)
		return next
	})
	if err != nil {
		return accessToken{}, err
	}
	LogInfo("claude_code_refresh_token_rotated", j.NewObject(j.M("upstream_id", r.UpstreamID), j.M("account_uuid", state.Account.Field("accountUuid")),
		j.M("expires_in_seconds", minted.Field("expires_in")), j.M("refreshed_at", entry.Field("refreshedAt"))))
	return accessToken{entry, "oauth"}, nil
}

func (r TokenRequest) unrefreshable(ctx context.Context, state accountState, _ bool) (resolvedToken, error) {
	if state.AccessTokenUsable {
		return resolvedToken{Entry: *state.AccessToken}, nil
	}
	const reason = "setup_token_expired"
	const message = "Setup token expired or absent; re-import to recover"
	if err := r.persistTerminalState(ctx, state.Account, reason, message, nil); err != nil {
		return resolvedToken{}, err
	}
	return resolvedToken{}, NewOAuthSessionTerminatedError(reason, message)
}

func AcquireAccessTokenLease(ctx context.Context, r TokenRequest) (TokenLease, error) {
	id := r.UpstreamID
	initial := r.InitialAccount
	source := core.OAuthTokenSource[*j.Object, accessToken, *j.Object]{
		Key: common.JSONText(j.NewArray(Kind, id)), Force: r.Force, Detach: r.Detach,
		Load: func(ctx context.Context) (accountState, error) {
			a := initial
			initial = nil
			if a == nil {
				var err error
				a, err = loadAccount(ctx, r.Repo, id)
				if err != nil {
					return accountState{}, err
				}
				if a == nil {
					return accountState{}, fmt.Errorf("Claude Code upstream %s not found", id)
				}
			}
			if a.Field("state") != "active" {
				return accountState{}, NewOAuthSessionTerminatedError(text(a, "state"), text(a, "stateMessage"))
			}
			return toOAuthAccountState(a), nil
		},
		LoadForRecovery: func(ctx context.Context) (*accountState, error) {
			a, err := loadAccount(context.WithoutCancel(ctx), r.Repo, id)
			if err != nil || a.Field("state") != "active" || a.Field("tokenKind") == "setup-token" {
				return nil, err
			}
			state := toOAuthAccountState(a)
			return &state, nil
		},
		Mint: func(ctx context.Context, refresh string, _ accountState) (*j.Object, error) {
			tokens, err := RefreshAccessToken(ctx, r.Fetcher, refresh)
			if err == nil && !tokens.Has("refresh_token") {
				return nil, errors.New("Claude Code refresh response missing refresh_token")
			}
			return tokens, err
		},
		Persist: r.persist, OnUnrefreshable: r.unrefreshable,
		IsRefreshRaceError: func(err error) bool {
			var e *OAuthSessionTerminatedError
			return errors.As(err, &e) && e.Code == "invalid_grant"
		},
		OnRefreshRaceRecovered: func(state accountState) {
			prefix, _ := j.CutUTF16(*state.RefreshToken, 6)
			LogInfo("claude_code_refresh_race_recovered", j.NewObject(j.M("upstream_id", id), j.M("account_uuid", state.Account.Field("accountUuid")), j.M("rotated_refresh_token_prefix", prefix)))
		},
		OnRefreshError: func(ctx context.Context, err error, state accountState) error {
			var e *OAuthSessionTerminatedError
			if errors.As(err, &e) {
				return r.persistTerminalState(ctx, state.Account, "oauth_refresh_failed", e.UpstreamMessage, e.Code)
			}
			return nil
		},
	}
	if r.Timeout != nil {
		source.Timeout = *r.Timeout
		source.TimeoutSet = true
	}
	result, err := core.ResolveOAuthAccessToken(ctx, source)
	if err != nil {
		return TokenLease{}, err
	}
	token := text(result.Entry.entry, "token")
	return TokenLease{
		Entry:               result.Entry.entry,
		TokenKind:           result.Entry.kind,
		FreshlyMinted:       result.FreshlyMinted,
		AuthorizationHeader: p.NewSecret("Bearer " + token),
		Invalidate: func(ctx context.Context) error {
			if result.Entry.kind == "setup-token" {
				return nil
			}
			return InvalidateAccessToken(ctx, r.Repo, id, token)
		},
	}, nil
}

func EnsureAccessToken(ctx context.Context, r TokenRequest) (core.OAuthAccessToken[*j.Object], error) {
	lease, err := AcquireAccessTokenLease(ctx, r)
	return core.OAuthAccessToken[*j.Object]{Entry: lease.Entry, FreshlyMinted: lease.FreshlyMinted}, err
}

func InvalidateAccessToken(ctx context.Context, repo *core.RuntimeRepo, id, rejected string) error {
	return saveAccount(context.WithoutCancel(ctx), repo, id, func(a *j.Object) *j.Object {
		if a.Field("tokenKind") != "oauth" || object(a, "accessToken").Field("token") != rejected {
			return a
		}
		next := a.ShallowCopy()
		next.Set("accessToken", nil)
		return next
	})
}
