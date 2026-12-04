package nodesync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	nodeprotocol "github.com/KazuhaHub/passwall-protocol/protocol"

	"github.com/KazuhaHub/passwall-sub-panel/internal/adapters/sqlstore"
	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/corefixtures"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

type panelObservationRepo struct {
	ports.XUIPanelRepo
	panel   *domain.XUIPanel
	updates int
}

type coreObservationAgentRepo struct {
	ports.NodeAgentRepo
	engine domain.NodeCoreEngine
}

type switchableIssueRepo struct {
	ports.NodeAgentIssueRepo
	fail bool
}

func (r *switchableIssueRepo) RecordBatch(ctx context.Context, agentID string, issues []domain.NodeAgentIssue, seenAt time.Time) error {
	if r.fail {
		return errors.New("forced issue persistence failure")
	}
	return r.NodeAgentIssueRepo.RecordBatch(ctx, agentID, issues, seenAt)
}

func (r *coreObservationAgentRepo) UpdateCoreObservation(_ context.Context, _ string, engine domain.NodeCoreEngine) error {
	r.engine = engine
	return nil
}

func (r *panelObservationRepo) GetByID(context.Context, int64) (*domain.XUIPanel, error) {
	copy := *r.panel
	return &copy, nil
}

func (r *panelObservationRepo) UpdateVersion(_ context.Context, _ int64, panelVersion, xrayVersion string, checkedAt *time.Time) error {
	r.updates++
	r.panel.PanelVersion = panelVersion
	r.panel.XrayVersion = xrayVersion
	r.panel.VersionCheckedAt = checkedAt
	return nil
}

