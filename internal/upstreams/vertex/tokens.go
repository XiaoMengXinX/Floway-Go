package vertex

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const (
	refreshSkewMS  = 300000
	inProcessTTLMS = 60000
)

type cachedToken struct {
	entry             *AccessTokenEntry
	cachedAt, version int64
}

var inProcessTokenCache sync.Map
var oauthFlights = core.NewOAuthFlightRegistry(0)

func (e *AccessTokenEntry) fresh(now int64) bool {
	return e != nil && e.ExpiresAt > float64(now+refreshSkewMS)
}

func InvalidateAccessToken(ctx context.Context, id, rejectedToken string, repo core.UpstreamStateRepo) error {
	if item, ok := inProcessTokenCache.Load(id); ok && item.(cachedToken).entry.Token == rejectedToken {
		inProcessTokenCache.CompareAndDelete(id, item)
	}
	return repo.SaveState(ctx, id, func(raw jsonx.Value, _ int64) (jsonx.Value, error) {
		state, err := ReadUpstreamState(raw)
		if err != nil {
			return nil, err
		}
		if state.AccessToken == nil || state.AccessToken.Token != rejectedToken {
			return raw, nil
		}
		return UpstreamState{}.Value(), nil
	})
}

type Lease struct {
	Token         string
	FreshlyMinted bool
	Invalidate    func(context.Context) error
}

type TokenRequest struct {
	UpstreamID     string
	Version        int64
	Credentials    *jsonx.Object
	Fetcher        httpx.Fetcher
	Repo           core.UpstreamStateRepo
	ForceRefresh   bool
	Detach         core.DetachFunc
	OnPersistError func(error)
}

func (r TokenRequest) createLease(token string, minted bool) Lease {
	id, repo := r.UpstreamID, r.Repo
	return Lease{token, minted, func(ctx context.Context) error { return InvalidateAccessToken(ctx, id, token, repo) }}
}

func AcquireAccessToken(ctx context.Context, r TokenRequest) (Lease, error) {
	if !r.ForceRefresh {
		if raw, ok := inProcessTokenCache.Load(r.UpstreamID); ok {
			cached := raw.(cachedToken)
			now := time.Now().UnixMilli()
			if cached.version == r.Version && cached.entry.fresh(now) && now-cached.cachedAt < inProcessTTLMS {
				return r.createLease(cached.entry.Token, false), nil
			}
		}
	}
	key, err := jsonx.Encode(jsonx.NewArray(r.UpstreamID, jsonx.Int(r.Version), r.ForceRefresh))
	if err != nil {
		return Lease{}, err
	}
	result, err := core.RunSingleFlight(ctx, oauthFlights, core.OAuthFlight[refreshResult]{Key: string(key), Detach: r.Detach, Execute: r.refresh})
	if err != nil {
		return Lease{}, err
	}
	return r.createLease(result.token, result.minted), nil
}

type refreshResult struct {
	token  string
	minted bool
}

func (r TokenRequest) refresh(ctx context.Context) (refreshResult, error) {
	if !r.ForceRefresh {
		row, err := r.Repo.GetByID(ctx, r.UpstreamID)
		if err != nil {
			return refreshResult{}, err
		}
		if row == nil {
			return refreshResult{}, fmt.Errorf("Vertex upstream %s disappeared mid-token-refresh", r.UpstreamID)
		}
		state, err := ReadUpstreamState(row.State)
		if err != nil {
			return refreshResult{}, err
		}
		now := time.Now().UnixMilli()
		if row.Version == r.Version && state.AccessToken.fresh(now) {
			inProcessTokenCache.Store(r.UpstreamID, cachedToken{state.AccessToken, now, r.Version})
			return refreshResult{state.AccessToken.Token, false}, nil
		}
	}
	entry, err := mintAccessToken(ctx, r.Credentials, r.Fetcher)
	if err != nil {
		return refreshResult{}, err
	}
	inProcessTokenCache.Store(r.UpstreamID, cachedToken{entry, time.Now().UnixMilli(), r.Version})
	err = r.Repo.SaveState(context.WithoutCancel(ctx), r.UpstreamID, func(raw jsonx.Value, version int64) (jsonx.Value, error) {
		if version != r.Version {
			return raw, nil
		}
		state, err := ReadUpstreamState(raw)
		if err != nil {
			return nil, err
		}
		state.AccessToken = entry
		return state.Value(), nil
	})
	if err != nil {
		if r.OnPersistError != nil {
			r.OnPersistError(err)
		} else {
			log.Println("Failed to persist Vertex access token for "+r.UpstreamID+":", err)
		}
	}
	return refreshResult{entry.Token, true}, nil
}
