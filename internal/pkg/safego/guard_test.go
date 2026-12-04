package safego

import (
	"errors"
	"strings"
	"testing"
)

// A loop that shields each iteration must keep iterating after one of them
// panics, and the bookkeeping that follows the work (a ticker Reset, a tick
// counter) must still run on the iteration that panicked.
func TestGuardKeepsLoopAliveAfterPanic(t *testing.T) {
	g := NewGuard("test.guard-loop")
	worked, bookkept := 0, 0
	for i := 0; i < 3; i++ {
		panicked := g.Run(func() {
			worked++
			if i == 0 {
				panic("boom")
			}
		})
		if want := i == 0; panicked != want {
			t.Fatalf("iteration %d: panicked = %v, want %v", i, panicked, want)
		}
		bookkept++
	}
	if worked != 3 || bookkept != 3 {
		t.Fatalf("worked = %d, bookkept = %d, want 3 and 3", worked, bookkept)
	}
}

// Repeated failure has to be visible: the count is of CONSECUTIVE panics and a
// clean iteration resets it, so a worker that panics on every tick reads as a
// growing number rather than as isolated one-off lines.
func TestGuardCountsConsecutivePanics(t *testing.T) {
	g := NewGuard("test.guard-count")
	boom := func() { panic("boom") }
	ok := func() {}
	steps := []struct {
		fn   func()
		want int
	}{{boom, 1}, {boom, 2}, {boom, 3}, {ok, 0}, {boom, 1}}
	for i, s := range steps {
		g.Run(s.fn)
		if got := g.Consecutive(); got != s.want {
			t.Fatalf("step %d: Consecutive() = %d, want %d", i, got, s.want)
		}
	}
}

// A zero-value Guard (no name) must still shield rather than pass the panic
// through, so a loop assembled without one cannot lose its worker.
func TestZeroGuardStillShields(t *testing.T) {
	var g Guard
	if !g.Run(func() { panic("boom") }) {
		t.Fatal("zero-value Guard did not report the panic")
	}
}

// Try turns a panic into an error a task processor can put on its normal
// failure path. The text is stored in a DB column and shown to admins, so it
// carries the panic's type (and a runtime error's own short message) but never a
// stack, and never an arbitrary panic value, which may hold payload data.
func TestTryTurnsPanicIntoShortError(t *testing.T) {
	if err := Try("test.try-ok", func() error { return nil }); err != nil {
		t.Fatalf("clean run returned %v", err)
	}
	sentinel := errors.New("plain failure")
	if err := Try("test.try-err", func() error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("a returned error must pass through, got %v", err)
	}

	err := Try("test.try-custom", func() error { panic("secret payload: user@example.com") })
	if err == nil || !strings.HasPrefix(err.Error(), "panic: ") {
		t.Fatalf("err = %v, want a \"panic: ...\" error", err)
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "goroutine") {
		t.Fatalf("error text leaks the panic value or a stack: %q", err.Error())
	}

	var m map[string]int
	err = Try("test.try-runtime", func() error { m["x"] = 1; return nil })
	if err == nil || !strings.Contains(err.Error(), "nil map") {
		t.Fatalf("runtime error text = %v, want the short runtime message", err)
	}
	if len(err.Error()) > 160 {
		t.Fatalf("error text is %d bytes, want a short one", len(err.Error()))
	}
}
