package nodesync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	nodeprotocol "github.com/KazuhaHub/passwall-protocol/protocol"

	"github.com/KazuhaHub/passwall-sub-panel/internal/adapters/sqlstore"
	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/corefixtures"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

type grantCarryFixture struct {
	ctx    context.Context
	repos  ports.Repos
	agent  *domain.NodeAgent
	client *domain.PSPClient
	now    time.Time
	limit  int64
}

func newGrantCarryFixture(t *testing.T) *grantCarryFixture {
	t.Helper()
	ctx := context.Background()
	repos := sqlstore.NewRepos(openMigratedTestDB(t))
	limit := int64(1_000)
	user := &domain.User{
		UPN: "carry@example.test", Email: "carry@example.test",
		SSOProvider: domain.SSOProviderLocal, SSOSubject: "carry@example.test",
		Role: domain.RoleUser, SubToken: "carry-sub-token", UUID: "22222222-2222-4222-8222-222222222222",
		Limits:             domain.LimitOverrides{TrafficLimitBytes: &limit},
		TrafficResetPeriod: domain.ResetMonthly, Enabled: true,
	}
	if err := repos.User.Create(ctx, user); err != nil {
		t.Fatal(err)
	}
	node := &domain.Node{
		PanelID: 9, InboundID: 1, DisplayName: "native", ServerAddress: "node.example.test",
		DesiredProtocol: "vless", DesiredPort: 443, InboundListen: "0.0.0.0",
		InboundRemark: "native", InboundSettings: `{}`, StreamSettings: `{}`,
		Sniffing: `{}`, Allocate: `{}`, Region: "CA", Enabled: true,
	}
	if err := repos.Node.Create(ctx, node); err != nil {
		t.Fatal(err)
	}
	client := &domain.PSPClient{
		UserID: user.ID, PanelID: 9, Email: "carry@psp.local",
		UUID: user.UUID, Password: "secret", DesiredEnable: true, DesiredMinted: true,
	}
	id, err := repos.PSPClient.Create(ctx, client)
	if err != nil {
		t.Fatal(err)
	}
	client.ID = id
	if err := repos.PSPClient.SetInbounds(ctx, client.ID, []domain.PSPClientInbound{{
		ClientID: client.ID, NodeID: node.ID, State: domain.ClientApplyPending,
	}}); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("credential"))
	agent := &domain.NodeAgent{
		AgentID: "agt_carry", PanelID: 9, Epoch: 1,
		CredentialSHA256:  hex.EncodeToString(digest[:]),
		DesiredCoreEngine: domain.NodeCoreXray, DesiredCoreVersion: "26.6.27",
	}
	if err := repos.NodeAgent.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	if err := repos.Settings.Save(ctx, ports.UISettings{NodePollSeconds: 15, FullReportSeconds: 45}); err != nil {
		t.Fatal(err)
	}
	return &grantCarryFixture{
		ctx: ctx, repos: repos, agent: agent, client: client, limit: limit,
		now: time.Date(2026, time.September, 10, 12, 0, 0, 0, time.UTC),
	}
}

