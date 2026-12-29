package core

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

const defaultOAuthRefreshTimeout = 15 * time.Second

// OAuthRefreshTimeoutError reports a token refresh that took too long. Another
// upstream may be tried after it.
type OAuthRefreshTimeoutError struct{ TimeoutMs int64 }

func (e *OAuthRefreshTimeoutError) Error() string {
	return "OAuth token refresh timed out after " + strconv.FormatInt(e.TimeoutMs, 10) + "ms"
}

func (e *OAuthRefreshTimeoutError) ErrorName() string      { return "OAuthRefreshTimeoutError" }
func (e *OAuthRefreshTimeoutError) TransportFailure() bool { return true }

// OAuthTokenRateLimitError reports that a token endpoint limits the rate of
// requests. It is told apart with errors.As.
type OAuthTokenRateLimitError struct {
	Message    string
	Status     int
	StatusSet  bool // distinguishes an explicit zero from the default
	Body       common.BufferedHTTPBody
	RetryAfter *string // nil if not known
	Headers    pipeline.Headers
}

// NewOAuthTokenRateLimitError completes an error of which only the message is
// required: the status is 429 by default, and the headers get the given
// RetryAfter unless it is empty.
func NewOAuthTokenRateLimitError(e OAuthTokenRateLimitError) *OAuthTokenRateLimitError {
	if e.Status == 0 && !e.StatusSet {
		e.Status = 429
	}
	if e.Body.Kind == "" {
		e.Body.Kind = common.BodyNone
	}
	if e.RetryAfter != nil && *e.RetryAfter != "" {
		e.Headers = e.Headers.With(pipeline.Plain("retry-after", *e.RetryAfter))
	} else {
		e.Headers = slices.Clone(e.Headers)
	}
	return &e
}

func (e *OAuthTokenRateLimitError) Error() string     { return e.Message }
func (e *OAuthTokenRateLimitError) ErrorName() string { return "OAuthTokenRateLimitError" }

// OAuthFlightRegistry combines concurrent refreshes of the same token.
type OAuthFlightRegistry struct {
	timeout time.Duration
	mu      sync.Mutex
	flights map[string]*oauthFlight
}

type oauthFlight struct {
	done  chan struct{}
	value any
	err   error
}

// NewOAuthFlightRegistry returns an empty registry. timeout limits a refresh
// that does not state a limit of its own; 0 means 15 seconds.
func NewOAuthFlightRegistry(timeout time.Duration) *OAuthFlightRegistry {
	if timeout == 0 {
		timeout = defaultOAuthRefreshTimeout
	}
	return NewOAuthFlightRegistryWithTimeout(timeout)
}

// NewOAuthFlightRegistryWithTimeout uses the given limit, including zero.
func NewOAuthFlightRegistryWithTimeout(timeout time.Duration) *OAuthFlightRegistry {
	return &OAuthFlightRegistry{timeout: timeout, flights: make(map[string]*oauthFlight)}
}

var defaultOAuthFlightRegistry = NewOAuthFlightRegistry(0)

// InFlight returns the number of shared refreshes that are running.
func (g *OAuthFlightRegistry) InFlight() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.flights)
}

// DetachFunc runs work, which ends on its own, in the background and keeps the
// platform alive meanwhile. An error means that work will not run.
type DetachFunc func(work func()) error

// DetachFrom returns a DetachFunc for the background of a stage.
func DetachFrom(scope *pipeline.StageScope) DetachFunc {
	return func(work func()) error {
		return scope.Detach(func(context.Context, any, *pipeline.Logger) error {
			work()
			return nil
		})
	}
}

// OAuthFlight is a refresh. The shared result must be assignable to each waiter.
type OAuthFlight[T any] struct {
	Key string
	// Detach allows others to share the flight, which then goes on when the
	// caller leaves. Without it, the flight belongs to the caller alone.
	Detach     DetachFunc
	Timeout    time.Duration
	TimeoutSet bool // distinguishes an explicit zero from the registry limit
	Execute    func(ctx context.Context) (T, error)
}

// RunSingleFlight returns the result of the shared flight with the same key if
// one is running, and otherwise that of flight. A caller whose ctx ends does not
// wait any longer.
func RunSingleFlight[T any](ctx context.Context, registry *OAuthFlightRegistry, flight OAuthFlight[T]) (T, error) {
	var none T
	registry.mu.Lock()
	running := registry.flights[flight.Key]
	if running != nil {
		registry.mu.Unlock()
		return awaitFlight[T](ctx, running)
	}
	if ctx.Err() != nil {
		registry.mu.Unlock()
		return none, oauthAbortReason(ctx)
	}
	timeout := flight.Timeout
	if timeout == 0 && !flight.TimeoutSet {
		timeout = registry.timeout
	}
	if flight.Detach == nil {
		registry.mu.Unlock()
		return runWithTimeout(ctx, timeout, flight.Execute)
	}
	own := &oauthFlight{done: make(chan struct{})}
	registry.flights[flight.Key] = own
	registry.mu.Unlock()

	remove := func() {
		registry.mu.Lock()
		defer registry.mu.Unlock()
		delete(registry.flights, flight.Key)
	}
	if err := flight.Detach(func() { <-own.done }); err != nil {
		remove()
		own.err = err
		close(own.done)
		return none, err
	}
	shared := context.WithoutCancel(ctx)
	go func() {
		value, err := runWithTimeout(shared, timeout, flight.Execute)
		own.value, own.err = value, err
		remove()
		close(own.done)
	}()
	return awaitFlight[T](ctx, own)
}

func awaitFlight[T any](ctx context.Context, flight *oauthFlight) (T, error) {
	var none T
	if ctx.Err() != nil {
		return none, oauthAbortReason(ctx)
	}
	select {
	case <-flight.done:
		if flight.err != nil {
			return none, flight.err
		}
		if flight.value == nil {
			return none, nil
		}
		return flight.value.(T), nil
	case <-ctx.Done():
		return none, oauthAbortReason(ctx)
	}
}

func oauthAbortReason(ctx context.Context) error {
	if context.Cause(ctx) == context.Canceled {
		return httpx.NewAbortError("This operation was aborted")
	}
	return httpx.AbortReason(ctx)
}

// runWithTimeout returns when ctx ends or the time is up even if execute does
// not.
func runWithTimeout[T any](ctx context.Context, timeout time.Duration, execute func(context.Context) (T, error)) (T, error) {
	// Stop the timeout on completion but keep the caller's signal live.
	flightCtx, cancel := context.WithCancelCause(ctx)
	value, err := httpx.RunAbortable(flightCtx, func(error) {}, func() (T, error) {
		timer := time.AfterFunc(timeout, func() {
			cancel(&OAuthRefreshTimeoutError{timeout.Milliseconds()})
		})
		result, err := execute(flightCtx)
		if !timer.Stop() {
			<-flightCtx.Done()
		}
		return result, err
	})
	if flightCtx.Err() != nil {
		var none T
		return none, oauthAbortReason(flightCtx)
	}
	return value, err
}
