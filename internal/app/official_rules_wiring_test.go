package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/adapters/sqlstore"
	"github.com/KazuhaHub/passwall-sub-panel/internal/config"
	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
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

// The check the update is wired with: a member left pointing at a group the
// new rules do not have stops the write, and what was already so does not.
func TestOfficialRulesCompatible(t *testing.T) {
	const head = "slug: default_rules\nname: Default\nenabled: true\nproxy_group_members:\n  \"🎥 Video\":\n    - kind: proxy_group\n      value: \"🧩 Mine\"\n"
	with := []byte(head + "content: |\n  - DOMAIN,x.example,🧩 Mine\n  - DOMAIN,v.example,🎥 Video\n  - MATCH,🚀 Proxy\n")
	without := []byte(head + "content: |\n  - DOMAIN,v.example,🎥 Video\n  - MATCH,🚀 Proxy\n")
	nodes := noNodes{}
	if err := officialRulesCompatible(nodes, with, without); err == nil || !strings.Contains(err.Error(), "🎥 Video") {
		t.Fatalf("a member left without its group = %v", err)
	}
	if err := officialRulesCompatible(nodes, without, without); err != nil {
		t.Fatalf("an unchanged rule set = %v", err)
	}
	if err := officialRulesCompatible(nodes, without, with); err != nil {
		t.Fatalf("a rule set that gets better = %v", err)
	}
}

// A node list that cannot be read does not refuse a release that fits, and
// still refuses one that does not.
func TestOfficialRulesCompatibleWithoutTheNodeList(t *testing.T) {
	const head = "slug: default_rules\nname: Default\nenabled: true\nproxy_group_members:\n  \"🎥 Video\":\n    - kind: proxy_group\n      value: \"🧩 Mine\"\n    - kind: node\n      node_id: 7\n"
	with := []byte(head + "content: |\n  - DOMAIN,x.example,🧩 Mine\n  - DOMAIN,v.example,🎥 Video\n  - MATCH,🚀 Proxy\n")
	more := []byte(head + "content: |\n  - DOMAIN,y.example,🧩 Mine\n  - DOMAIN,x.example,🧩 Mine\n  - DOMAIN,v.example,🎥 Video\n  - MATCH,🚀 Proxy\n")
	without := []byte(head + "content: |\n  - DOMAIN,v.example,🎥 Video\n  - MATCH,🚀 Proxy\n")
	if err := officialRulesCompatible(failingNodes{}, with, more); err != nil {
		t.Fatalf("a release that fits = %v", err)
	}
	if err := officialRulesCompatible(failingNodes{}, with, without); err == nil {
		t.Fatal("a release that does not fit was let through")
	}
}

type failingNodes struct{ ports.NodeRepo }

func (failingNodes) List(context.Context) ([]*domain.Node, error) {
	return nil, errors.New("database is locked")
}

type noNodes struct{ ports.NodeRepo }

func (noNodes) List(context.Context) ([]*domain.Node, error) { return nil, nil }
