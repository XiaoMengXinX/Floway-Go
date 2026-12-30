package core

import (
	"context"
	"errors"
	"sync"
	"time"
)

// AttemptRetention marks the interval in which an exchange can finish after disconnect.
type AttemptRetention interface {
	Arm()
	Disarm()
	ForegroundAborted() bool
}

// AttemptRetentionController owns the cancellation signal for one candidate.
type AttemptRetentionController struct {
	scope, client, signal     context.Context
	cancel                    context.CancelCauseFunc
	timeout                   time.Duration
	onRetained                func()
	onTimeout                 func(error)
	mu                        sync.Mutex
	stop                      func() bool
	timer                     *time.Timer
	armed, retained, disposed bool
	scopeDone                 bool
}

// NewAttemptRetentionController separates scope cancellation from the outbound exchange.
// Callbacks run synchronously under the controller lock and must not reenter it.
func NewAttemptRetentionController(scope, client context.Context, timeout time.Duration, onRetained func(), onTimeout func(error)) *AttemptRetentionController {
	signal, cancel := context.WithCancelCause(context.WithoutCancel(scope))
	c := &AttemptRetentionController{
		scope: scope, client: client, signal: signal, cancel: cancel,
		timeout: timeout, onRetained: onRetained, onTimeout: onTimeout,
	}
	if scope.Err() != nil {
		cancel(context.Cause(scope))
	} else {
		c.stop = context.AfterFunc(scope, func() { c.Retained() })
	}
	return c
}

// Observe cancellation at transitions too, since context.AfterFunc runs asynchronously.
func (c *AttemptRetentionController) observeLocked() {
	if c.disposed || c.scopeDone || c.scope.Err() == nil {
		return
	}
	c.scopeDone = true
	if !c.armed || !c.ForegroundAborted() {
		c.cancel(context.Cause(c.scope))
		return
	}
	c.retained = true
	c.timer = time.AfterFunc(c.timeout, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.timer == nil {
			return
		}
		c.timer = nil
		err := errors.New("Client disconnect drain timeout")
		c.cancel(err)
		if c.onTimeout != nil {
			c.onTimeout(err)
		}
	})
	if c.onRetained != nil {
		c.onRetained()
	}
}

func (c *AttemptRetentionController) Signal() context.Context { return c.signal }

func (c *AttemptRetentionController) ForegroundAborted() bool { return c.client.Err() != nil }

func (c *AttemptRetentionController) Retained() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.observeLocked()
	return c.retained
}

func (c *AttemptRetentionController) Arm() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.observeLocked()
	if !c.disposed && c.signal.Err() == nil {
		c.armed = true
	}
}

func (c *AttemptRetentionController) Disarm() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.disposed {
		return
	}
	c.observeLocked()
	c.armed = false
	if c.ForegroundAborted() {
		c.abortLocked(context.Cause(c.client))
	}
}

func (c *AttemptRetentionController) clearTimerLocked() {
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
}

func (c *AttemptRetentionController) abortLocked(reason error) {
	c.clearTimerLocked()
	c.cancel(reason)
}

func (c *AttemptRetentionController) Abort(reason error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.abortLocked(reason)
}

func (c *AttemptRetentionController) Dispose() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.disposed {
		return
	}
	c.observeLocked()
	c.disposed = true
	if c.stop != nil {
		c.stop()
	}
	c.clearTimerLocked()
}
