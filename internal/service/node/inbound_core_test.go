package node

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

func engineOf(engines map[int64]domain.NodeCoreEngine) func(context.Context, int64) (domain.NodeCoreEngine, error) {
	return func(_ context.Context, panelID int64) (domain.NodeCoreEngine, error) { return engines[panelID], nil }
}

func TestUpdateInboundConfigRefusesWhatTheNodesCoreCannotRun(t *testing.T) {
	spec := ports.InboundSpec{Protocol: "vless", Port: 443, Settings: `{}`, StreamSettings: `{"network":"http"}`}
	for _, c := range []struct {
		name   string
		engine domain.NodeCoreEngine
		code   string
	}{
		{"xray", domain.NodeCoreXray, domain.CodeInboundNetworkUnsupported},
		{"sing-box runs it", domain.NodeCoreSingBox, ""},
		{"a panel without an agent", "", ""},
	} {
		repo := &captureNodeRepo{node: &domain.Node{ID: 1, PanelID: 7, DesiredProtocol: "vless", StreamSettings: `{"network":"tcp"}`}}
		svc := &Service{nodes: repo, pool: stubXUIPool{c: &stubXUIClient{}}}
		svc.SetInboundEngine(engineOf(map[int64]domain.NodeCoreEngine{7: c.engine}))
		err := svc.UpdateInboundConfig(context.Background(), 1, spec)
		var coded *domain.CodedValidationError
		if c.code == "" {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
		} else if !errors.As(err, &coded) || coded.Code != c.code || repo.updateCfg != nil {
			t.Errorf("%s: err = %v, written %v", c.name, err, repo.updateCfg)
		}
	}
	// Not knowing the engine must not read as "nothing to refuse".
	repo := &captureNodeRepo{node: &domain.Node{ID: 1, PanelID: 7, DesiredProtocol: "vless"}}
	svc := &Service{nodes: repo, pool: stubXUIPool{c: &stubXUIClient{}}}
	boom := errors.New("read failed")
	svc.SetInboundEngine(func(context.Context, int64) (domain.NodeCoreEngine, error) { return "", boom })
	if err := svc.UpdateInboundConfig(context.Background(), 1, spec); !errors.Is(err, boom) || repo.updateCfg != nil {
		t.Errorf("failed engine read: err = %v, written %v", err, repo.updateCfg)
	}
}

func TestCreatingRefusesWhatTheNodesCoreCannotRun(t *testing.T) {
	ctx := context.Background()
	env := newTunnelEnv(t, nil)
	env.svc.SetInboundEngine(engineOf(map[int64]domain.NodeCoreEngine{7: domain.NodeCoreXray, 9: domain.NodeCoreXray}))
	var coded *domain.CodedValidationError

	n, spec, opts := setupDraft()
	spec.StreamSettings = strings.Replace(spec.StreamSettings, `"tcp"`, `"ws"`, 1)
	if _, err := env.svc.SetupInbound(ctx, n, spec, opts, true); !errors.As(err, &coded) || coded.Code != domain.CodeInboundRealityNetwork {
		t.Errorf("setup: err = %v", err)
	}
	n, spec, _ = setupDraft()
	n.Relays, n.HideDirect = nil, false
	spec.Protocol = "hysteria2"
	if err := env.svc.CreateInbound(ctx, n, spec); !errors.As(err, &coded) || coded.Code != domain.CodeInboundProtocolUnsupported || n.ID != 0 {
		t.Errorf("create: id %d, err = %v", n.ID, err)
	}
}

