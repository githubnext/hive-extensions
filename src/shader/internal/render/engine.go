package render

import (
	"context"
	"errors"
	"runtime"
	"time"
)

// ErrStopped is returned by Do once the engine has stopped.
var ErrStopped = errors.New("render engine stopped")

// Engine is the frame loop. Every Presenter call happens on its one goroutine, locked to an OS thread, because
// Metal's autorelease pools belong to a thread. Other goroutines reach the Presenter through Do.
type Engine struct {
	p    Presenter
	tick time.Duration
	jobs chan func()
	done chan struct{}
}

// NewEngine runs p at fps frames a second (60 when fps <= 0).
func NewEngine(p Presenter, fps int) *Engine {
	if fps <= 0 {
		fps = 60
	}
	return &Engine{p: p, tick: time.Second / time.Duration(fps), jobs: make(chan func()), done: make(chan struct{})}
}

// Run loops until ctx is done, then closes the Presenter. Each tick it asks frame for the draws (none means
// nothing to draw) and passes the results to report.
func (e *Engine) Run(ctx context.Context, frame func() []Draw, report func([]Draw, []error)) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(e.done)
	defer e.p.Close()
	t := time.NewTicker(e.tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-e.jobs:
			f()
		case <-t.C:
			draws := frame()
			if len(draws) == 0 {
				continue
			}
			errs := e.p.Present(draws)
			if report != nil {
				report(draws, errs)
			}
		}
	}
}

// Done is closed once Run has returned and the Presenter is closed.
func (e *Engine) Done() <-chan struct{} { return e.done }

// Do runs f with the Presenter on the frame loop's thread and waits for it.
func (e *Engine) Do(f func(Presenter)) error {
	ran := make(chan struct{})
	select {
	case e.jobs <- func() { f(e.p); close(ran) }:
	case <-e.done:
		return ErrStopped
	}
	<-ran
	return nil
}
