package app

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/adapters/sqlstore"
	"github.com/KazuhaHub/passwall-sub-panel/internal/config"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
	"github.com/KazuhaHub/passwall-sub-panel/internal/seed"
)

// The background loop and the page share one service, and the loop's mode is
// the stored setting, read each time: turning automatic updates on needs no
// restart.
func TestBuildWiresTheOfficialRulesUpdate(t *testing.T) {
	ctx := t.Context()
	directory := t.TempDir()
	cfg := &config.Config{
		Listen: "127.0.0.1:0", JWTSecret: strings.Repeat("j", 48), EncryptionKey: strings.Repeat("e", 48),
		ConfigDir: filepath.Join(directory, "config"), DataDir: filepath.Join(directory, "data"),
	}
	// The panel seeds its config directory before it builds (cmd/panel).
	if err := seed.Ensure(cfg.ConfigDir); err != nil {
		t.Fatal(err)
	}
	a, err := Build(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := a.Shutdown(shutdownCtx); err != nil {
			t.Error(err)
		}
		sqlstore.ConfigureSecretKey("")
	})
	if a.officialRules == nil {
		t.Fatal("no official rules service")
	}
	if st := a.officialRules.Status(); !st.Installed.Official {
		t.Fatalf("the service does not read the seeded rule set: %+v", st)
	}
	if a.officialRulesAuto(ctx) {
		t.Fatal("automatic updates are on before anybody chose them")
	}
	s, err := a.repos.Settings.Load(ctx, ports.UISettings{})
	if err != nil {
		t.Fatal(err)
	}
	s.RuleSetUpdateMode = "auto"
	if err := a.repos.Settings.Save(ctx, s); err != nil {
		t.Fatal(err)
	}
	if !a.officialRulesAuto(ctx) {
		t.Fatal("the stored mode is not read")
	}

	var ticks atomic.Int32
	loopCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.runOfficialRulesLoop(loopCtx, 10*time.Millisecond, 20*time.Millisecond, func(context.Context) { ticks.Add(1) })
	}()
	deadline := time.Now().Add(5 * time.Second)
	for ticks.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	<-done
	if ticks.Load() < 2 {
		t.Fatalf("the loop ticked %d times", ticks.Load())
	}
}
