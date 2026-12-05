package app

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/operationgate"
)

// A panic inside one sync-task processor used to unwind the whole loop
// goroutine: the safego shield logged it and the goroutine returned, so no task
// was replayed again for the life of the process. The loop has to survive it,
// and the processors that run after the panicking one in the same tick must
// still run.
func TestSyncTaskLoopSurvivesProcessorPanic(t *testing.T) {
	a := &App{operationGate: operationgate.New()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var userCalls, nodeCalls, certCalls atomic.Int32
	userPass := make(chan struct{}, 8)
	user := func(context.Context, int) (int, int, error) {
		if userCalls.Add(1) == 1 {
			panic("nil deref on an unexpected panel response")
		}
		userPass <- struct{}{}
		return 0, 0, nil
	}
	node := func(context.Context, int) (int, int, error) { nodeCalls.Add(1); return 0, 0, nil }
	cert := func(context.Context, int) (int, int, error) { certCalls.Add(1); return 0, 0, nil }

	ticks := make(chan time.Time)
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.runSyncTaskLoopWith(ctx, ticks, user, node, cert)
	}()

	// The first pass runs at once: user panics, node and cert must not be skipped.
	deadline := time.Now().Add(3 * time.Second)
	for nodeCalls.Load() < 1 || certCalls.Load() < 1 {
		if time.Now().After(deadline) {
			t.Fatalf("node/cert did not run after the user processor panicked (node=%d cert=%d)", nodeCalls.Load(), certCalls.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}

	// A later tick must run the user processor again.
	select {
	case ticks <- time.Now():
	case <-time.After(3 * time.Second):
		t.Fatal("loop is no longer waiting on its ticker after a processor panic")
	}
	select {
	case <-userPass:
	case <-time.After(3 * time.Second):
		t.Fatal("user processor did not run on the tick after it panicked")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("sync task loop did not exit on context cancel")
	}
}

// The reconcile loop re-reads its interval before every wait. A panic in one
// pass must not freeze that: the re-read still runs on the panicking tick and
// the next tick still runs the pass. (The heal tick counter lives in
// runReconcileLoop's own frame, outside the pass, and is not exercised here.)
func TestReconcileLoopSurvivesPassPanic(t *testing.T) {
	a := &App{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var reloads, passes atomic.Int32
	secondPass := make(chan struct{})
	reload := func() { reloads.Add(1) }
	pass := func(context.Context) {
		if passes.Add(1) == 1 {
			panic("nil deref")
		}
		close(secondPass)
	}

	ticks := make(chan time.Time)
	done := make(chan struct{})
	go func() { defer close(done); a.reconcileLoopWith(ctx, ticks, reload, pass) }()

	// reload #1 runs before the first wait.
	waitFor(t, func() bool { return reloads.Load() >= 1 }, "initial interval re-read")
	ticks <- time.Now() // pass #1 panics
	// The bookkeeping for the panicking tick (reload #2) must still run.
	waitFor(t, func() bool { return reloads.Load() >= 2 }, "interval re-read after the panicking tick")
	ticks <- time.Now() // pass #2 must run
	select {
	case <-secondPass:
	case <-time.After(3 * time.Second):
		t.Fatal("reconcile pass did not run after an earlier pass panicked")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("reconcile loop did not exit on context cancel")
	}
}

func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Which cleanup pass depends on which rollup is the rule that keeps history from
// being lost: raw traffic rows may only be pruned after the rollup that
// downsamples them. A panic in that rollup skips ONLY its dependent prune; every
// other pass runs, and a panicking independent pass does not stop the later ones.
func TestCleanupPassesSkipOnlyTheDependentPruneWhenARollupPanics(t *testing.T) {
	guards := guardSet{}
	var ran []string
	mark := func(name string) func() { return func() { ran = append(ran, name) } }
	boom := func(name string) func() { return func() { ran = append(ran, name); panic("boom " + name) } }

	build := func(rollup, indep func()) []cleanupPass {
		return []cleanupPass{
			{name: "rollup", run: rollup},
			{name: "prune-a", run: mark("prune-a")},
			{name: "indep", run: indep},
			{name: "prune-raw", run: mark("prune-raw"), dependsOn: "rollup"},
			{name: "prune-z", run: mark("prune-z")},
		}
	}

	// Tick 1: the rollup panics. prune-raw is skipped, everything else runs, and
	// the panicking independent pass does not stop prune-raw's neighbours.
	runCleanupPasses(guards, build(boom("rollup"), boom("indep")))
	want := []string{"rollup", "prune-a", "indep", "prune-z"}
	if !slices.Equal(ran, want) {
		t.Fatalf("tick 1 ran %v, want %v", ran, want)
	}

	// Tick 2: the rollup is healthy again, so its dependent prune runs.
	ran = nil
	runCleanupPasses(guards, build(mark("rollup"), mark("indep")))
	want = []string{"rollup", "prune-a", "indep", "prune-raw", "prune-z"}
	if !slices.Equal(ran, want) {
		t.Fatalf("tick 2 ran %v, want %v", ran, want)
	}
}

// The shared-migration poll re-checks every interval until the retired table is
// gone. One panicking check must not end it.
func TestShieldedPollSurvivesACheckPanic(t *testing.T) {
	calls := 0
	done := make(chan struct{})
	go func() {
		defer close(done)
		pollUntilDone(context.Background(), "test.poll", time.Millisecond, func(context.Context) bool {
			calls++
			if calls == 1 {
				panic("nil deref")
			}
			return calls >= 3
		})
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("poll stopped after a panicking check (calls=%d)", calls)
	}
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
}

// The first interval read happens before the ticker exists: a panic there used
// to end the loop at boot. It falls back to a sane interval instead.
func TestGuardedIntervalFallsBackOnPanic(t *testing.T) {
	if got := guardedInterval("test.interval", 7*time.Minute, func() time.Duration { panic("nil settings") }); got != 7*time.Minute {
		t.Fatalf("got %v, want the fallback 7m", got)
	}
	if got := guardedInterval("test.interval", 7*time.Minute, func() time.Duration { return time.Minute }); got != time.Minute {
		t.Fatalf("got %v, want the read value 1m", got)
	}
}
