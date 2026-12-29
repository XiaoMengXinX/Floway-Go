package core

import (
	"context"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// OAuthAccountState is what is stored about an account. Tokens are nil if there
// are none.
type OAuthAccountState[Account, Token any] struct {
	Account           Account
	Active            bool
	RefreshToken      *string
	AccessToken       *Token
	AccessTokenUsable bool
}

// OAuthAccessToken is a token with whether it has just been issued.
type OAuthAccessToken[Token any] struct {
	Entry         Token
	FreshlyMinted bool
}

// OAuthTokenSource describes how a vendor stores and refreshes the tokens of an
// account. Account is what it stores, Token an access token, and Minted the
// response of the token endpoint.
type OAuthTokenSource[Account, Token, Minted any] struct {
	Key        string // identifies the account
	Force      bool   // refresh even a usable token
	Detach     DetachFunc
	Timeout    time.Duration
	TimeoutSet bool                 // distinguishes an explicit zero from the registry limit
	Registry   *OAuthFlightRegistry // nil for that of the process

	Load func(ctx context.Context) (OAuthAccountState[Account, Token], error)
	// LoadForRecovery, if set, replaces Load after a race; nil means that there
	// is nothing to recover with. Unlike those of Load, its errors are returned.
	LoadForRecovery func(ctx context.Context) (*OAuthAccountState[Account, Token], error)
	// OnUnrefreshable decides about an account without a refresh token.
	OnUnrefreshable func(ctx context.Context, state OAuthAccountState[Account, Token], force bool) (OAuthAccessToken[Token], error)
	Mint            func(ctx context.Context, refreshToken string, state OAuthAccountState[Account, Token]) (Minted, error)
	Persist         func(ctx context.Context, minted Minted, state OAuthAccountState[Account, Token]) (Token, error)
	// IsRefreshRaceError reports whether err can mean that the refresh token was
	// used by someone else.
	IsRefreshRaceError     func(err error) bool
	OnRefreshRaceRecovered func(state OAuthAccountState[Account, Token])
	// OnRefreshError is called before the error of Mint is returned. An error of
	// its own is returned instead.
	OnRefreshError func(ctx context.Context, err error, state OAuthAccountState[Account, Token]) error
}

// ResolveOAuthAccessToken returns a usable access token and refreshes it if
// necessary. Concurrent refreshes of an account are combined if the source has
// Detach.
func ResolveOAuthAccessToken[Account, Token, Minted any](ctx context.Context, source OAuthTokenSource[Account, Token, Minted]) (OAuthAccessToken[Token], error) {
	registry := source.Registry
	if registry == nil {
		registry = defaultOAuthFlightRegistry
	}
	return RunSingleFlight(ctx, registry, OAuthFlight[OAuthAccessToken[Token]]{
		Key:        common.JSONText(jsonx.NewArray(source.Key, source.Force)),
		Detach:     source.Detach,
		Timeout:    source.Timeout,
		TimeoutSet: source.TimeoutSet,
		Execute: func(ctx context.Context) (OAuthAccessToken[Token], error) {
			return source.resolve(ctx, source.Force, true)
		},
	})
}

func (s *OAuthTokenSource[Account, Token, Minted]) resolve(ctx context.Context, force, recoverable bool) (OAuthAccessToken[Token], error) {
	var none OAuthAccessToken[Token]
	state, err := s.Load(ctx)
	if err != nil {
		return none, err
	}
	if !force && state.AccessToken != nil && state.AccessTokenUsable {
		return OAuthAccessToken[Token]{Entry: *state.AccessToken}, nil
	}
	if state.RefreshToken == nil {
		return s.OnUnrefreshable(ctx, state, force)
	}
	minted, mintErr := s.Mint(ctx, *state.RefreshToken, state)
	if mintErr == nil {
		token, err := s.Persist(ctx, minted, state)
		if err != nil {
			return none, err
		}
		return OAuthAccessToken[Token]{Entry: token, FreshlyMinted: true}, nil
	}
	if recoverable && s.IsRefreshRaceError != nil && s.IsRefreshRaceError(mintErr) {
		current, err := s.reload(ctx)
		if err != nil {
			return none, err
		}
		if current != nil && current.Active && current.RefreshToken != nil && *current.RefreshToken != *state.RefreshToken {
			if s.OnRefreshRaceRecovered != nil {
				s.OnRefreshRaceRecovered(*current)
			}
			if current.AccessToken != nil && current.AccessTokenUsable {
				return OAuthAccessToken[Token]{Entry: *current.AccessToken}, nil
			}
			return s.resolve(ctx, false, false)
		}
	}
	if s.OnRefreshError != nil {
		if err := s.OnRefreshError(ctx, mintErr, state); err != nil {
			return none, err
		}
	}
	return none, mintErr
}

func (s *OAuthTokenSource[Account, Token, Minted]) reload(ctx context.Context) (*OAuthAccountState[Account, Token], error) {
	if s.LoadForRecovery != nil {
		return s.LoadForRecovery(ctx)
	}
	state, err := s.Load(ctx)
	if err != nil {
		return nil, nil
	}
	return &state, nil
}