func TestNativeCoreObservationPersistsAndInvalidatesRenderCache(t *testing.T) {
	repo := &panelObservationRepo{panel: &domain.XUIPanel{
		ID: 9, Kind: domain.PanelKindPSP, PanelVersion: "v0.1.0", XrayVersion: "26.7.28",
	}}
	invalidations := 0
	agents := &coreObservationAgentRepo{}
	service := &Service{panels: repo, agents: agents, invalidateRender: func() { invalidations++ }}
	now := time.Date(2026, time.September, 11, 12, 0, 0, 0, time.UTC)
	agent := &domain.NodeAgent{AgentID: "agt_test", PanelID: 9}
	if _, _, err := service.recordPanelObservation(t.Context(), agent, nodeprotocol.NodeReport{
		AgentVersion: "v0.2.0", CoreEngine: "sing-box", CoreVersion: "1.14.0", CoreState: "running",
	}, now); err != nil {
		t.Fatal(err)
	}
	if repo.panel.PanelVersion != "v0.2.0" || repo.panel.XrayVersion != "1.14.0" || agents.engine != domain.NodeCoreSingBox || repo.updates != 1 || invalidations != 1 {
		t.Fatalf("persisted panel=%+v updates=%d invalidations=%d", repo.panel, repo.updates, invalidations)
	}
	if _, _, err := service.recordPanelObservation(t.Context(), agent, nodeprotocol.NodeReport{}, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if repo.panel.PanelVersion != "v0.2.0" || repo.panel.XrayVersion != "1.14.0" || invalidations != 1 {
		t.Fatalf("empty observation erased state or invalidated cache: panel=%+v invalidations=%d", repo.panel, invalidations)
	}
}

func TestNativeXrayObservationConvergesEveryReportAndRetries(t *testing.T) {
	repo := &panelObservationRepo{panel: &domain.XUIPanel{
		ID: 9, Kind: domain.PanelKindPSP, PanelVersion: "v0.2.0", XrayVersion: "26.7.28",
	}}
	service := &Service{panels: repo}
	calls := 0
	service.SetRealityFingerprintNormalizer(func(_ context.Context, panelID int64, version string) (int, error) {
		calls++
		if panelID != 9 || version != "26.9.9" {
			t.Fatalf("normalizer input = panel %d version %q", panelID, version)
		}
		if calls == 1 {
			return 0, errors.New("transient normalization failure")
		}
		return 1, nil
	})
	agent := &domain.NodeAgent{AgentID: "agt_xray", PanelID: 9, ObservedCoreEngine: domain.NodeCoreXray}
	report := nodeprotocol.NodeReport{CoreEngine: "xray", CoreVersion: "26.9.9", CoreState: "running"}

	if _, _, err := service.recordPanelObservation(t.Context(), agent, report, time.Now()); err == nil {
		t.Fatal("first normalization failure was ignored")
	}
	if repo.panel.XrayVersion != "26.9.9" {
		t.Fatalf("native boundary observation was not persisted: %q", repo.panel.XrayVersion)
	}
	normalized, _, err := service.recordPanelObservation(t.Context(), agent, report, time.Now().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if !normalized || calls != 2 {
		t.Fatalf("normalized=%v calls=%d, want successful retry on unchanged observed version", normalized, calls)
	}
}

func TestNativeSyncReloadsRealityConfigAfterNormalization(t *testing.T) {
	f := newConfigAppliedFixture(t)
	oldStream := `{"security":"reality","realitySettings":{"settings":{"fingerprint":"firefox"}}}`
	newStream := `{"security":"reality","realitySettings":{"settings":{"fingerprint":"chrome"}}}`
	stored := f.storedNode(t)
	stored.StreamSettings = oldStream
	if err := f.repos.Node.UpdateInboundConfig(t.Context(), stored); err != nil {
		t.Fatal(err)
	}
	f.service.panels = &panelObservationRepo{panel: &domain.XUIPanel{ID: f.agent.PanelID, XrayVersion: "26.7.28"}}
	f.service.SetRealityFingerprintNormalizer(func(ctx context.Context, panelID int64, version string) (int, error) {
		if version != "26.9.9" {
			t.Fatalf("observed core version = %q", version)
		}
		changed, err := f.repos.Node.(ports.RealityFingerprintCASRepo).CompareAndSwapRealityStream(ctx, panelID, f.node.ID, oldStream, newStream)
		if changed {
			return 1, err
		}
		return 0, err
	})
	response, err := f.service.Sync(t.Context(), nodeprotocol.NodeReport{
		AgentID: f.agent.AgentID, ProtocolVersion: nodeprotocol.ProtocolVersion1,
		ReportedAtMS: f.now.UnixMilli(), Have: emptyProtocolHave(),
		CoreEngine: "xray", CoreVersion: "26.9.9", CoreState: "running",
	})
	if err != nil {
		t.Fatal(err)
	}
	if response.Config.Body == nil || len(response.Config.Body.Listeners) != 1 {
		t.Fatalf("normalized response has no listener: %+v", response.Config)
	}
	var intent domain.NodeConfigIntent
	if err := json.Unmarshal(response.Config.Body.Listeners[0].Config, &intent); err != nil {
		t.Fatal(err)
	}
	if intent.StreamSettings != newStream {
		t.Fatalf("same-round config used stale fingerprint: %s", intent.StreamSettings)
	}
}

func TestCloneObservationReportDropsOneShotFields(t *testing.T) {
	report := nodeprotocol.NodeReport{
		AgentID: "agt_cache", AgentVersion: "v1", Have: emptyProtocolHave(),
		Objects:      []nodeprotocol.ObjectStatus{{Key: "cli_1"}},
		Issues:       []nodeprotocol.Issue{{Code: "test"}},
		Capabilities: []string{nodeprotocol.CapabilityTaskExecutionV1},
		TaskResults: []nodeprotocol.TaskResult{{
			ID: "task-cache", Kind: "reality_probe.v1",
			InputSHA256: nodeprotocol.ComputeTaskInputSHA256("reality_probe.v1", nil),
			OK:          true, Result: []byte("large one-shot payload"),
		}},
	}
	cached := cloneObservationReport(report)
	if cached.Issues != nil || cached.TaskResults != nil || cached.Capabilities != nil {
		t.Fatalf("one-shot fields retained in observation cache: %+v", cached)
	}
	if cached.AgentVersion != report.AgentVersion || len(cached.Objects) != 1 || len(cached.Have) != 3 {
		t.Fatalf("required observation fields were dropped: %+v", cached)
	}
}

func TestAvailableTaskJSONBytesMatchesExactSyncResponseBoundary(t *testing.T) {
	task := nodeprotocol.Task{
		ID: "task-boundary", Kind: "reality_probe.v1", Args: []byte("payload"),
	}
	task.InputSHA256 = nodeprotocol.ComputeTaskInputSHA256(task.Kind, task.Args)
	taskArray, err := json.Marshal([]nodeprotocol.Task{task})
	if err != nil {
		t.Fatal(err)
	}
	base := nodeprotocol.SyncResponse{}
	baseJSON, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	fillerBytes := int(nodeprotocol.MaxSyncBodyBytes) - len(baseJSON) - syncTasksFieldJSONBytes - len(taskArray)
	if fillerBytes <= 0 {
		t.Fatalf("test fixture cannot reach response boundary: filler=%d", fillerBytes)
	}
	base.Config.ETag = nodeprotocol.ETag(strings.Repeat("a", fillerBytes))
	budget, err := availableTaskJSONBytes(base, nodeprotocol.MaxSyncWireBytes)
	if err != nil || budget != len(taskArray) {
		t.Fatalf("task JSON budget = (%d, %v), want %d", budget, err, len(taskArray))
	}
	base.Tasks = []nodeprotocol.Task{task}
	encoded, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(encoded)) != nodeprotocol.MaxSyncBodyBytes {
		t.Fatalf("encoded response bytes = %d, want exact boundary %d", len(encoded), nodeprotocol.MaxSyncBodyBytes)
	}

	base.Tasks = nil
	base.Config.ETag += "a"
	budget, err = availableTaskJSONBytes(base, nodeprotocol.MaxSyncWireBytes)
	if err != nil || budget != len(taskArray)-1 {
		t.Fatalf("one-byte-smaller task budget = (%d, %v), want %d", budget, err, len(taskArray)-1)
	}

	base.Config.ETag += nodeprotocol.ETag(strings.Repeat("a", len(taskArray)+syncTasksFieldJSONBytes))
	if _, err := availableTaskJSONBytes(base, nodeprotocol.MaxSyncWireBytes); err == nil {
		t.Fatal("oversize plain response was accepted")
	}
	if budget, err := availableTaskJSONBytes(base, nodeprotocol.MaxSyncDecodedBytes); err != nil || budget != 0 {
		t.Fatalf("large gzip response task budget = (%d, %v), want (0, nil)", budget, err)
	}
}

func TestSyncDispatchesDurableTasksOnlyWithBothCapabilitiesAndAcceptsReplay(t *testing.T) {
	ctx := context.Background()
	db := openMigratedTestDB(t)
	repos := sqlstore.NewRepos(db)
	agent := &domain.NodeAgent{
		AgentID: "agt_sync_tasks", PanelID: 909,
		CredentialSHA256:  nodeprotocol.ComputeTaskInputSHA256("agt_sync_tasks", nil),
		DesiredCoreEngine: domain.NodeCoreXray, DesiredCoreVersion: "26.6.27",
	}
	if err := repos.NodeAgent.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	task := &domain.NodeAgentTask{
		TaskID: "task-sync-1", AgentID: agent.AgentID, Kind: "reality_probe.v1",
		Args: []byte(`{"target":"example.test:443"}`),
	}
	task.InputSHA256 = nodeprotocol.ComputeTaskInputSHA256(task.Kind, task.Args)
	if _, _, err := repos.NodeAgentTask.CreateOrGet(ctx, task); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 11, 13, 0, 0, 0, time.UTC)
	issues := &switchableIssueRepo{NodeAgentIssueRepo: repos.NodeAgentIssue}
	service, err := New(Options{CoreCatalog: corefixtures.Static{},
		Desired: repos.NativeDesired, Agents: repos.NodeAgent, Issues: issues, Tasks: repos.NodeAgentTask,
		Users: repos.User, Clients: repos.PSPClient, Nodes: repos.Node, Settings: repos.ScopedSettings,
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	report := nodeprotocol.NodeReport{
		AgentID: agent.AgentID, ProtocolVersion: nodeprotocol.ProtocolVersion1,
		ReportedAtMS: now.UnixMilli(), Have: emptyProtocolHave(),
	}

	for name, capabilities := range map[string][]string{
		"neither":   nil,
		"base_only": {nodeprotocol.CapabilityTaskExecutionV1},
		"kind_only": {nodeprotocol.TaskCapability(task.Kind)},
	} {
		t.Run(name, func(t *testing.T) {
			report.Capabilities = capabilities
			response, err := service.Sync(ctx, report)
			if err != nil || len(response.Tasks) != 0 || response.Envelope.NextPollSeconds != nodeprotocol.DefaultNextPollSeconds {
				t.Fatalf("capability-gated response = (%+v, %v)", response, err)
			}
		})
	}
	stored, err := repos.NodeAgentTask.GetByTaskID(ctx, task.TaskID)
	if err != nil || stored.Status != domain.NodeAgentTaskQueued || stored.OfferCount != 0 {
		t.Fatalf("capability-gated task mutated = (%+v, %v)", stored, err)
	}

	report.Capabilities = []string{
		nodeprotocol.CapabilityTaskExecutionV1,
		nodeprotocol.TaskCapability(task.Kind),
	}
	offered, err := service.Sync(ctx, report)
	if err != nil || len(offered.Tasks) != 1 || offered.Envelope.NextPollSeconds != 1 {
		t.Fatalf("eligible task response = (%+v, %v)", offered, err)
	}
	if offered.Tasks[0].ID != task.TaskID || offered.Tasks[0].Kind != task.Kind ||
		offered.Tasks[0].InputSHA256 != task.InputSHA256 || !bytes.Equal(offered.Tasks[0].Args, task.Args) {
		t.Fatalf("wire task = %+v", offered.Tasks[0])
	}
	observed, err := repos.NodeAgent.GetByAgentID(ctx, agent.AgentID)
	if err != nil || observed.ProtocolObservedAt == nil || observed.ObservedProtocolVersion != nodeprotocol.ProtocolVersion1 ||
		strings.Join(observed.ObservedCapabilities, ",") != strings.Join([]string{nodeprotocol.CapabilityTaskExecutionV1, nodeprotocol.TaskCapability(task.Kind)}, ",") {
		t.Fatalf("persisted protocol observation = (%+v, %v)", observed, err)
	}
	now = now.Add(time.Second)
	repeated, err := service.Sync(ctx, report)
	if err != nil || len(repeated.Tasks) != 1 || repeated.Tasks[0].ID != task.TaskID ||
		repeated.Envelope.NextPollSeconds != nodeprotocol.DefaultNextPollSeconds {
		t.Fatalf("offered task was not retransmitted = (%+v, %v)", repeated.Tasks, err)
	}

	result := nodeprotocol.TaskResult{
		ID: task.TaskID, Kind: task.Kind, InputSHA256: task.InputSHA256,
		OK: true, Result: []byte(`{"reachable":true}`),
	}
	now = now.Add(time.Second)
	report.Capabilities = nil // capabilities gate dispatch, never an already-executed result
	report.TaskResults = []nodeprotocol.TaskResult{result}
	issues.fail = true
	if _, err := service.Sync(ctx, report); err == nil || !strings.Contains(err.Error(), "forced issue persistence failure") {
		t.Fatalf("post-completion report failure = %v", err)
	}
	persisted, err := repos.NodeAgentTask.GetByTaskID(ctx, task.TaskID)
	if err != nil || persisted.Status != domain.NodeAgentTaskSucceeded {
		t.Fatalf("task result did not commit before later report failure = (%+v, %v)", persisted, err)
	}
	issues.fail = false
	completed, err := service.Sync(ctx, report)
	if err != nil || len(completed.Tasks) != 0 || completed.Envelope.NextPollSeconds != nodeprotocol.DefaultNextPollSeconds {
		t.Fatalf("task completion replay response = (%+v, %v)", completed, err)
	}
	observed, err = repos.NodeAgent.GetByAgentID(ctx, agent.AgentID)
	if err != nil || observed.ProtocolObservedAt == nil || len(observed.ObservedCapabilities) != 0 {
		t.Fatalf("capability withdrawal did not replace durable observation = (%+v, %v)", observed, err)
	}
	now = now.Add(time.Second)
	if _, err := service.Sync(ctx, report); err != nil {
		t.Fatalf("equal outbox replay: %v", err)
	}
	result.Result = []byte(`{"reachable":false}`)
	report.TaskResults = []nodeprotocol.TaskResult{result}
	if _, err := service.Sync(ctx, report); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("conflicting outbox replay = %v, want ErrConflict", err)
	}

	legacy := report
	legacy.TaskResults = []nodeprotocol.TaskResult{{ID: task.TaskID, OK: true}}
	if _, err := service.Sync(ctx, legacy); err == nil || !strings.Contains(err.Error(), "invalid task results") {
		t.Fatalf("legacy-shaped task result = %v, want strict non-2xx error", err)
	}
}

func TestSyncMintsDocumentsThenIngestsAppliedObservation(t *testing.T) {
	ctx := context.Background()
	db := openMigratedTestDB(t)
	repos := sqlstore.NewRepos(db)
	limit, ipLimit := int64(1_000), 2
	user := &domain.User{
		UPN: "native@example.test", Email: "native@example.test",
		SSOProvider: domain.SSOProviderLocal, SSOSubject: "native@example.test",
		Role: domain.RoleUser, SubToken: "test-sub-token", UUID: "11111111-1111-4111-8111-111111111111",
		Limits:             domain.LimitOverrides{TrafficLimitBytes: &limit, IPLimit: &ipLimit},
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
		UserID: user.ID, PanelID: 9, Email: "native@psp.local",
		UUID: user.UUID, Password: "secret", DesiredEnable: true, DesiredMinted: true,
	}
	clientID, err := repos.PSPClient.Create(ctx, client)
	if err != nil {
		t.Fatal(err)
	}
	client.ID = clientID
	if err := repos.PSPClient.SetInbounds(ctx, client.ID, []domain.PSPClientInbound{{
		ClientID: client.ID, NodeID: node.ID, State: domain.ClientApplyPending,
	}}); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("credential"))
	agent := &domain.NodeAgent{
		AgentID: "agt_test", PanelID: 9, Epoch: 1,
		CredentialSHA256:  hex.EncodeToString(digest[:]),
		DesiredCoreEngine: domain.NodeCoreXray, DesiredCoreVersion: "26.6.27",
	}
	if err := repos.NodeAgent.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	if err := repos.Settings.Save(ctx, ports.UISettings{NodePollSeconds: 15, FullReportSeconds: 45}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.September, 10, 12, 0, 0, 0, time.UTC)
	currentNow := now
	service, err := New(Options{CoreCatalog: corefixtures.Static{},
		Desired: repos.NativeDesired, Agents: repos.NodeAgent, Issues: repos.NodeAgentIssue, Tasks: repos.NodeAgentTask, Users: repos.User,
		Clients: repos.PSPClient, Nodes: repos.Node, Settings: repos.ScopedSettings,
		Now: func() time.Time { return currentNow },
	})
	if err != nil {
		t.Fatal(err)
	}
	invalidations := 0
	service.SetRenderInvalidator(func() { invalidations++ })
	if _, err := service.NativePanelSnapshot(ctx, agent.PanelID); !errors.Is(err, ports.ErrNativePanelSnapshotMissing) || !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing full report error = %v", err)
	}

	first, err := service.Sync(ctx, nodeprotocol.NodeReport{
		AgentID: agent.AgentID, ProtocolVersion: nodeprotocol.ProtocolVersion1,
		ReportedAtMS: now.UnixMilli(), Have: emptyProtocolHave(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.Config.Body == nil || first.Roster.Body == nil || first.Directives.Body == nil {
		t.Fatalf("first response must carry all bodies: %+v", first)
	}
	if len(first.Config.Body.Listeners) != 1 || first.Config.Body.Listeners[0].Key != nodeprotocol.NewListenerKey(node.ID) {
		t.Fatalf("config did not use stable node row identity: %+v", first.Config.Body)
	}
	if first.Config.Body.Core.Engine != "xray" || first.Config.Body.Core.Version != "26.6.27" || first.Config.Body.Core.AllowRestrictedReality {
		t.Fatalf("config did not default to the recommended audited core: %+v", first.Config.Body.Core)
	}
	if len(first.Roster.Body.Clients) != 1 || first.Roster.Body.Clients[0].Key != nodeprotocol.NewClientKey(client.ID) {
		t.Fatalf("roster did not use stable client row identity: %+v", first.Roster.Body)
	}
	if first.Envelope.NextPollSeconds != 15 || first.Envelope.FullReportSeconds != 45 {
		t.Fatalf("agent cadence was not sourced from settings: %+v", first.Envelope)
	}
	if first.Directives.Body.Quota[0].HeadroomBytes == nil || *first.Directives.Body.Quota[0].HeadroomBytes != 0 {
		t.Fatalf("limited client with no reported counter must fail closed: %+v", first.Directives.Body.Quota[0])
	}

	have := map[string]nodeprotocol.StreamState{
		nodeprotocol.StreamConfig:     {Applied: first.Config.Version, ETag: first.Config.ETag},
		nodeprotocol.StreamRoster:     {Applied: first.Roster.Version, ETag: first.Roster.ETag},
		nodeprotocol.StreamDirectives: {Applied: first.Directives.Version, ETag: first.Directives.ETag},
	}
	closed, err := service.Sync(ctx, nodeprotocol.NodeReport{
		AgentID: agent.AgentID, ProtocolVersion: nodeprotocol.ProtocolVersion1,
		ReportedAtMS: now.Add(time.Second).UnixMilli(), Have: have,
		AgentVersion: "v0.1.0", CoreVersion: "v25", CoreState: "running",
		Objects: []nodeprotocol.ObjectStatus{
			{Stream: nodeprotocol.StreamConfig, Key: string(nodeprotocol.NewListenerKey(node.ID)), State: nodeprotocol.ObjectApplied, SinceVersion: first.Config.Version},
			{Stream: nodeprotocol.StreamRoster, Key: string(nodeprotocol.NewClientKey(client.ID)), State: nodeprotocol.ObjectApplied, SinceVersion: first.Roster.Version},
		},
		ListenerCounters: []nodeprotocol.ListenerCounters{{
			Key: nodeprotocol.NewListenerKey(node.ID), Present: true, UpBytes: 40, DownBytes: 60, CounterEpoch: 1,
		}},
		Clients: []nodeprotocol.ClientCounters{{
			Key: nodeprotocol.NewClientKey(client.ID), Present: false,
			UpBytes: 70, DownBytes: 80, CounterEpoch: 1, Gate: nodeprotocol.GateClosed,
		}},
		Issues: []nodeprotocol.Issue{{
			Code: nodeprotocol.IssueObjectRejectedTimeout, Key: string(nodeprotocol.NewClientKey(client.ID)),
			Detail: "roster object has remained rejected",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if invalidations != 1 {
		t.Fatalf("first applied listener and roster credentials invalidated render cache %d times, want 1", invalidations)
	}
	if !closed.Config.Unchanged || closed.Config.Body != nil || !closed.Roster.Unchanged || closed.Roster.Body != nil {
		t.Fatalf("stable documents were not conditionally skipped: %+v", closed)
	}
	if closed.Directives.Body == nil || closed.Directives.Body.Quota[0].BaselineBytes != 150 ||
		closed.Directives.Body.Quota[0].HeadroomBytes == nil || *closed.Directives.Body.Quota[0].HeadroomBytes != limit {
		t.Fatalf("a reported counter behind a closed local gate must reopen without losing its baseline: %+v", closed.Directives)
	}
	if closed.Envelope.OverburnHeadroomBytes != limit || closed.Envelope.NumeratorAsOfMS != now.UnixMilli() {
		t.Fatalf("quota exposure/freshness envelope = %+v", closed.Envelope)
	}
	if closed.Directives.Body.IPShadow[0].IPLimit != ipLimit {
		t.Fatalf("IP shadow limit = %d, want %d", closed.Directives.Body.IPShadow[0].IPLimit, ipLimit)
	}
	// Present=false means the quota gate omitted the client from the running
	// core. Its applied roster identity must remain readable through the native
	// adapter facade, otherwise every lifecycle refresh reports a false
	// credential mismatch and subscriptions cannot pin the accepted UUID.
	panelView, err := service.NativePanelSnapshot(ctx, 9)
	if err != nil {
		t.Fatal(err)
	}
	if detail := panelView.Clients[client.Email]; detail.ID != client.UUID || len(detail.InboundIDs) != 1 {
		t.Fatalf("quota-closed applied identity missing from native panel view: %+v", detail)
	}

	haveAfterClosed := make(map[string]nodeprotocol.StreamState, len(have))
	for stream, state := range have {
		haveAfterClosed[stream] = state
	}
	haveAfterClosed[nodeprotocol.StreamDirectives] = nodeprotocol.StreamState{
		Applied: closed.Directives.Version, ETag: closed.Directives.ETag,
	}
	second, err := service.Sync(ctx, nodeprotocol.NodeReport{
		AgentID: agent.AgentID, ProtocolVersion: nodeprotocol.ProtocolVersion1,
		ReportedAtMS: now.Add(2 * time.Second).UnixMilli(), Have: haveAfterClosed,
		AgentVersion: "v0.1.0", CoreVersion: "v25", CoreState: "running",
		Objects: []nodeprotocol.ObjectStatus{
			{Stream: nodeprotocol.StreamConfig, Key: string(nodeprotocol.NewListenerKey(node.ID)), State: nodeprotocol.ObjectApplied, SinceVersion: first.Config.Version},
			{Stream: nodeprotocol.StreamRoster, Key: string(nodeprotocol.NewClientKey(client.ID)), State: nodeprotocol.ObjectApplied, SinceVersion: first.Roster.Version},
		},
		ListenerCounters: []nodeprotocol.ListenerCounters{{
			Key: nodeprotocol.NewListenerKey(node.ID), Present: true, UpBytes: 40, DownBytes: 60, CounterEpoch: 1,
		}},
		Clients: []nodeprotocol.ClientCounters{{
			Key: nodeprotocol.NewClientKey(client.ID), Present: true,
			UpBytes: 70, DownBytes: 80, CounterEpoch: 1, Gate: nodeprotocol.GateUnconfigured,
			LiveIPs: []string{"203.0.113.2", "203.0.113.1"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	currentNow = now.Add(46 * time.Second)
	if _, err := service.NativePanelSnapshot(ctx, agent.PanelID); !errors.Is(err, ports.ErrNativePanelAgentOffline) || !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("offline agent snapshot error = %v", err)
	}
	staleHave := make(map[string]nodeprotocol.StreamState, len(have))
	for stream, state := range have {
		staleHave[stream] = state
	}
	staleHave[nodeprotocol.StreamDirectives] = nodeprotocol.StreamState{
		Applied: second.Directives.Version, ETag: second.Directives.ETag,
	}
	stale, err := service.Sync(ctx, nodeprotocol.NodeReport{
		AgentID: agent.AgentID, ProtocolVersion: nodeprotocol.ProtocolVersion1,
		ReportedAtMS: now.Add(24 * time.Hour).UnixMilli(), Partial: true, Have: staleHave,
	})
	if err != nil {
		t.Fatal(err)
	}
	// A stale full report cannot mint a fresh grant, but closing the client would
	// cut a user the node is already serving correctly: the grant it holds is
	// re-sent unchanged while the refresh is requested.
	if !stale.Envelope.WantFullReport || stale.Directives.Body == nil ||
		stale.Directives.Body.Quota[0].BaselineBytes != 150 ||
		stale.Directives.Body.Quota[0].HeadroomBytes == nil || *stale.Directives.Body.Quota[0].HeadroomBytes != limit {
		t.Fatalf("stale full report did not request refresh and carry the enforced grant: %+v / %+v", stale.Envelope, stale.Directives)
	}
	// The carry is bounded in time: a full report that never arrives must not
	// keep a stale node open forever. Past the window the entry closes again.
	currentNow = now.Add(24*time.Hour + carryWindow(45)).Add(time.Second)
	expired, err := service.Sync(ctx, nodeprotocol.NodeReport{
		AgentID: agent.AgentID, ProtocolVersion: nodeprotocol.ProtocolVersion1,
		ReportedAtMS: currentNow.UnixMilli(), Partial: true, Have: staleHave,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !expired.Envelope.WantFullReport || expired.Directives.Body == nil ||
		expired.Directives.Body.Quota[0].BaselineBytes != 0 ||
		expired.Directives.Body.Quota[0].HeadroomBytes == nil || *expired.Directives.Body.Quota[0].HeadroomBytes != 0 {
		t.Fatalf("a carry past its window must close the client again: %+v / %+v", expired.Envelope, expired.Directives)
	}
	currentNow = now
	attachments, err := repos.PSPClient.ListInbounds(ctx, client.ID)
	if err != nil || len(attachments) != 1 || !attachments[0].Applied() || attachments[0].AppliedVersion != first.Roster.Version.Version {
		t.Fatalf("attachment convergence = (%+v, %v)", attachments, err)
	}
	storedNode, err := repos.Node.GetByID(ctx, node.ID)
	if err != nil || storedNode.ObservedPort != node.DesiredPort || storedNode.ObservedProtocol != node.DesiredProtocol {
		t.Fatalf("observed endpoint = (%+v, %v)", storedNode, err)
	}
	panelView, err = service.NativePanelSnapshot(ctx, 9)
	if err != nil {
		t.Fatal(err)
	}
	if len(panelView.Inbounds) != 1 || panelView.Inbounds[0].CounterEpoch != 1 ||
		len(panelView.Inbounds[0].ClientStats) != 1 || panelView.Inbounds[0].ClientStats[0].CounterEpoch != 1 {
		t.Fatalf("native traffic projection incomplete: %+v", panelView.Inbounds)
	}
	if got := panelView.LiveClientIPs[client.Email]; len(got) != 2 || got[0] != "203.0.113.1" || got[1] != "203.0.113.2" {
		t.Fatalf("live IP projection = %#v", got)
	}
	// The last full enumeration is now 61s old. With a 45s effective full
	// cadence and one 15s poll of jitter allowance it must no longer back the
	// panel read facade, even though the partial heartbeat at +46s is still live.
	currentNow = now.Add(61 * time.Second)
	if _, err := service.NativePanelSnapshot(ctx, 9); !errors.Is(err, ports.ErrNativePanelSnapshotStale) || !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("stale full report remained readable: %v", err)
	}
	currentNow = now
	issues, total, err := repos.NodeAgentIssue.List(ctx, ports.NodeAgentIssueFilter{})
	if err != nil || total != 1 || len(issues) != 1 || issues[0].AgentID != agent.AgentID ||
		issues[0].Code != nodeprotocol.IssueObjectRejectedTimeout {
		t.Fatalf("persisted node issue = (%+v, %d, %v)", issues, total, err)
	}
	_, err = service.Sync(ctx, nodeprotocol.NodeReport{
		AgentID: agent.AgentID, ProtocolVersion: nodeprotocol.ProtocolVersion1,
		ReportedAtMS: now.Add(2 * time.Second).UnixMilli(), Have: have,
		ListenerCounters: []nodeprotocol.ListenerCounters{{
			Key: nodeprotocol.NewListenerKey(node.ID), Present: true, CounterEpoch: 1,
		}},
		Clients: []nodeprotocol.ClientCounters{{
			Key: nodeprotocol.NewClientKey(client.ID), Present: true, CounterEpoch: 1,
			Gate: nodeprotocol.GateUnconfigured,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	missingIssues, total, err := repos.NodeAgentIssue.List(ctx, ports.NodeAgentIssueFilter{
		Code: nodeprotocol.IssueReportMissingObject,
	})
	if err != nil || total != 2 || len(missingIssues) != 2 {
		t.Fatalf("missing object issues = (%+v, %d, %v)", missingIssues, total, err)
	}
	missingKeys := map[string]bool{}
	for _, issue := range missingIssues {
		missingKeys[issue.Key] = true
	}
	if !missingKeys[string(nodeprotocol.NewClientKey(client.ID))] || !missingKeys[string(nodeprotocol.NewListenerKey(node.ID))] {
		t.Fatalf("missing object issue keys = %+v", missingKeys)
	}
	_, err = service.Sync(ctx, nodeprotocol.NodeReport{
		AgentID: agent.AgentID, ProtocolVersion: nodeprotocol.ProtocolVersion1,
		ReportedAtMS: now.Add(3 * time.Second).UnixMilli(), Partial: true, Have: have,
		Capabilities: []string{nodeprotocol.CapabilityTaskExecutionV1},
		TaskResults: []nodeprotocol.TaskResult{{
			ID: "future-task", Kind: "reality_probe.v1",
			InputSHA256: nodeprotocol.ComputeTaskInputSHA256("reality_probe.v1", nil), OK: true,
		}},
	})
	if err != nil {
		t.Fatalf("unknown task result receipt: %v", err)
	}
	quarantined, err := repos.NodeAgentTask.GetQuarantinedResult(ctx, agent.AgentID, "future-task")
	if err != nil || quarantined.Reason != domain.NodeAgentTaskQuarantineUnknownTask || !quarantined.Result.OK {
		t.Fatalf("unknown result was not durably quarantined = (%+v, %v)", quarantined, err)
	}
	if _, err := repos.NodeAgentTask.GetByTaskID(ctx, "future-task"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown result created a task: %v", err)
	}
}

// THE CONFIG BODY CARRIES THE SELECTION THE OPERATOR COMMITTED THIS NODE TO, after
// re-checking that selection against the review that is current NOW.
//
// SHAPE NEEDS NO CATALOG, and is still refused here: an engine outside the closed
// set, a version that is not canonical, or no version at all. Those are statements
// about the row.
//
// WHAT THE REVIEW ADDS IS THE PART SHAPE CANNOT SEE — a release withdrawn after an
// operator selected it, or re-tiered so that it now requires an acknowledgement the
// node is not configured with. THIS IS A NEW CAPABILITY, and the difference is worth
// stating: the check that once lived here resolved against a catalog compiled into
// the build, so it could only refuse a selection that was already wrong when the
// panel shipped. It could not learn that a release had been pulled.
func TestBuildConfigCarriesTheCommittedCoreSelection(t *testing.T) {
	t.Parallel()
	reviewed := corefixtures.Document()
	body, err := buildConfig(&ports.NativeDesiredSnapshot{}, &domain.NodeAgent{
		DesiredCoreVersion: "26.9.9", AllowRestrictedReality: true,
	}, reviewed)
	if err != nil {
		t.Fatal(err)
	}
	if body.Core.Engine != "xray" || body.Core.Version != "26.9.9" || !body.Core.AllowRestrictedReality {
		t.Fatalf("core selection = %+v", body.Core)
	}
	for _, tc := range []struct {
		name  string
		agent *domain.NodeAgent
	}{
		{"a floating tag is not a release", &domain.NodeAgent{DesiredCoreVersion: "latest"}},
		{"an empty version is not a release", &domain.NodeAgent{}},
		{"an unsupported engine", &domain.NodeAgent{DesiredCoreEngine: "v2ray", DesiredCoreVersion: "26.6.27"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := buildConfigError(t, reviewed, tc.agent)
			if err == nil {
				t.Fatal("unexpectedly minted a config")
			}
			if errors.Is(err, errSelectionWithdrawn) {
				t.Fatalf("a statement about the row was reported as the review's: %v", err)
			}
		})
	}
	// AN UPSTREAM-STYLE TAG IS CANONICALIZED RATHER THAN REFUSED, because operators
	// paste what they see and the catalog stores the form without the v.
	fromTag, err := buildConfig(&ports.NativeDesiredSnapshot{}, &domain.NodeAgent{DesiredCoreVersion: "v26.6.27"}, reviewed)
	if err != nil || fromTag.Core.Version != "26.6.27" {
		t.Fatalf("v-prefixed version = (%+v, %v)", fromTag.Core, err)
	}
	singBox, err := buildConfig(&ports.NativeDesiredSnapshot{}, &domain.NodeAgent{
		DesiredCoreEngine: domain.NodeCoreSingBox, DesiredCoreVersion: "1.14.0",
	}, reviewed)
	if err != nil || singBox.Core.Engine != "sing-box" || singBox.Core.Version != "1.14.0" || singBox.Core.AllowRestrictedReality {
		t.Fatalf("sing-box core selection = (%+v, %v)", singBox.Core, err)
	}
}

// A SELECTION THAT WAS FINE WHEN IT WAS SAVED CAN STOP BEING FINE, and this is the
// case the whole capability exists for: the operator's choice is unchanged and only
// the review has moved. Both halves run the SAME agent row, so a refusal that came
// from anything but the review would fail the first half.
func TestAWithdrawnSelectionStopsBeingDispatched(t *testing.T) {
	agent := &domain.NodeAgent{DesiredCoreVersion: "26.6.27"}
	if err := buildConfigError(t, corefixtures.Document(), agent); err != nil {
		t.Fatalf("the fixture refuses its own recommended release: %v", err)
	}

	for _, tc := range []struct {
		name  string
		after func(*ports.CoreRelease)
	}{
		{
			name:  "the release is withdrawn",
			after: func(r *ports.CoreRelease) { r.Selectable = false },
		},
		{
			name: "the release is no longer an offer for this engine",
			after: func(r *ports.CoreRelease) {
				r.Engine = string(domain.NodeCoreSingBox)
			},
		},
		{
			name: "the release now requires an acknowledgement",
			after: func(r *ports.CoreRelease) {
				r.Tier, r.RequiresConfirmation = domain.CoreTierRestricted, true
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withdrawn := corefixtures.Document()
			for index := range withdrawn.Releases {
				if withdrawn.Releases[index].Version == "26.6.27" {
					tc.after(&withdrawn.Releases[index])
				}
			}
			if err := buildConfigError(t, withdrawn, agent); !errors.Is(err, errSelectionWithdrawn) {
				t.Fatalf("a withdrawn selection was dispatched: %v", err)
			}
		})
	}

	// AND THE OTHER DIRECTION, because a restriction that is LIFTED is also a change
	// the stored acknowledgement no longer matches.
	restricted := &domain.NodeAgent{DesiredCoreVersion: "26.9.9", AllowRestrictedReality: true}
	if err := buildConfigError(t, corefixtures.Document(), restricted); err != nil {
		t.Fatalf("the fixture refuses its own restricted release: %v", err)
	}
	lifted := corefixtures.Document()
	for index := range lifted.Releases {
		if lifted.Releases[index].Version == "26.9.9" {
			lifted.Releases[index].Tier, lifted.Releases[index].RequiresConfirmation = domain.CoreTierVerified, false
		}
	}
	if err := buildConfigError(t, lifted, restricted); !errors.Is(err, errSelectionWithdrawn) {
		t.Fatalf("a lifted restriction was dispatched: %v", err)
	}
}

// THE REFUSAL NAMES THE RELEASE AND WHAT CHANGED. An operator has to be able to act
// on it from the message alone, because there is nowhere else the reason appears yet.
func TestTheRefusalSaysWhatChanged(t *testing.T) {
	withdrawn := corefixtures.Document()
	for index := range withdrawn.Releases {
		if withdrawn.Releases[index].Version == "26.6.27" {
			withdrawn.Releases[index].Selectable = false
		}
	}
	err := buildConfigError(t, withdrawn, &domain.NodeAgent{DesiredCoreVersion: "26.6.27"})
	if err == nil || !strings.Contains(err.Error(), "26.6.27") {
		t.Fatalf("the refusal does not name the release: %v", err)
	}
}

// buildConfigError runs the builder and returns what it said, so a case can assert
// on the classification rather than on the message.
func buildConfigError(t *testing.T, catalog ports.CoreCatalogDocument, agent *domain.NodeAgent) error {
	t.Helper()
	_, err := buildConfig(&ports.NativeDesiredSnapshot{}, agent, catalog)
	return err
}

// fixedCatalog serves one document and can be told to serve a different one — which
// is what a refresh does to a service that is already running.
type fixedCatalog struct{ document ports.CoreCatalogDocument }

func (c *fixedCatalog) Document(context.Context) (ports.CoreCatalogDocument, error) {
	return c.document, nil
}

func (c *fixedCatalog) set(document ports.CoreCatalogDocument) { c.document = document }

func TestPendingUsageKeepsOriginalEpochAnchorUntilTrafficPollPersists(t *testing.T) {
	service := &Service{anchors: make(map[int64]nodeprotocol.ClientCounters)}
	client := &domain.PSPClient{ID: 7, UserID: 3}
	first := nodeprotocol.ClientCounters{CounterEpoch: 4, UpBytes: 100, DownBytes: 50}
	if got := service.pendingCounterDelta(client, first); got != 0 {
		t.Fatalf("first observation delta = %d, want 0", got)
	}
	second := nodeprotocol.ClientCounters{CounterEpoch: 4, UpBytes: 160, DownBytes: 70}
	if got := service.pendingCounterDelta(client, second); got != 80 {
		t.Fatalf("second observation delta = %d, want 80", got)
	}
	third := nodeprotocol.ClientCounters{CounterEpoch: 4, UpBytes: 190, DownBytes: 90}
	if got := service.pendingCounterDelta(client, third); got != 130 {
		t.Fatalf("anchor moved before DB caught up: delta = %d, want 130", got)
	}
	client.LastCounterEpoch, client.LastRawUpBytes, client.LastRawDownBytes = 4, 190, 90
	if got := service.pendingCounterDelta(client, third); got != 0 {
		t.Fatalf("persisted baseline delta = %d, want 0", got)
	}
}

func TestPendingUsageRejectsCrossPanelCounterSpoofing(t *testing.T) {
	service := &Service{
		reports: map[string]receivedFullReport{
			"agent-a": {report: nodeprotocol.NodeReport{Clients: []nodeprotocol.ClientCounters{
				// A quota-closed client is absent from the core but its reported
				// durable counter remains part of the uncommitted usage floor.
				{Key: nodeprotocol.NewClientKey(1), Present: false, CounterEpoch: 1, UpBytes: 10, DownBytes: 20},
				{Key: nodeprotocol.NewClientKey(2), Present: true, CounterEpoch: 1, UpBytes: 400, DownBytes: 500},
			}}},
			"agent-b": {report: nodeprotocol.NodeReport{Clients: []nodeprotocol.ClientCounters{
				{Key: nodeprotocol.NewClientKey(2), Present: true, CounterEpoch: 1, UpBytes: 20, DownBytes: 30},
			}}},
			"retired-agent": {report: nodeprotocol.NodeReport{Clients: []nodeprotocol.ClientCounters{
				{Key: nodeprotocol.NewClientKey(1), Present: true, CounterEpoch: 1, UpBytes: 900, DownBytes: 900},
			}}},
		},
		anchors: make(map[int64]nodeprotocol.ClientCounters),
	}
	clients := map[int64]*domain.PSPClient{
		1: {ID: 1, UserID: 101, PanelID: 10, LastCounterEpoch: 1},
		2: {ID: 2, UserID: 202, PanelID: 20, LastCounterEpoch: 1},
	}
	agents := []*domain.NodeAgent{
		{AgentID: "agent-a", PanelID: 10},
		{AgentID: "agent-b", PanelID: 20},
	}

	usage := service.pendingUsage(clients, agents, nil)
	if usage[101] != 30 || usage[202] != 50 {
		t.Fatalf("scoped pending usage = %+v, want user 101=30 and user 202=50", usage)
	}
}

func TestFleetEnvelopeUsesAllOutstandingAgentGrantsAndOldestReport(t *testing.T) {
	now := time.UnixMilli(10_000)
	service := &Service{
		reports: map[string]receivedFullReport{
			"a": {report: nodeprotocol.NodeReport{ReportedAtMS: 99_500}, receivedAtMS: 9_500},
			"b": {report: nodeprotocol.NodeReport{ReportedAtMS: 98_000}, receivedAtMS: 8_000},
		},
		grants: map[string]map[nodeprotocol.ClientKey]int64{
			"b": {nodeprotocol.NewClientKey(2): 300},
		},
	}
	headroom := int64(200)
	asOf, age, overburn := service.recordGrantsAndFleetEnvelope("a", []nodeprotocol.QuotaEntry{{
		Client: nodeprotocol.NewClientKey(1), HeadroomBytes: &headroom,
	}}, now, 8_000)
	if asOf != 8_000 || age != 2_000 || overburn != 500 {
		t.Fatalf("fleet envelope = (%d, %d, %d), want (8000, 2000, 500)", asOf, age, overburn)
	}
}

func TestAggregateCoverageUsesPSPOwnNativeRowsAndTagsStaleEntries(t *testing.T) {
	now := time.UnixMilli(100_000)
	service := &Service{reports: map[string]receivedFullReport{
		"a": {
			report:       nodeprotocol.NodeReport{ReportedAtMS: 9_500_000, Clients: []nodeprotocol.ClientCounters{{Key: nodeprotocol.NewClientKey(1), Present: true}}},
			receivedAtMS: 95_000,
		},
		"b": {
			report:       nodeprotocol.NodeReport{ReportedAtMS: 9_800_000, Clients: []nodeprotocol.ClientCounters{{Key: nodeprotocol.NewClientKey(2), Present: true}}},
			receivedAtMS: 30_000,
		},
	}}
	agents := []*domain.NodeAgent{{AgentID: "a", PanelID: 10}, {AgentID: "b", PanelID: 20}}
	clients := []*domain.PSPClient{
		{ID: 1, UserID: 7, PanelID: 10},
		{ID: 2, UserID: 7, PanelID: 20},
		{ID: 3, UserID: 8, PanelID: 20},
		{ID: 4, UserID: 9, PanelID: 30}, // legacy panel: outside native coverage
	}
	coverage, oldest := service.aggregateCoverage(clients, agents, 60, now)
	if coverage != (nodeprotocol.SegmentCounts{Entries: 3, EntriesStale: 2, Subjects: 2}) || oldest != 30_000 {
		t.Fatalf("aggregate coverage = (%+v, %d)", coverage, oldest)
	}

	delete(service.reports, "b")
	coverage, oldest = service.aggregateCoverage(clients, agents, 60, now)
	if coverage.EntriesStale != 2 || oldest != 0 {
		t.Fatalf("missing agent report coverage = (%+v, %d), want stale rows and unknown aggregate timestamp", coverage, oldest)
	}
}

func TestFullReportFreshnessFailsClosedAcrossControlPlaneClockRollback(t *testing.T) {
	now := time.UnixMilli(100_000)
	if !fullReportStale(100_001, now, 60) {
		t.Fatal("future receipt time after a PSP clock rollback was treated as fresh")
	}
	service := &Service{reports: map[string]receivedFullReport{
		"a": {
			report:       nodeprotocol.NodeReport{Clients: []nodeprotocol.ClientCounters{{Key: nodeprotocol.NewClientKey(1), Present: true}}},
			receivedAtMS: 100_001,
		},
	}}
	coverage, oldest := service.aggregateCoverage(
		[]*domain.PSPClient{{ID: 1, UserID: 7, PanelID: 10}},
		[]*domain.NodeAgent{{AgentID: "a", PanelID: 10}},
		60,
		now,
	)
	if coverage.EntriesStale != 1 || oldest != 0 {
		t.Fatalf("clock-rollback coverage = (%+v, %d), want stale with unknown timestamp", coverage, oldest)
	}
}

func TestSyncRejectsInvalidReportBeforeRepositoryAccess(t *testing.T) {
	service := &Service{}
	_, err := service.Sync(context.Background(), nodeprotocol.NodeReport{AgentID: "agt_bad"})
	if err == nil || !strings.Contains(err.Error(), "have.config is required") {
		t.Fatalf("invalid report error = %v", err)
	}
}

func emptyProtocolHave() map[string]nodeprotocol.StreamState {
	return map[string]nodeprotocol.StreamState{
		nodeprotocol.StreamConfig: {}, nodeprotocol.StreamRoster: {}, nodeprotocol.StreamDirectives: {},
	}
}

var _ ports.NativePanelSnapshotReader = (*Service)(nil)

func TestRosterCapacityWarnsAtTwentyThousandIdentities(t *testing.T) {
	snapshot := &ports.NativeDesiredSnapshot{
		Clients: make([]ports.NativeDesiredClient, 20_001),
	}
	for i := range 19_999 {
		snapshot.Clients[i].Client = &domain.PSPClient{ID: int64(i + 1)}
	}
	if issues := rosterCapacityIssues(snapshot); len(issues) != 0 {
		t.Fatalf("below threshold: got %v", issues)
	}
	snapshot.Clients[19_999].Client = &domain.PSPClient{ID: 20_000}
	issues := rosterCapacityIssues(snapshot)
	if len(issues) != 1 || issues[0].Code != "roster_identity_capacity" {
		t.Fatalf("at threshold: got %v", issues)
	}
}
