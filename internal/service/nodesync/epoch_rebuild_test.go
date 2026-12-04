package nodesync

import (
	"errors"
	"strings"
	"testing"
	"time"

	nodeprotocol "github.com/KazuhaHub/passwall-protocol/protocol"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

// After a database restore the agent holds documents the panel no longer has
// (7:412 against a restored 7:1). The same request must already offer every
// document under the NEW epoch, or the agent would be handed 7:n again and
// refuse it as older than what it holds.
func TestSyncAfterRestoreOffersEveryDocumentUnderTheRebuiltEpoch(t *testing.T) {
	f := newConfigAppliedFixture(t)
	report := func(at time.Duration, have map[string]nodeprotocol.StreamState) nodeprotocol.NodeReport {
		return nodeprotocol.NodeReport{
			AgentID: f.agent.AgentID, ProtocolVersion: nodeprotocol.ProtocolVersion1,
			ReportedAtMS: f.now.Add(at).UnixMilli(), Have: have,
			CoreEngine: "xray", CoreVersion: "26.6.27", CoreState: "running",
		}
	}
	first, err := f.service.Sync(t.Context(), report(0, emptyProtocolHave()))
	if err != nil {
		t.Fatal(err)
	}
	if first.Config.Version.Epoch != f.agent.Epoch {
		t.Fatalf("first epoch = %d, want %d", first.Config.Version.Epoch, f.agent.Epoch)
	}

	ahead := nodeprotocol.StreamState{
		Applied: nodeprotocol.Version{Epoch: f.agent.Epoch, Version: 412}, ETag: nodeprotocol.ETag(strings.Repeat("0", 64)),
	}
	response, err := f.service.Sync(t.Context(), report(time.Second, map[string]nodeprotocol.StreamState{
		nodeprotocol.StreamConfig: ahead, nodeprotocol.StreamRoster: ahead, nodeprotocol.StreamDirectives: ahead,
	}))
	if err != nil {
		t.Fatalf("an agent ahead of a restored panel must be rebuilt, not refused: %v", err)
	}
	want := f.agent.Epoch + 1
	for name, offered := range map[string]nodeprotocol.Version{
		"config": response.Config.Version, "roster": response.Roster.Version, "directives": response.Directives.Version,
	} {
		if offered.Epoch != want {
			t.Errorf("%s offered at epoch %d, want %d", name, offered.Epoch, want)
		}
	}
	if response.Config.Body == nil || response.Roster.Body == nil || response.Directives.Body == nil {
		t.Fatalf("every document must be re-offered with its body: %+v", response)
	}
	if got := response.Roster.Body.MinConfigVersion.Epoch; got != want {
		t.Fatalf("roster minConfigVersion epoch = %d, want %d", got, want)
	}
	if !response.Config.Version.Newer(ahead.Applied) {
		t.Fatalf("offered %s is not newer than what the agent holds (%s)", response.Config.Version, ahead.Applied)
	}

	// Having applied the new epoch, the agent is converged and nothing is bumped
	// again: steady state costs no rebuild.
	settled, err := f.service.Sync(t.Context(), report(2*time.Second, map[string]nodeprotocol.StreamState{
		nodeprotocol.StreamConfig:     {Applied: response.Config.Version, ETag: response.Config.ETag},
		nodeprotocol.StreamRoster:     {Applied: response.Roster.Version, ETag: response.Roster.ETag},
		nodeprotocol.StreamDirectives: {Applied: response.Directives.Version, ETag: response.Directives.ETag},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if settled.Config.Version.Epoch != want || !settled.Config.Unchanged || !settled.Roster.Unchanged {
		t.Fatalf("steady state after rebuild: %+v", settled)
	}
}

// A restore produces exactly one rebuild. An agent build that keeps reporting a
// state the panel never minted must not make the panel rebuild on every poll:
// each rebuild changes the roster body, so the node would reload its core every
// poll. Within the window the report is refused where the operator can see it;
// after it the panel rebuilds again.
func TestRebuildIsLimitedPerAgentAndRecordsAnIssue(t *testing.T) {
	f := newConfigAppliedFixture(t)
	aheadAt := func(at time.Duration, epoch, version uint64) nodeprotocol.NodeReport {
		ahead := nodeprotocol.StreamState{
			Applied: nodeprotocol.Version{Epoch: epoch, Version: version},
			ETag:    nodeprotocol.ETag(strings.Repeat("0", 64)),
		}
		return nodeprotocol.NodeReport{
			AgentID: f.agent.AgentID, ProtocolVersion: nodeprotocol.ProtocolVersion1,
			ReportedAtMS: f.now.Add(at).UnixMilli(), CoreEngine: "xray", CoreVersion: "26.6.27", CoreState: "running",
			Have: map[string]nodeprotocol.StreamState{
				nodeprotocol.StreamConfig: ahead, nodeprotocol.StreamRoster: ahead, nodeprotocol.StreamDirectives: ahead,
			},
		}
	}
	epochNow := func() uint64 {
		agent, err := f.repos.NodeAgent.GetByAgentID(t.Context(), f.agent.AgentID)
		if err != nil {
			t.Fatal(err)
		}
		return agent.Epoch
	}
	if _, err := f.service.Sync(t.Context(), aheadAt(0, f.agent.Epoch, 412)); err != nil {
		t.Fatalf("first rebuild: %v", err)
	}
	// All three streams were ahead, yet the second and third did not trip the
	// limit: the first one's rebuild left them behind.
	if got := epochNow(); got != f.agent.Epoch+1 {
		t.Fatalf("epoch after one sync = %d, want %d (one bump per sync)", got, f.agent.Epoch+1)
	}
	rebuildIssues := func() []*domain.NodeAgentIssue {
		issues, _, err := f.repos.NodeAgentIssue.List(t.Context(), ports.NodeAgentIssueFilter{Code: IssueDesiredStateRebuilt})
		if err != nil {
			t.Fatal(err)
		}
		return issues
	}
	if issues := rebuildIssues(); len(issues) != 1 {
		t.Fatalf("rebuild issues = %+v, want one", issues)
	}

	f.now = f.now.Add(time.Minute)
	_, err := f.service.Sync(t.Context(), aheadAt(time.Minute, f.agent.Epoch+1, 900))
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("second ahead report inside the window = %v, want ErrConflict", err)
	}
	if got := epochNow(); got != f.agent.Epoch+1 {
		t.Fatalf("refused report moved the epoch to %d", got)
	}

	f.now = f.now.Add(rebuildMinInterval)
	if _, err := f.service.Sync(t.Context(), aheadAt(time.Minute+rebuildMinInterval, f.agent.Epoch+1, 900)); err != nil {
		t.Fatalf("rebuild after the window: %v", err)
	}
	if got := epochNow(); got != f.agent.Epoch+2 {
		t.Fatalf("epoch after the window = %d, want %d", got, f.agent.Epoch+2)
	}
	// The stored detail is stable per (agent, stream), so a repeat upserts the
	// same row instead of growing the table by one row per rebuild.
	if issues := rebuildIssues(); len(issues) != 1 {
		t.Fatalf("a second rebuild added issue rows: %+v", issues)
	}
}

// Panel restored to epoch E; the node holds config E:12 (ahead) and a roster
// E+1:2 from a bump made before the restore. The config rebuild moves the agent
// to E+1, and the roster is then ahead again. One sync must settle both, or the
// first rebuild would be committed and every later sync refused.
func TestOneSyncMayRebuildEveryStreamThatIsStillAhead(t *testing.T) {
	f := newConfigAppliedFixture(t)
	stale := nodeprotocol.ETag(strings.Repeat("0", 64))
	report := func(at time.Duration, have map[string]nodeprotocol.StreamState) nodeprotocol.NodeReport {
		return nodeprotocol.NodeReport{
			AgentID: f.agent.AgentID, ProtocolVersion: nodeprotocol.ProtocolVersion1,
			ReportedAtMS: f.now.Add(at).UnixMilli(), CoreEngine: "xray", CoreVersion: "26.6.27", CoreState: "running",
			Have: have,
		}
	}
	e := f.agent.Epoch
	response, err := f.service.Sync(t.Context(), report(0, map[string]nodeprotocol.StreamState{
		nodeprotocol.StreamConfig:     {Applied: nodeprotocol.Version{Epoch: e, Version: 12}, ETag: stale},
		nodeprotocol.StreamRoster:     {Applied: nodeprotocol.Version{Epoch: e + 1, Version: 2}, ETag: stale},
		nodeprotocol.StreamDirectives: {},
	}))
	if err != nil {
		t.Fatalf("a sync whose streams are all ahead must settle in one go: %v", err)
	}
	for name, offered := range map[string]nodeprotocol.Version{
		"config": response.Config.Version, "roster": response.Roster.Version, "directives": response.Directives.Version,
	} {
		if offered.Epoch != e+2 {
			t.Errorf("%s offered at epoch %d, want %d", name, offered.Epoch, e+2)
		}
	}
	if response.Config.Body == nil || response.Roster.Body == nil || response.Directives.Body == nil {
		t.Fatalf("every document must be offered with its body: %+v", response)
	}
	agent, err := f.repos.NodeAgent.GetByAgentID(t.Context(), f.agent.AgentID)
	if err != nil || agent.Epoch != e+2 {
		t.Fatalf("epoch = (%+v, %v), want %d", agent, err, e+2)
	}

	// The window was started by that sync: the next ahead report is refused.
	f.now = f.now.Add(time.Minute)
	ahead := nodeprotocol.StreamState{Applied: nodeprotocol.Version{Epoch: e + 2, Version: 900}, ETag: stale}
	_, err = f.service.Sync(t.Context(), report(time.Minute, map[string]nodeprotocol.StreamState{
		nodeprotocol.StreamConfig: ahead, nodeprotocol.StreamRoster: ahead, nodeprotocol.StreamDirectives: ahead,
	}))
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("ahead report inside the window = %v, want ErrConflict", err)
	}
}

func TestPruneAgentsForgetsRebuildTimes(t *testing.T) {
	s := &Service{}
	now := time.Now()
	s.noteRebuild("agt_live", now)
	s.noteRebuild("agt_gone", now)
	s.PruneAgents(map[string]bool{"agt_live": true})
	if s.rebuildAllowed("agt_live", now) || !s.rebuildAllowed("agt_gone", now) {
		t.Fatalf("rebuild times after prune: %v", s.rebuilds)
	}
}