// A listener made on a sing-box entry must be one sing-box runs: it takes no
// sniffing document, which both a fresh listener and a copied one carry.
func TestTunnelListenerOnASingBoxEntryHasNoSniffing(t *testing.T) {
	ctx := context.Background()
	engines := engineOf(map[int64]domain.NodeCoreEngine{7: domain.NodeCoreSingBox, 9: domain.NodeCoreSingBox})
	for name, landing := range map[string]func(*domain.Node){
		"copied": func(n *domain.Node) { n.Sniffing = defaultTunnelSniffing },
		"fresh":  func(n *domain.Node) { n.DesiredProtocol, n.StreamSettings, n.Flow = "vmess", `{"network":"tcp"}`, "" },
	} {
		env := newTunnelEnv(t, landing)
		env.svc.SetInboundEngine(engines)
		n := env.landing(t)
		n.Relays = append(n.Relays, tunnelLine(9, 24443))
		if err := env.svc.UpdateMetadata(ctx, n); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		child := env.repo.child(1, env.landing(t).Relays[0].ID)
		if child == nil || child.Sniffing != "{}" {
			t.Fatalf("%s: listener %+v", name, child)
		}
	}
	env := newTunnelEnv(t, nil)
	env.svc.SetTunnelLinks(&setupLinks{})
	env.svc.SetInboundEngine(engines)
	n, spec, opts := setupDraft()
	plan, err := env.svc.SetupInbound(ctx, n, spec, opts, true)
	if err != nil {
		t.Fatal(err)
	}
	n, spec, opts = setupDraft()
	opts.Confirm = plan.Token
	if _, err := env.svc.SetupInbound(ctx, n, spec, opts, false); err != nil {
		t.Fatal(err)
	}
}

// A listener that was already refused can still be moved or renamed: the edit
// is not what is wrong with it.
func TestTunnelListenerEditIsNotBlockedByWhatWasAlreadyWrong(t *testing.T) {
	env := newTunnelEnv(t, nil)
	line := env.addTunnel(t, 24443)
	child := env.repo.child(1, line)
	bad := *child
	bad.StreamSettings = strings.Replace(bad.StreamSettings, `"tcp"`, `"ws"`, 1)
	if err := env.repo.UpdateInboundConfig(context.Background(), &bad); err != nil {
		t.Fatal(err)
	}
	env.svc.SetInboundEngine(engineOf(map[int64]domain.NodeCoreEngine{9: domain.NodeCoreXray}))
	spec := ports.InboundSpec{Protocol: "vless", Port: 24443, Remark: "renamed", Enable: true, Settings: bad.InboundSettings, StreamSettings: bad.StreamSettings}
	if err := env.svc.updateInboundConfigLocked(context.Background(), child.ID, spec); err != nil {
		t.Errorf("an unrelated edit: %v", err)
	}
	spec.StreamSettings = `{"network":"quic"}`
	var coded *domain.CodedValidationError
	if err := env.svc.updateInboundConfigLocked(context.Background(), child.ID, spec); !errors.As(err, &coded) {
		t.Errorf("another refused transport: err = %v", err)
	}
}

// A re-copy the entry's core refuses changes nothing, the listener's flow
// included, and the preview says so before anything is confirmed.
func TestTunnelSyncChecksTheCoreBeforeWriting(t *testing.T) {
	ctx := context.Background()
	env := newTunnelEnv(t, nil)
	line := env.addTunnel(t, 24443)
	landing := env.landing(t)
	landing.StreamSettings, landing.Flow = strings.Replace(landing.StreamSettings, `"tcp"`, `"xhttp"`, 1), ""
	if err := env.repo.UpdateInboundConfig(ctx, landing); err != nil {
		t.Fatal(err)
	}
	if err := env.repo.UpdateMetadata(ctx, landing); err != nil {
		t.Fatal(err)
	}
	before := *env.repo.child(1, line)
	env.svc.SetInboundEngine(engineOf(map[int64]domain.NodeCoreEngine{9: domain.NodeCoreSingBox}))
	var coded *domain.CodedValidationError
	if _, err := env.svc.PreviewTunnelSync(ctx, 1, line); !errors.As(err, &coded) || coded.Code != domain.CodeInboundNetworkUnsupported {
		t.Errorf("preview: err = %v", err)
	}
	if _, err := env.svc.SyncTunnelFromLanding(ctx, 1, line); !errors.As(err, &coded) {
		t.Errorf("sync: err = %v", err)
	}
	if after := env.repo.child(1, line); after.Flow != before.Flow || after.StreamSettings != before.StreamSettings {
		t.Errorf("listener changed: flow %q -> %q", before.Flow, after.Flow)
	}
}
