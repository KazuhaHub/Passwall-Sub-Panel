package health

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

// --- pure logic: isUDPProtocol ----------------------------------------------

func TestIsUDPProtocol(t *testing.T) {
	for _, p := range []string{"hysteria2", "Hysteria2", "hy2", "hysteria"} {
		if !isUDPProtocol(p) {
			t.Fatalf("isUDPProtocol(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"vless", "vmess", "trojan", "shadowsocks", ""} {
		if isUDPProtocol(p) {
			t.Fatalf("isUDPProtocol(%q) = true, want false", p)
		}
	}
}

// --- integration: CheckOnce orchestration ----------------------------------

type fakeNodeRepo struct {
	nodes   []*domain.Node
	updates []*domain.Node
}

func (r *fakeNodeRepo) List(ctx context.Context) ([]*domain.Node, error) {
	return r.nodes, nil
}
func (r *fakeNodeRepo) ListEnabled(ctx context.Context) ([]*domain.Node, error) {
	out := []*domain.Node{}
	for _, n := range r.nodes {
		if n.Enabled {
			out = append(out, n)
		}
	}
	return out, nil
}
func (r *fakeNodeRepo) ListPaged(ctx context.Context, _ ports.Pagination) ([]*domain.Node, int64, error) {
	return r.nodes, int64(len(r.nodes)), nil
}
func (r *fakeNodeRepo) GetByID(ctx context.Context, id int64) (*domain.Node, error) {
	for _, n := range r.nodes {
		if n.ID == id {
			return n, nil
		}
	}
	return nil, domain.ErrNotFound
}
func (r *fakeNodeRepo) GetByPanelInbound(ctx context.Context, panelID int64, inboundID int) (*domain.Node, error) {
	return nil, domain.ErrNotFound
}
func (r *fakeNodeRepo) Update(ctx context.Context, n *domain.Node) error {
	cp := *n
	r.updates = append(r.updates, &cp)
	return nil
}
func (r *fakeNodeRepo) UpdateMetadata(ctx context.Context, n *domain.Node) error {
	cp := *n
	r.updates = append(r.updates, &cp)
	return nil
}
func (r *fakeNodeRepo) UpdateHealth(ctx context.Context, n *domain.Node) error {
	cp := *n
	r.updates = append(r.updates, &cp)
	return nil
}
func (r *fakeNodeRepo) UpdateTrafficCounters(ctx context.Context, n *domain.Node) error { return nil }
func (r *fakeNodeRepo) BatchUpdateTrafficCounters(ctx context.Context, nodes []*domain.Node) error {
	return nil
}
func (r *fakeNodeRepo) UpdateInboundConfig(ctx context.Context, n *domain.Node) error { return nil }
func (r *fakeNodeRepo) UpdateObservedEndpoint(context.Context, int64, domain.NodeObservedEndpoint) error {
	return nil
}
func (r *fakeNodeRepo) ConfirmAppliedConfig(context.Context, int64, int64, domain.NodeConfigIntent) (bool, error) {
	return false, nil
}
func (r *fakeNodeRepo) UpdateEnabled(ctx context.Context, id int64, enabled bool) error { return nil }
func (r *fakeNodeRepo) UpdateCertBinding(_ context.Context, _ int64, _ domain.CertSource, _ int64) error {
	return nil
}
func (r *fakeNodeRepo) ListByCertID(_ context.Context, _ int64) ([]*domain.Node, error) {
	return nil, nil
}
func (r *fakeNodeRepo) Create(ctx context.Context, n *domain.Node) error { return nil }
func (r *fakeNodeRepo) Delete(ctx context.Context, id int64) error       { return nil }
func (r *fakeNodeRepo) ApplySubscriptionOrder(ctx context.Context, w ports.SubscriptionOrderWrite) error {
	return nil
}
func (r *fakeNodeRepo) BatchUpdateSortOrder(ctx context.Context, updates []ports.NodeSortUpdate) error {
	return nil
}

// newWithProbe builds a Service with an injected probe that records the
// (network, host, port) it was called with and returns the given error.
//
// v3.5: Service no longer takes a pool — port/protocol come from the Node row
// itself (written by the inbound write-through paths and aligned by reconcile
// axis A), so tests just set them on the node directly.
func newWithProbe(repo ports.NodeRepo, ret error) (*Service, *[]string) {
	calls := &[]string{}
	s := New(repo)
	s.probe = func(_ context.Context, network, host string, port int) error {
		*calls = append(*calls, network+" "+host+":"+strconv.Itoa(port))
		return ret
	}
	return s, calls
}

func TestCheckOnce_PortOpen_Up(t *testing.T) {
	repo := &fakeNodeRepo{nodes: []*domain.Node{
		{ID: 1, PanelID: 10, InboundID: 1, Enabled: true, ServerAddress: "a.example", DesiredPort: 443, DesiredProtocol: "vless"},
	}}
	s, calls := newWithProbe(repo, nil)
	if err := s.CheckOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(repo.updates) != 1 || repo.updates[0].HealthState != domain.NodeHealthOK {
		t.Fatalf("want one OK update, got %+v", repo.updates)
	}
	if repo.updates[0].HealthCheckedAt == nil {
		t.Fatal("HealthCheckedAt must be stamped every pass")
	}
	if repo.updates[0].DesiredPort != 443 {
		t.Fatalf("desired port not preserved through persist: got %d, want 443", repo.updates[0].DesiredPort)
	}
	if len(*calls) != 1 || (*calls)[0] != "tcp a.example:443" {
		t.Fatalf("probe calls = %v, want one tcp a.example:443", *calls)
	}
}

func TestCheckOnce_PortClosed_Down(t *testing.T) {
	repo := &fakeNodeRepo{nodes: []*domain.Node{
		{ID: 1, PanelID: 10, InboundID: 1, Enabled: true, ServerAddress: "a.example", DesiredPort: 443, DesiredProtocol: "vless"},
	}}
	s, _ := newWithProbe(repo, errors.New("connection refused"))
	if err := s.CheckOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(repo.updates) != 1 || repo.updates[0].HealthState != domain.NodeHealthUnreachable {
		t.Fatalf("want one unreachable update, got %+v", repo.updates)
	}
}

func TestCheckOnce_UDPProtocolProbedWithUDP(t *testing.T) {
	repo := &fakeNodeRepo{nodes: []*domain.Node{
		{ID: 1, PanelID: 10, InboundID: 1, Enabled: true, ServerAddress: "h.example", DesiredPort: 8443, DesiredProtocol: "hysteria2"},
	}}
	s, calls := newWithProbe(repo, nil)
	if err := s.CheckOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || (*calls)[0] != "udp h.example:8443" {
		t.Fatalf("hysteria2 must be probed over udp; calls = %v", *calls)
	}
}

func TestCheckOnce_RelayHealthIncludesEnabledLines(t *testing.T) {
	repo := &fakeNodeRepo{nodes: []*domain.Node{{
		ID: 1, Enabled: true, ServerAddress: "landing.example", DesiredPort: 443, DesiredProtocol: "vless",
		Relays: []domain.RelayLine{
			{Name: "good", Address: "good.relay", Port: 8443, Enabled: true},
			{Name: "bad", Address: "bad.relay", Port: 0, Enabled: true},
			{Name: "off", Address: "off.relay", Port: 9443, Enabled: false},
		},
	}}}
	s := New(repo)
	var mu sync.Mutex
	calls := []string{}
	s.probe = func(_ context.Context, network, host string, port int) error {
		mu.Lock()
		calls = append(calls, network+" "+host+":"+strconv.Itoa(port))
		mu.Unlock()
		if host == "bad.relay" {
			return errors.New("connection refused")
		}
		return nil
	}
	if err := s.CheckOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(repo.updates) != 1 {
		t.Fatalf("updates = %d, want 1", len(repo.updates))
	}
	got := repo.updates[0]
	if len(got.RelayHealth) != 2 {
		t.Fatalf("relay health = %#v, want two enabled lines", got.RelayHealth)
	}
	if got.RelayHealth[0].State != domain.NodeHealthOK || got.RelayHealth[0].Port != 8443 {
		t.Fatalf("first relay health = %#v", got.RelayHealth[0])
	}
	if got.RelayHealth[1].State != domain.NodeHealthUnreachable || got.RelayHealth[1].Port != 443 {
		t.Fatalf("second relay health = %#v", got.RelayHealth[1])
	}
	if len(calls) != 3 { // landing + two enabled relays; disabled line skipped
		t.Fatalf("probe calls = %v", calls)
	}
}

// A tunnel line is served by its hidden listener node, so that listener's port
// and protocol are what users dial; the landing's own are not involved.
func TestCheckOnce_TunnelLineProbesItsListener(t *testing.T) {
	const relayAddr = "entry.example"
	line := func(child *domain.Node) domain.RelayLine {
		return domain.RelayLine{ID: "l1", Address: relayAddr, Enabled: true,
			Mode: domain.RelayModeTunnel, EntryPanelID: 20, TunnelNodeID: 2, TunnelNode: child, ManagedReady: child != nil}
	}
	listener := &domain.Node{ID: 2, ParentNodeID: 1, ParentLineID: "l1", DesiredPort: 18443, DesiredProtocol: "vless"}
	udpListener := &domain.Node{ID: 2, ParentNodeID: 1, ParentLineID: "l1", DesiredPort: 18443, DesiredProtocol: "hysteria2"}
	cases := []struct {
		name         string
		landingPort  int
		landingProto string
		relay        domain.RelayLine
		wantCall     string // "" = the relay must not be probed
		wantPort     int
		wantState    domain.NodeHealthState
	}{
		{"listener port differs from landing", 443, "vless", line(listener), "tcp entry.example:18443", 18443, domain.NodeHealthOK},
		{"listener protocol differs from landing", 443, "hysteria2", line(listener), "tcp entry.example:18443", 18443, domain.NodeHealthOK},
		{"UDP listener under a TCP landing", 443, "vless", line(udpListener), "udp entry.example:18443", 18443, domain.NodeHealthOK},
		{"landing port unknown", 0, "vless", line(listener), "tcp entry.example:18443", 18443, domain.NodeHealthOK},
		{"listener missing", 443, "vless", line(nil), "", 0, domain.NodeHealthUnreachable},
		{"direct relay with its own port", 443, "vless", domain.RelayLine{Address: relayAddr, Port: 8443, Enabled: true}, "tcp entry.example:8443", 8443, domain.NodeHealthOK},
		{"direct relay reusing the landing port", 443, "hysteria2", domain.RelayLine{Address: relayAddr, Enabled: true}, "udp entry.example:443", 443, domain.NodeHealthOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &fakeNodeRepo{nodes: []*domain.Node{{
				ID: 1, Enabled: true, ServerAddress: "landing.example", DesiredPort: tc.landingPort,
				DesiredProtocol: tc.landingProto,
				// The second line keeps the node's relays probed even when the first
				// is not publishable (its listener is gone).
				Relays: []domain.RelayLine{tc.relay, {Address: "other.example", Port: 9443, Enabled: true}},
			}}}
			s := New(repo)
			var mu sync.Mutex
			var relayCalls []string
			s.probe = func(_ context.Context, network, host string, port int) error {
				if host == relayAddr {
					mu.Lock()
					defer mu.Unlock()
					relayCalls = append(relayCalls, network+" "+host+":"+strconv.Itoa(port))
				}
				return nil
			}
			if err := s.CheckOnce(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(relayCalls, ","); got != tc.wantCall {
				t.Errorf("relay probes = %q, want %q", got, tc.wantCall)
			}
			got := repo.updates[0].RelayHealth
			if len(got) != 2 || got[0].Port != tc.wantPort || got[0].State != tc.wantState {
				t.Errorf("relay health = %+v, want port %d state %q", got, tc.wantPort, tc.wantState)
			}
		})
	}
}

// Pre-v3.5 row (or freshly imported node before reconcile backfills) with no
// captured port: must not probe, surfaces as Unreachable so the UI doesn't
// show a stale green dot. The "panel_unreachable" attribution and the
// "inbound_missing" detection both moved out of health in v3.5 — health is now
// pure data-plane reachability, and 3X-UI inbound existence is reconcile §9.4.3
// #6's job.
func TestCheckOnce_NoPortInRow_Unreachable(t *testing.T) {
	repo := &fakeNodeRepo{nodes: []*domain.Node{
		{ID: 1, PanelID: 10, InboundID: 1, Enabled: true, ServerAddress: "a.example"}, // Port 0
	}}
	s, calls := newWithProbe(repo, nil)
	if err := s.CheckOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 0 {
		t.Fatalf("must not probe without a known port; calls = %v", *calls)
	}
	if len(repo.updates) != 1 || repo.updates[0].HealthState != domain.NodeHealthUnreachable {
		t.Fatalf("want unreachable, got %+v", repo.updates)
	}
}

func TestCheckOnce_DisabledNodesSkipped(t *testing.T) {
	repo := &fakeNodeRepo{nodes: []*domain.Node{
		{ID: 1, PanelID: 10, InboundID: 1, Enabled: false, DesiredPort: 443, DesiredProtocol: "vless", HealthState: domain.NodeHealthOK},
	}}
	s, _ := newWithProbe(repo, nil)
	if err := s.CheckOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(repo.updates) != 0 {
		t.Fatalf("disabled node was probed (%d updates); admin took it out of rotation deliberately", len(repo.updates))
	}
}

// Sanity: Loop respects ctx cancellation promptly.
func TestLoopReturnsOnCancel(t *testing.T) {
	repo := &fakeNodeRepo{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already done before Loop starts
	done := make(chan struct{})
	go func() {
		New(repo).Loop(ctx, 1*time.Hour)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Loop did not return after ctx cancellation")
	}
}

// --- ADR 0045 §5: per-address-family probes ---------------------------------

// probeLog is a probe double that records calls and fails for hosts in failHost
// (a map host → error) so family tests can tell v4 and v6 apart.
func familyService(repo ports.NodeRepo, fail map[string]error, egress func(context.Context) (bool, string)) (*Service, *[]string, *int) {
	calls := &[]string{}
	egressCalls := new(int)
	var mu sync.Mutex
	s := New(repo)
	s.probe = func(_ context.Context, network, host string, port int) error {
		mu.Lock()
		*calls = append(*calls, network+" "+host+":"+strconv.Itoa(port))
		mu.Unlock()
		return fail[host]
	}
	s.v6Egress = func(ctx context.Context) (bool, string) {
		*egressCalls++
		return egress(ctx)
	}
	return s, calls, egressCalls
}

func dualNode(id int64) *domain.Node {
	return &domain.Node{ID: id, Enabled: true, ServerAddress: "a.example", DesiredPort: 443, DesiredProtocol: "vless",
		AddressV4: "203.0.113.5", AddressV6: "2001:db8::5"}
}

func TestCheckOnce_FamilyProbes_BothFamiliesWithEgress(t *testing.T) {
	repo := &fakeNodeRepo{nodes: []*domain.Node{dualNode(1)}}
	s, calls, _ := familyService(repo, map[string]error{"2001:db8::5": errors.New("refused")},
		func(context.Context) (bool, string) { return true, "" })
	if err := s.CheckOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := repo.updates[0]
	if got.HealthState != domain.NodeHealthOK || got.HealthDetail != "" {
		t.Fatalf("a failing family must not touch the main verdict: %q %q", got.HealthState, got.HealthDetail)
	}
	if len(got.FamilyHealth) != 2 {
		t.Fatalf("family health = %#v", got.FamilyHealth)
	}
	v4, v6 := got.FamilyHealth[0], got.FamilyHealth[1]
	if v4.Family != "v4" || v4.Address != "203.0.113.5" || v4.Port != 443 || v4.State != domain.NodeHealthOK || v4.CheckedAt == nil {
		t.Fatalf("v4 = %#v", v4)
	}
	if v6.Family != "v6" || v6.State != domain.NodeHealthUnreachable || !strings.Contains(v6.Detail, "refused") {
		t.Fatalf("v6 = %#v", v6)
	}
	if len(*calls) != 3 {
		t.Fatalf("probe calls = %v, want direct + v4 + v6", *calls)
	}
}

func TestCheckOnce_FamilyProbes_NoV6EgressIsNotProbed(t *testing.T) {
	repo := &fakeNodeRepo{nodes: []*domain.Node{dualNode(1), dualNode(2)}}
	s, calls, egressCalls := familyService(repo, nil,
		func(context.Context) (bool, string) { return false, "no route" })
	if err := s.CheckOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if *egressCalls != 1 {
		t.Fatalf("egress detection must run once per pass, ran %d times", *egressCalls)
	}
	for _, c := range *calls {
		if strings.Contains(c, "2001:db8") {
			t.Fatalf("v6 must not be dialled without egress: %v", *calls)
		}
	}
	for _, u := range repo.updates {
		v6 := u.FamilyHealth[1]
		if v6.State != domain.NodeHealthNotProbed || !strings.Contains(v6.Detail, "no IPv6 egress") || v6.CheckedAt == nil {
			t.Fatalf("v6 = %#v", v6)
		}
		if u.FamilyHealth[0].State != domain.NodeHealthOK {
			t.Fatalf("v4 must still be probed: %#v", u.FamilyHealth[0])
		}
		if u.HealthState != domain.NodeHealthOK {
			t.Fatalf("main state changed: %q", u.HealthState)
		}
	}
}

func TestCheckOnce_FamilyProbes_EgressDetectionLazy(t *testing.T) {
	n := dualNode(1)
	n.AddressV6 = ""
	repo := &fakeNodeRepo{nodes: []*domain.Node{n}}
	s, _, egressCalls := familyService(repo, nil, func(context.Context) (bool, string) { return true, "" })
	if err := s.CheckOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if *egressCalls != 0 {
		t.Fatalf("egress detection ran with no v6 address anywhere (%d)", *egressCalls)
	}
	if fh := repo.updates[0].FamilyHealth; len(fh) != 1 || fh[0].Family != "v4" {
		t.Fatalf("family health = %#v", fh)
	}
}

func TestCheckOnce_FamilyProbes_NoFamilyAddressesLeavesNothing(t *testing.T) {
	n := dualNode(1)
	n.AddressV4, n.AddressV6 = "", ""
	repo := &fakeNodeRepo{nodes: []*domain.Node{n}}
	s, calls, _ := familyService(repo, nil, func(context.Context) (bool, string) { return true, "" })
	if err := s.CheckOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(repo.updates[0].FamilyHealth) != 0 || len(*calls) != 1 {
		t.Fatalf("unchanged behaviour broken: %#v calls=%v", repo.updates[0].FamilyHealth, *calls)
	}
}

func TestCheckOnce_FamilyProbes_UDPNetworkAndInconclusive(t *testing.T) {
	n := dualNode(1)
	n.DesiredProtocol = "hysteria2"
	repo := &fakeNodeRepo{nodes: []*domain.Node{n}}
	s, calls, _ := familyService(repo, map[string]error{"203.0.113.5": errProbeInconclusive},
		func(context.Context) (bool, string) { return true, "" })
	if err := s.CheckOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fh := repo.updates[0].FamilyHealth; fh[0].State != domain.NodeHealthInconclusive || fh[1].State != domain.NodeHealthOK {
		t.Fatalf("family health = %#v", fh)
	}
	if fh := repo.updates[0].FamilyHealth[0]; !strings.Contains(fh.Detail, "cannot distinguish") {
		t.Fatalf("an inconclusive family probe must explain itself like the direct one: %q", fh.Detail)
	}
	for _, c := range *calls {
		if !strings.HasPrefix(c, "udp ") {
			t.Fatalf("family probes must use the direct network choice: %v", *calls)
		}
	}
}

func TestCheckOnce_FamilyProbes_NoKnownPortSkipsFamilies(t *testing.T) {
	n := dualNode(1)
	n.DesiredPort = 0
	repo := &fakeNodeRepo{nodes: []*domain.Node{n}}
	s, calls, _ := familyService(repo, nil, func(context.Context) (bool, string) { return true, "" })
	if err := s.CheckOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(repo.updates[0].FamilyHealth) != 0 || len(*calls) != 0 {
		t.Fatalf("no port → no family probes: %#v %v", repo.updates[0].FamilyHealth, *calls)
	}
}

func TestDetectV6Egress(t *testing.T) {
	var tried []string
	ok, _ := detectV6Egress(context.Background(), func(_ context.Context, addr string) error {
		tried = append(tried, addr)
		if len(tried) == 1 {
			return errors.New("unreachable")
		}
		return nil
	})
	if !ok || len(tried) != 2 || tried[0] != "[2606:4700:4700::1111]:443" || tried[1] != "[2001:4860:4860::8888]:443" {
		t.Fatalf("ok=%v tried=%v", ok, tried)
	}
	ok, reason := detectV6Egress(context.Background(), func(context.Context, string) error { return errors.New("no route") })
	if ok || reason == "" {
		t.Fatalf("all anchors failing must report no egress with a reason: %v %q", ok, reason)
	}
}
