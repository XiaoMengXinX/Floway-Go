package pipeline

import "context"

// DetachOptions transfers custody without changing cancellation sources.
type DetachOptions struct {
	MoveResources []Resource
	MoveCalls     []*Call
}

// DetachedScope owns only the resources and calls handed to the worker.
type DetachedScope struct{ scope Scope }

func (d *DetachedScope) holder() *scopeState         { return d.scope.state }
func (d *DetachedScope) Cancel(call *Call) error     { return d.scope.Cancel(call) }
func (d *DetachedScope) Discard(item Resource) error { return d.scope.Discard(item) }

type DetachedWorker func(context.Context, any, *Logger, *DetachedScope) error

// DetachWithOptions registers work before committing a custody transfer.
func (s *StageScope) DetachWithOptions(options DetachOptions, worker DetachedWorker) error {
	return s.DetachWithOptionsContext(context.Background(), options, worker)
}

// DetachWithOptionsContext uses caller only during synchronous registration.
func (s *StageScope) DetachWithOptionsContext(caller context.Context, options DetachOptions, worker DetachedWorker) error {
	state := s.state
	host := state.host
	host.mu.Lock()
	_, err := state.collectMovedCustody("detach", options.MoveResources, options.MoveCalls)
	if err != nil {
		host.mu.Unlock()
		return err
	}
	host.pending++
	host.mu.Unlock()
	defer host.addPending(-1)
	finish, err := host.register(caller, SourceDetachedWorker, stopIfRefused)
	if err != nil {
		return err
	}
	child := &scopeState{host: host}
	// WaitUntil runs unlocked. A call may have completed or changed owners.
	host.mu.Lock()
	moving, err := state.collectMovedCustody("detach", options.MoveResources, options.MoveCalls)
	if err == nil {
		child.applyMovedCustody(moving, options.MoveCalls)
	}
	host.mu.Unlock()
	if err != nil {
		finish(nil)
		return err
	}
	ctx, services, log := context.WithoutCancel(host.external), s.Services(), s.Log()
	go guard(func() error {
		if worker == nil {
			return &TypeError{"worker is not a function"}
		}
		return worker(ctx, services, log, &DetachedScope{Scope{child}})
	}, func(err error) {
		if err == nil {
			host.mu.Lock()
			err = child.checkChildNormalExit()
			host.mu.Unlock()
		}
		if err != nil {
			if refused := child.cleanup(context.Background()); refused != nil {
				err = refused
			}
		}
		finish(err)
	})
	return nil
}
