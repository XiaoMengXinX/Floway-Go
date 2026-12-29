package core_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

type account = core.OAuthAccountState[string, string]
type token = core.OAuthAccessToken[string]

func tokenVector(c *testvec.Case) {
	opts := raw(c.Arg(0))
	states, _ := opts.Array("states")
	mints, _ := opts.Array("mints")
	var loaded, minted int
	calls := jsonx.NewArray()
	log := func(parts ...any) { calls.Append(jsonx.NewArray(parts...)) }
	load := func(name string) (*account, error) {
		log(name)
		state := states.At(loaded)
		loaded++
		if state == nil {
			return nil, nil
		}
		if state == "throw" {
			return nil, errors.New("load failed")
		}
		o := raw(state)
		return &account{Account: str(o.Field("account")), RefreshToken: stringPtr(o.Field("refreshToken")), AccessToken: stringPtr(o.Field("accessToken")), Active: o.Field("active") == true, AccessTokenUsable: o.Field("accessTokenUsable") == true}, nil
	}
	g := core.NewOAuthFlightRegistry(0)
	source := core.OAuthTokenSource[string, string, string]{
		Key: "acct", Force: opts.Field("force") == true, Registry: g,
		Detach: func(work func()) error { log("flight", core.FlightKeyForTest(g)); go work(); return nil },
		Load: func(context.Context) (account, error) {
			s, err := load("load")
			if err != nil {
				return account{}, err
			}
			return *s, nil
		},
		Mint: func(_ context.Context, refresh string, _ account) (string, error) {
			log("mint", refresh)
			v := str(mints.At(minted))
			minted++
			if message, ok := strings.CutPrefix(v, "!"); ok {
				return "", errors.New(message)
			}
			return v, nil
		},
		Persist: func(_ context.Context, v string, _ account) (string, error) {
			log("persist", v)
			return "saved:" + v, nil
		},
		IsRefreshRaceError:     func(e error) bool { log("isRace", e.Error()); return e.Error() == "race" },
		OnRefreshRaceRecovered: func(s account) { log("recovered", *s.RefreshToken) },
		OnRefreshError:         func(_ context.Context, e error, _ account) error { log("onRefreshError", e.Error()); return nil },
		OnUnrefreshable: func(_ context.Context, s account, force bool) (token, error) {
			log("onUnrefreshable", force)
			if s.AccessToken != nil && s.AccessTokenUsable {
				return token{Entry: *s.AccessToken}, nil
			}
			return token{}, errors.New("unrefreshable")
		},
	}
	if opts.Field("recovery") == true {
		source.LoadForRecovery = func(context.Context) (*account, error) { return load("loadForRecovery") }
	}
	result, err := core.ResolveOAuthAccessToken(c.Context(), source)
	c.Diff("calls", c.Raw.Field("calls"), calls)
	c.Check(obj("entry", result.Entry, "freshlyMinted", result.FreshlyMinted), err)
}

type eventLog struct {
	mu      sync.Mutex
	pending []any
}

func (l *eventLog) add(parts ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pending = append(l.pending, jsonx.NewArray(parts...))
}
func (l *eventLog) take() []any {
	synctest.Wait()
	l.mu.Lock()
	defer l.mu.Unlock()
	events := l.pending
	l.pending = nil
	return events
}
func flightVector(c *testvec.Case) {
	opts := raw(c.Arg(0))
	steps := testvec.Arg[*jsonx.Array](c, 1)
	synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
		g := core.NewOAuthFlightRegistry(0)
		if opts.Has("timeoutMs") {
			g = core.NewOAuthFlightRegistryWithTimeout(time.Duration(num(opts.Field("timeoutMs"))) * time.Millisecond)
		}
		cancels := map[string]context.CancelCauseFunc{}
		finish := map[string]chan error{}
		var events eventLog
		results := jsonx.NewArray()
		for _, item := range steps.All() {
			step := item.(*jsonx.Array)
			id := str(step.At(1))
			switch step.At(0) {
			case "call":
				var config *jsonx.Object
				if step.Len() > 2 {
					config = raw(step.At(2))
				}
				key, ok := config.String("key")
				if !ok {
					key = "k"
				}
				ctx, cancel := context.WithCancelCause(t.Context())
				cancels[id] = cancel
				if config.Field("aborted") == true {
					cancel(thrown("pre"))
				}
				done := make(chan error, 1)
				finish[id] = done
				f := core.OAuthFlight[string]{
					Key: key, Timeout: time.Duration(num(config.Field("timeoutMs"))) * time.Millisecond,
					TimeoutSet: config.Has("timeoutMs"),
					Execute: func(ctx context.Context) (string, error) {
						events.add(id, "execute")
						if config.Field("throws") == true {
							return "", errors.New("sync fail")
						}
						select {
						case err := <-done:
							return "v", err
						case <-ctx.Done():
							events.add(id, "flight aborted", context.Cause(ctx))
							return "", context.Cause(ctx)
						}
					}}
				if config.Field("detach") != false {
					f.Detach = func(worker func()) error {
						if config.Field("detach") == "throw" {
							return errors.New("detach closed")
						}
						events.add(id, "detached")
						go func() { worker(); events.add(id, "detach done") }()
						return nil
					}
				}
				go func() {
					result, err := core.RunSingleFlight(ctx, g, f)
					if err != nil {
						events.add(id, "rejected", err)
					} else {
						events.add(id, "resolved", result)
					}
				}()
			case "abort":
				cancels[id](errors.New("caller gone"))
			case "resolve":
				finish[id] <- nil
			case "reject":
				finish[id] <- errors.New("refresh failed")
			case "wait":
				time.Sleep(time.Duration(num(step.At(1))) * time.Millisecond)
			}
			row := jsonx.NewArray(step)
			row.Append(events.take()...)
			row.Append(jsonx.NewArray("inFlight", g.InFlight()))
			results.Append(row)
		}
		coretest.CheckSteps(c, results)
	})
}
