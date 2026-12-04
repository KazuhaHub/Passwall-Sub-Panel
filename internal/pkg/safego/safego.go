// Package safego launches goroutines with a panic-recovery shield and
// optional WaitGroup tracking.
//
// Every background loop, async push, and fan-out worker in the panel
// runs here so a single unhandled nil-deref or map race in a 3X-UI
// response can't take the whole process down. The recovered panic is
// logged with the goroutine's identifying name plus a stack snapshot.
//
// Passing a *sync.WaitGroup lets App.Shutdown wait for in-flight
// workers to finish — Add(1) happens BEFORE the goroutine starts so
// Wait() never races a not-yet-incremented counter.
package safego

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"sync"

	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/log"
)

// Go runs fn in a new goroutine. Any panic is caught, logged, and
// swallowed — the caller never sees it. The name string appears in the
// log line so we can tell which worker died.
func Go(name string, fn func()) {
	go func() {
		defer recoverAndLog(name)
		fn()
	}()
}

// GoTracked is Go plus WaitGroup tracking. The caller's wg.Wait()
// blocks until fn returns OR a panic is recovered — whichever happens
// first. Returning nil wg is tolerated and behaves identically to Go.
func GoTracked(wg *sync.WaitGroup, name string, fn func()) {
	if wg != nil {
		wg.Add(1)
	}
	go func() {
		if wg != nil {
			defer wg.Done()
		}
		defer recoverAndLog(name)
		fn()
	}()
}

// Run executes fn synchronously with the same recover shield. Useful
// when the caller already manages its own goroutine (e.g. wraps work
// inside an existing sync.WaitGroup body) but still wants the panic
// safety net.
func Run(name string, fn func()) {
	defer recoverAndLog(name)
	fn()
}

// Recover is meant to be deferred at the top of an existing goroutine
// body. Use it when retrofitting recover into code that already
// orchestrates its own sync.WaitGroup / semaphore / channel plumbing:
//
//	go func() {
//	    defer safego.Recover("name")
//	    defer wg.Done()
//	    ...
//	}()
//
// `defer wg.Done()` should still come after Recover so the recover
// shield fires first when stack unwinds.
func Recover(name string) {
	recoverAndLog(name)
}

// Guard shields one iteration of a long-lived loop. GoTracked recovers a panic
// but then the goroutine is over, so a single nil-deref inside one tick would
// silently end metering, sync-task replay and the rest for the life of the
// process. A loop that wraps each iteration's WORK in Guard.Run instead logs the
// panic and carries on to the next tick, keeping its ticker, counters and
// interval re-reads intact (restarting the goroutine would lose them).
//
// A Guard belongs to one goroutine (the count is unsynchronised on purpose: it
// is only ever touched by the loop that owns it). Shield the work, not the
// bookkeeping that must follow it: call Run for the work and leave the ticker
// Reset / tick counter outside, so they run on a panicking tick too.
//
// It cannot make a loop spin: the shield sits inside the tick, so a body that
// panics instantly still waits for the next one. The consecutive count (logged
// at Error on every panic) is what makes a permanently broken iteration visible
// instead of a stream of unrelated one-off lines.
type Guard struct {
	name        string
	consecutive int
}

// NewGuard returns a Guard whose log lines carry name.
func NewGuard(name string) *Guard { return &Guard{name: name} }

// Run executes fn under the recover shield and reports whether it panicked. A
// clean run resets the consecutive-panic count.
func (g *Guard) Run(fn func()) (panicked bool) {
	defer func() {
		r := recover()
		if r == nil {
			g.consecutive = 0
			return
		}
		panicked = true
		g.consecutive++
		log.Error("worker iteration panicked; the loop continues on its next tick",
			"worker", g.name,
			"consecutive_panics", g.consecutive,
			"panic", r,
			"stack", string(debug.Stack()))
	}()
	fn()
	return false
}

// Try runs one unit of work (a sync task) under the recover shield and turns a
// panic into an error, so the caller's ordinary failure path (retry with the
// attempt counted, give up at the cap) handles it. A task left "running" by a
// panic would otherwise stay so until the next boot, and the active-task
// dedupe would swallow every later enqueue for its target.
//
// The stack is logged once at Error; the returned text is what lands in a DB
// column and the admin's task view, so it is short and carries only the panic's
// type, plus the runtime's own message for a runtime error (nil dereference,
// index out of range) - never an arbitrary panic value, which can hold payload
// data.
func Try(name string, fn func() error) (err error) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		log.Error("task panicked; reported as a failed attempt",
			"worker", name, "panic", r, "stack", string(debug.Stack()))
		if re, ok := r.(runtime.Error); ok {
			msg := re.Error()
			if len(msg) > 120 {
				msg = msg[:120]
			}
			err = fmt.Errorf("panic: %s", msg)
			return
		}
		err = fmt.Errorf("panic: %T", r)
	}()
	return fn()
}

// Consecutive is how many iterations in a row have panicked (0 after a clean one).
func (g *Guard) Consecutive() int { return g.consecutive }

func recoverAndLog(name string) {
	r := recover()
	if r == nil {
		return
	}
	log.Error("goroutine panic recovered",
		"worker", name,
		"panic", r,
		"stack", string(debug.Stack()))
}
