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

type enableStub struct{ *stubXUIClient }

func (enableStub) SetInboundEnable(context.Context, int, bool) error { return nil }

func visionNode(network string, flow string) *domain.Node {
	return &domain.Node{ID: 1, PanelID: 7, InboundID: 1, DisplayName: "JP", ServerAddress: "jp.example.com", Region: "JP", Kind: domain.NodeKindReal,
		DesiredProtocol: "vless", DesiredPort: 443, Flow: flow, StreamSettings: `{"network":"` + network + `"}`, Enabled: true}
}

func visionSpec(network string, port int) ports.InboundSpec {
	return ports.InboundSpec{Protocol: "vless", Port: port, Settings: `{}`, StreamSettings: `{"network":"` + network + `"}`}
}

func visionService(n *domain.Node) (*Service, *memNodes) {
	repo := newMemNodes(n)
	svc := &Service{nodes: repo, pool: stubXUIPool{c: &stubXUIClient{}}}
	svc.SetInboundEngine(engineOf(map[int64]domain.NodeCoreEngine{7: domain.NodeCoreXray}))
	return svc, repo
}

func isFlowRefusal(err error) bool {
	var coded *domain.CodedValidationError
	return errors.As(err, &coded) && coded.Code == domain.CodeInboundFlowNetwork
}

func TestMovingAVisionInboundOffTCPIsRefusedUnlessTheFlowGoes(t *testing.T) {
	ctx := context.Background()
	svc, repo := visionService(visionNode("tcp", "xtls-rprx-vision"))
	if err := svc.UpdateInboundConfig(ctx, 1, visionSpec("xhttp", 443)); !isFlowRefusal(err) {
		t.Fatalf("err = %v", err)
	}
	// The form removes the flow with the same save.
	if err := svc.UpdateInboundConfigWithoutFlow(ctx, 1, visionSpec("xhttp", 443)); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetByID(ctx, 1); got.Flow != "" || !strings.Contains(got.StreamSettings, "xhttp") {
		t.Fatalf("stored flow %q, stream %s", got.Flow, got.StreamSettings)
	}
}

func TestAStoredVisionInboundOffTCPStillTakesUnrelatedEdits(t *testing.T) {
	ctx := context.Background()
	svc, repo := visionService(visionNode("xhttp", "xtls-rprx-vision"))
	svc.pool = stubXUIPool{c: enableStub{&stubXUIClient{}}}
	if err := svc.UpdateInboundConfig(ctx, 1, visionSpec("xhttp", 8443)); err != nil {
		t.Errorf("port: %v", err)
	}
	n, _ := repo.GetByID(ctx, 1)
	n.DisplayName = "renamed"
	if err := svc.UpdateMetadata(ctx, n); err != nil {
		t.Errorf("rename: %v", err)
	}
	if err := svc.SetEnabled(ctx, 1, false); err != nil {
		t.Errorf("enable: %v", err)
	}
	// Another transport that cannot carry it is a new mistake.
	if err := svc.UpdateInboundConfig(ctx, 1, visionSpec("grpc", 8443)); !isFlowRefusal(err) {
		t.Errorf("another transport: %v", err)
	}
}

func TestVisionIsNotAddedToAnInboundOffTCP(t *testing.T) {
	ctx := context.Background()
	svc, repo := visionService(visionNode("grpc", ""))
	n, _ := repo.GetByID(ctx, 1)
	n.Flow = "xtls-rprx-vision"
	if err := svc.UpdateMetadata(ctx, n); !isFlowRefusal(err) {
		t.Errorf("err = %v", err)
	}
	if got, _ := repo.GetByID(ctx, 1); got.Flow != "" {
		t.Errorf("stored flow %q", got.Flow)
	}
}

// The re-copy brings the landing's flow with its transport, so it is judged
// with the flow it will have, not the one the listener has now.
func TestTunnelSyncToAFlowlessXHTTPLandingIsNotRefused(t *testing.T) {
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
	env.svc.SetInboundEngine(engineOf(map[int64]domain.NodeCoreEngine{9: domain.NodeCoreXray}))
	if _, err := env.svc.PreviewTunnelSync(ctx, 1, line); err != nil {
		t.Errorf("preview: %v", err)
	}
}