// service builds a Service over the shared repos. A second call models a panel
// restart: every durable row survives, the in-memory full-report cache does not.
func (f *grantCarryFixture) service(t *testing.T) *Service {
	t.Helper()
	service, err := New(Options{CoreCatalog: corefixtures.Static{},
		Desired: f.repos.NativeDesired, Agents: f.repos.NodeAgent, Issues: f.repos.NodeAgentIssue,
		Tasks: f.repos.NodeAgentTask, Users: f.repos.User, Clients: f.repos.PSPClient,
		Nodes: f.repos.Node, Settings: f.repos.ScopedSettings,
		Now: func() time.Time { return f.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func (f *grantCarryFixture) report(partial bool, counters ...nodeprotocol.ClientCounters) nodeprotocol.NodeReport {
	return nodeprotocol.NodeReport{
		AgentID: f.agent.AgentID, ProtocolVersion: nodeprotocol.ProtocolVersion1,
		ReportedAtMS: f.now.UnixMilli(), Have: emptyProtocolHave(), Partial: partial, Clients: counters,
	}
}

// A panel restart drops the in-memory full report, and the next report is often
// a partial heartbeat. The grant the node already enforces must be re-sent as
// it was: minting 0/0 instead would close every limited client on the node
// until a full report round-trips.
func TestPartialReportAfterRestartCarriesThePreviousGrant(t *testing.T) {
	f := newGrantCarryFixture(t)
	before := f.service(t)
	counter := nodeprotocol.ClientCounters{
		Key: nodeprotocol.NewClientKey(f.client.ID), Present: true,
		UpBytes: 70, DownBytes: 80, CounterEpoch: 1, Gate: nodeprotocol.GateUnconfigured,
	}
	granted, err := before.Sync(f.ctx, f.report(false, counter))
	if err != nil {
		t.Fatal(err)
	}
	entry := granted.Directives.Body.Quota[0]
	if entry.BaselineBytes != 150 || entry.HeadroomBytes == nil || *entry.HeadroomBytes != f.limit {
		t.Fatalf("full report did not mint a real grant: %+v", entry)
	}

	f.now = f.now.Add(time.Second)
	restarted := f.service(t)
	after, err := restarted.Sync(f.ctx, f.report(true))
	if err != nil {
		t.Fatal(err)
	}
	if !after.Envelope.WantFullReport {
		t.Fatalf("a partial report without a cached full one must ask for a full report: %+v", after.Envelope)
	}
	carried := after.Directives.Body.Quota[0]
	if carried.BaselineBytes != 150 || carried.HeadroomBytes == nil || *carried.HeadroomBytes != f.limit {
		t.Fatalf("restart replaced the enforced grant instead of carrying it: %+v", carried)
	}
}

// First installation has no previous grant to carry, and it must stay closed:
// the node reports a counter only after it has one, and the grant is minted
// from that counter.
func TestFirstInstallationWithoutPreviousGrantStaysClosed(t *testing.T) {
	f := newGrantCarryFixture(t)
	response, err := f.service(t).Sync(f.ctx, f.report(true))
	if err != nil {
		t.Fatal(err)
	}
	entry := response.Directives.Body.Quota[0]
	if entry.BaselineBytes != 0 || entry.HeadroomBytes == nil || *entry.HeadroomBytes != 0 {
		t.Fatalf("first installation must mint a closed 0/0 entry: %+v", entry)
	}
	if !response.Envelope.WantFullReport {
		t.Fatalf("first installation must ask for a full report: %+v", response.Envelope)
	}
}

// directiveCarryCase builds the state of a restarted panel: no cached full
// report, a previous directives body in the stream row, and a partial report.
type directiveCarryCase struct {
	user     *domain.User
	node     *domain.Node
	settings emergencyDirectiveSettings
	previous *nodeprotocol.QuotaEntry
	stream   []byte
}

func (c directiveCarryCase) service() (*Service, *domain.NodeAgent, *domain.PSPClient) {
	client := &domain.PSPClient{ID: 11, UserID: c.user.ID, PanelID: 9, NodeID: 3, LineID: domain.DirectLineID}
	agent := &domain.NodeAgent{AgentID: "agt_carry_direct", PanelID: 9}
	agents := emergencyDirectiveAgents{agent: agent}
	body := c.stream
	if body == nil && c.previous != nil {
		body, _ = json.Marshal(nodeprotocol.DirectivesBody{Quota: []nodeprotocol.QuotaEntry{*c.previous}})
	}
	if body != nil {
		agents.stream = &domain.NodeAgentStream{AgentID: agent.AgentID, Stream: domain.NodeAgentStreamDirectives, DesiredBody: body}
	}
	return &Service{
		users: emergencyDirectiveUsers{user: c.user}, clients: emergencyDirectiveClients{client: client},
		agents: agents, settings: c.settings,
		reports: make(map[string]receivedFullReport), anchors: make(map[int64]nodeprotocol.ClientCounters),
		grants: make(map[string]map[nodeprotocol.ClientKey]int64),
	}, agent, client
}

func (c directiveCarryCase) run(t *testing.T, now time.Time) nodeprotocol.QuotaEntry {
	t.Helper()
	service, agent, client := c.service()
	return c.runOn(t, service, agent, client, now)
}

func (c directiveCarryCase) runOn(t *testing.T, service *Service, agent *domain.NodeAgent, client *domain.PSPClient, now time.Time) nodeprotocol.QuotaEntry {
	t.Helper()
	node := c.node
	if node == nil {
		node = lineNode(nil)
	}
	body, _, err := service.buildDirectives(t.Context(), agent, &ports.NativeDesiredSnapshot{
		Nodes: []*domain.Node{node}, Clients: []ports.NativeDesiredClient{{Client: client}},
	}, nodeprotocol.NodeReport{Partial: true}, nodeprotocol.Version{Epoch: 1, Version: 1}, now)
	if err != nil {
		t.Fatal(err)
	}
	return body.Quota[0]
}

func grant(baseline, headroom int64) *nodeprotocol.QuotaEntry {
	return &nodeprotocol.QuotaEntry{Client: nodeprotocol.NewClientKey(11), BaselineBytes: baseline, HeadroomBytes: int64Pointer(headroom)}
}

func wantGrant(t *testing.T, entry nodeprotocol.QuotaEntry, baseline, headroom int64) {
	t.Helper()
	if entry.BaselineBytes != baseline || entry.HeadroomBytes == nil || *entry.HeadroomBytes != headroom {
		got := "nil"
		if entry.HeadroomBytes != nil {
			got = fmt.Sprint(*entry.HeadroomBytes)
		}
		t.Fatalf("entry = baseline %d headroom %s, want %d / %d", entry.BaselineBytes, got, baseline, headroom)
	}
}

var carryNow = time.Date(2026, time.September, 16, 12, 0, 0, 0, time.UTC)

// A carried grant is never looser than a fresh one: the limit may have been
// lowered, or the line factor raised, since the grant was minted.
func TestCarriedGrantIsClampedToWhatAFreshGrantAllows(t *testing.T) {
	t.Run("limit lowered", func(t *testing.T) {
		user := &domain.User{ID: 7, TrafficLimitBytes: 600, TrafficResetPeriod: domain.ResetMonthly}
		wantGrant(t, directiveCarryCase{user: user, previous: grant(150, 1000)}.run(t, carryNow), 150, 600)
	})
	t.Run("factor raised", func(t *testing.T) {
		user := &domain.User{ID: 7, TrafficLimitBytes: 3000, TrafficResetPeriod: domain.ResetMonthly}
		wantGrant(t, directiveCarryCase{user: user, node: lineNode(intPtr(2000)), previous: grant(150, 3000)}.run(t, carryNow), 150, 1500)
	})
	t.Run("usage on other nodes since the old baseline", func(t *testing.T) {
		user := &domain.User{ID: 7, TrafficLimitBytes: 1000, TrafficResetPeriod: domain.ResetMonthly, LifetimeTotalBytes: 400}
		wantGrant(t, directiveCarryCase{user: user, previous: grant(150, 1000)}.run(t, carryNow), 150, 600)
	})
	t.Run("a smaller previous grant is not raised", func(t *testing.T) {
		user := &domain.User{ID: 7, TrafficLimitBytes: 1000, TrafficResetPeriod: domain.ResetMonthly}
		wantGrant(t, directiveCarryCase{user: user, previous: grant(150, 300)}.run(t, carryNow), 150, 300)
	})
}

// Every case where there is nothing safe to carry keeps today's entry.
func TestCarryDeclinesWhereItCannotBeSafe(t *testing.T) {
	t.Run("nothing left after the restart", func(t *testing.T) {
		user := &domain.User{ID: 7, TrafficLimitBytes: 1000, TrafficResetPeriod: domain.ResetMonthly, LifetimeTotalBytes: 1000}
		wantGrant(t, directiveCarryCase{user: user, previous: grant(150, 1000)}.run(t, carryNow), 0, 0)
	})
	t.Run("previous entry was ungated", func(t *testing.T) {
		user := &domain.User{ID: 7, TrafficLimitBytes: 1000, TrafficResetPeriod: domain.ResetMonthly}
		ungated := &nodeprotocol.QuotaEntry{Client: nodeprotocol.NewClientKey(11), BaselineBytes: 150}
		wantGrant(t, directiveCarryCase{user: user, previous: ungated}.run(t, carryNow), 0, 0)
	})
	t.Run("previous body does not decode", func(t *testing.T) {
		user := &domain.User{ID: 7, TrafficLimitBytes: 1000, TrafficResetPeriod: domain.ResetMonthly}
		wantGrant(t, directiveCarryCase{user: user, stream: []byte("{not json")}.run(t, carryNow), 0, 0)
	})
	t.Run("previous body has no entry for the client", func(t *testing.T) {
		user := &domain.User{ID: 7, TrafficLimitBytes: 1000, TrafficResetPeriod: domain.ResetMonthly}
		other := &nodeprotocol.QuotaEntry{Client: nodeprotocol.NewClientKey(99), BaselineBytes: 1, HeadroomBytes: int64Pointer(1000)}
		wantGrant(t, directiveCarryCase{user: user, previous: other}.run(t, carryNow), 0, 0)
	})
	t.Run("free line keeps its own logic", func(t *testing.T) {
		user := &domain.User{ID: 7, TrafficLimitBytes: 3000, TrafficResetPeriod: domain.ResetMonthly, LifetimeTotalBytes: 1500}
		entry := directiveCarryCase{user: user, node: lineNode(intPtr(0)), previous: grant(150, 1000)}.run(t, carryNow)
		if entry.HeadroomBytes != nil || entry.BaselineBytes != 0 {
			t.Fatalf("free line must stay ungated and uncarried: %+v", entry)
		}
	})
}

// The finite emergency window carries and clamps like the normal limit.
func TestCarryAppliesToTheFiniteEmergencyWindow(t *testing.T) {
	const gib = int64(1 << 30)
	until := carryNow.Add(time.Hour)
	newUser := func() *domain.User {
		return &domain.User{
			ID: 7, TrafficLimitBytes: gib, TrafficResetPeriod: domain.ResetMonthly,
			LifetimeTotalBytes: 5 * gib, EmergencyUntil: &until, EmergencyBaselineBytes: 3 * gib,
		}
	}
	settings := emergencyDirectiveSettings{perUser: map[int64]ports.UISettings{7: {EmergencyAccessQuotaGB: 5}}}
	// 5 GiB quota - 2 GiB used = 3 GiB remaining.
	wantGrant(t, directiveCarryCase{user: newUser(), settings: settings, previous: grant(150, 4*gib)}.run(t, carryNow), 150, 3*gib)
	wantGrant(t, directiveCarryCase{user: newUser(), settings: settings, previous: grant(150, gib)}.run(t, carryNow), 150, gib)
	wantGrant(t, directiveCarryCase{user: newUser(), settings: settings}.run(t, carryNow), 0, 0)
}

// The carry stands for a bounded time: a full report may never arrive, and a
// node that stays stale must eventually be closed.
func TestCarryExpiresAfterItsWindow(t *testing.T) {
	user := &domain.User{ID: 7, TrafficLimitBytes: 1000, TrafficResetPeriod: domain.ResetMonthly}
	c := directiveCarryCase{user: user, previous: grant(150, 1000)}
	service, agent, client := c.service()
	window := carryWindow(nodeprotocol.EffectiveFullReportPeriod(nodeprotocol.DefaultFullReportSeconds, nodeprotocol.DefaultNextPollSeconds))
	wantGrant(t, c.runOn(t, service, agent, client, carryNow), 150, 1000)
	wantGrant(t, c.runOn(t, service, agent, client, carryNow.Add(window)), 150, 1000)
	wantGrant(t, c.runOn(t, service, agent, client, carryNow.Add(window+time.Second)), 0, 0)
	// A usable full report ends the episode; the next one starts a fresh clock.
	service.mu.Lock()
	delete(service.carrySince, agent.AgentID)
	service.mu.Unlock()
	wantGrant(t, c.runOn(t, service, agent, client, carryNow.Add(10*window)), 150, 1000)
}

func TestCarryWindowScalesWithFullReportPeriodWithAFloor(t *testing.T) {
	if got := carryWindow(10); got != 2*time.Minute {
		t.Fatalf("floor = %v, want 2m", got)
	}
	if got := carryWindow(100); got != 300*time.Second {
		t.Fatalf("window = %v, want 3 x 100s", got)
	}
}

// The clock is per agent, cleared when a usable full report is ingested and
// dropped with the agent.
func TestCarryClockIsClearedByFullReportAndPruned(t *testing.T) {
	f := newGrantCarryFixture(t)
	service := f.service(t)
	service.carrySince = map[string]time.Time{f.agent.AgentID: f.now.Add(-time.Hour), "gone": f.now}
	if _, err := service.Sync(f.ctx, f.report(false)); err != nil {
		t.Fatal(err)
	}
	service.mu.RLock()
	_, kept := service.carrySince[f.agent.AgentID]
	service.mu.RUnlock()
	if kept {
		t.Fatal("a full report must clear the carry clock")
	}
	service.PruneAgents(map[string]bool{})
	service.mu.RLock()
	left := len(service.carrySince)
	service.mu.RUnlock()
	if left != 0 {
		t.Fatalf("pruned agents kept %d carry clocks", left)
	}
}
