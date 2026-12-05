package sqlstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	nodeprotocol "github.com/KazuhaHub/passwall-protocol/protocol"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

func TestNodeAgentCreateMintsAllStreamsAndStoresOnlyDigest(t *testing.T) {
	db, err := openTestDB(t)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureTestSchema(db); err != nil {
		t.Fatal(err)
	}
	repo := NewRepos(db).NodeAgent
	agent := &domain.NodeAgent{
		AgentID: "agt_01", PanelID: 10,
		CredentialSHA256: strings.Repeat("ab", 32),
	}
	if err := repo.Create(context.Background(), agent); err != nil {
		t.Fatal(err)
	}
	if agent.ID == 0 || agent.Epoch != 1 {
		t.Fatalf("created agent = %+v", agent)
	}
	if agent.DesiredCoreEngine != domain.NodeCoreXray {
		t.Fatalf("default desired core engine = %q", agent.DesiredCoreEngine)
	}
	agents, err := repo.List(context.Background())
	if err != nil || len(agents) != 1 || agents[0].AgentID != agent.AgentID {
		t.Fatalf("agent list = (%+v, %v)", agents, err)
	}
	pageAgents, err := repo.ListByPanelIDs(context.Background(), []int64{agent.PanelID, agent.PanelID + 1})
	if err != nil || len(pageAgents) != 1 || pageAgents[0].AgentID != agent.AgentID {
		t.Fatalf("page-scoped agent list = (%+v, %v)", pageAgents, err)
	}
	emptyAgents, err := repo.ListByPanelIDs(context.Background(), nil)
	if err != nil || len(emptyAgents) != 0 {
		t.Fatalf("empty page-scoped agent list = (%+v, %v)", emptyAgents, err)
	}
	streams, err := repo.ListStreams(context.Background(), agent.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	if len(streams) != 3 {
		t.Fatalf("stream count = %d, want exactly 3", len(streams))
	}
	for _, stream := range streams {
		if !stream.Stream.Valid() || stream.DesiredVersion != 0 || stream.DesiredETag != "" {
			t.Fatalf("invalid initial stream: %+v", stream)
		}
	}
}

func TestNodeAgentCredentialLookupUsesDigestAndDigestIsUnique(t *testing.T) {
	db, err := openTestDB(t)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureTestSchema(db); err != nil {
		t.Fatal(err)
	}
	repo := NewRepos(db).NodeAgent
	digest := sha256.Sum256([]byte("a sufficiently long opaque node credential"))
	hexDigest := hex.EncodeToString(digest[:])
	first := &domain.NodeAgent{AgentID: "agt_auth_1", PanelID: 101, CredentialSHA256: hexDigest}
	if err := repo.Create(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	loaded, err := repo.GetByCredentialSHA256(context.Background(), hexDigest)
	if err != nil || loaded.AgentID != first.AgentID {
		t.Fatalf("credential lookup = (%+v, %v)", loaded, err)
	}
	duplicate := &domain.NodeAgent{AgentID: "agt_auth_2", PanelID: 102, CredentialSHA256: hexDigest}
	if err := repo.Create(context.Background(), duplicate); err == nil {
		t.Fatal("duplicate credential digest was accepted")
	}
}

func TestNodeAgentCoreSelectionUsesColumnScopedUpdate(t *testing.T) {
	db, err := openTestDB(t)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureTestSchema(db); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	repo := NewRepos(db).NodeAgent
	agent := &domain.NodeAgent{
		AgentID: "agt_core", PanelID: 15, CredentialSHA256: strings.Repeat("12", 32),
	}
	if err := repo.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateCoreSelection(ctx, agent.AgentID, domain.NodeCoreXray, "26.9.9", true); err != nil {
		t.Fatal(err)
	}
	loaded, err := repo.GetByAgentID(ctx, agent.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.DesiredCoreEngine != domain.NodeCoreXray || loaded.DesiredCoreVersion != "26.9.9" || !loaded.AllowRestrictedReality || loaded.CredentialSHA256 != agent.CredentialSHA256 {
		t.Fatalf("updated agent = %+v", loaded)
	}
	if err := repo.UpdateCoreSelection(ctx, agent.AgentID, domain.NodeCoreSingBox, "1.14.0", false); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateCoreObservation(ctx, agent.AgentID, domain.NodeCoreSingBox); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateCoreSelection(ctx, agent.AgentID, domain.NodeCoreSingBox, "1.14.0", false); err != nil {
		t.Fatalf("idempotent core selection: %v", err)
	}
	if err := repo.UpdateCoreObservation(ctx, agent.AgentID, domain.NodeCoreSingBox); err != nil {
		t.Fatalf("idempotent core observation: %v", err)
	}
	loaded, err = repo.GetByAgentID(ctx, agent.AgentID)
	if err != nil || loaded.DesiredCoreEngine != domain.NodeCoreSingBox || loaded.DesiredCoreVersion != "1.14.0" ||
		loaded.AllowRestrictedReality || loaded.ObservedCoreEngine != domain.NodeCoreSingBox {
		t.Fatalf("sing-box agent = (%+v, %v)", loaded, err)
	}
	if err := repo.UpdateCoreObservation(ctx, "agt_missing", domain.NodeCoreXray); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing agent observation error = %v", err)
	}
}

func TestNodeAgentProtocolObservationIsCanonicalAndColumnScoped(t *testing.T) {
	db, err := openTestDB(t)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureTestSchema(db); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	repo := NewRepos(db).NodeAgent
	agent := &domain.NodeAgent{
		AgentID: "agt_protocol", PanelID: 151, CredentialSHA256: strings.Repeat("34", 32),
		DesiredCoreVersion: "26.7.28",
	}
	if err := repo.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	// SQL timestamp precision differs across supported dialects. Protocol
	// observations only need wall-clock ordering, so keep the fixture portable.
	observedAt := time.Date(2026, 9, 16, 12, 0, 0, 0, time.UTC)
	capabilities := []string{
		nodeprotocol.TaskCapability(nodeprotocol.TaskKindAgentUpgradeV1),
		nodeprotocol.CapabilityTaskExpiryV1,
		nodeprotocol.CapabilityTaskExecutionV1,
	}
	if err := repo.UpdateProtocolObservation(ctx, agent.AgentID, nodeprotocol.ProtocolVersion1, capabilities, observedAt); err != nil {
		t.Fatal(err)
	}
	loaded, err := repo.GetByAgentID(ctx, agent.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	wantCapabilities := nodeprotocol.AgentUpgradeCapabilities()
	sort.Strings(wantCapabilities)
	if loaded.ObservedProtocolVersion != nodeprotocol.ProtocolVersion1 ||
		!reflect.DeepEqual(loaded.ObservedCapabilities, wantCapabilities) ||
		loaded.ProtocolObservedAt == nil || !loaded.ProtocolObservedAt.Equal(observedAt) ||
		loaded.DesiredCoreVersion != agent.DesiredCoreVersion || loaded.CredentialSHA256 != agent.CredentialSHA256 {
		t.Fatalf("protocol observation = %+v, want caps=%v at=%v", loaded, wantCapabilities, observedAt)
	}
	if err := repo.UpdateProtocolObservation(ctx, agent.AgentID, 0, nil, observedAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	loaded, err = repo.GetByAgentID(ctx, agent.AgentID)
	if err != nil || loaded.ProtocolObservedAt == nil || !loaded.ProtocolObservedAt.Equal(observedAt.Add(time.Minute)) ||
		loaded.ObservedProtocolVersion != 0 || len(loaded.ObservedCapabilities) != 0 {
		t.Fatalf("withdrawn capabilities = (%+v, %v)", loaded, err)
	}
	if err := repo.UpdateProtocolObservation(ctx, "agt_missing", 1, nil, observedAt); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing agent protocol observation error = %v", err)
	}
}

func TestNodeAgentMintStreamIsContentIdempotentAndConvergesByETag(t *testing.T) {
	db, err := openTestDB(t)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureTestSchema(db); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	repo := NewRepos(db).NodeAgent
	agent := &domain.NodeAgent{
		AgentID: "agt_02", PanelID: 11,
		CredentialSHA256: strings.Repeat("cd", 32),
	}
	if err := repo.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)
	bodyA := []byte(`{"clients":[],"coverage":{"entries":0}}`)
	first, minted, err := repo.MintStream(ctx, agent.AgentID, domain.NodeAgentStreamRoster, bodyA, now)
	if err != nil || !minted {
		t.Fatalf("first mint = (%+v, %v, %v)", first, minted, err)
	}
	second, minted, err := repo.MintStream(ctx, agent.AgentID, domain.NodeAgentStreamRoster, bodyA, now.Add(time.Minute))
	if err != nil || minted {
		t.Fatalf("same-content mint = (%+v, %v, %v)", second, minted, err)
	}
	if second.DesiredVersion != first.DesiredVersion || second.DesiredETag != first.DesiredETag {
		t.Fatalf("same input advanced identity: first=%+v second=%+v", first, second)
	}

	bodyB := []byte(`{"clients":[{"key":"cli_7"}],"coverage":{"entries":1}}`)
	third, minted, err := repo.MintStream(ctx, agent.AgentID, domain.NodeAgentStreamRoster, bodyB, now.Add(2*time.Minute))
	if err != nil || !minted || third.DesiredVersion != first.DesiredVersion+1 {
		t.Fatalf("changed mint = (%+v, %v, %v)", third, minted, err)
	}
	rollback, minted, err := repo.MintStream(ctx, agent.AgentID, domain.NodeAgentStreamRoster, bodyA, now.Add(3*time.Minute))
	if err != nil || !minted || rollback.DesiredVersion != third.DesiredVersion+1 {
		t.Fatalf("rollback mint = (%+v, %v, %v)", rollback, minted, err)
	}

	// The agent still holds A from v1. Desired is A again at v3, so ETag says
	// converged even though versions differ. A version comparison would lie.
	if _, err := repo.RecordApplied(ctx, agent.AgentID, domain.NodeAgentStreamRoster,
		agent.Epoch, first.DesiredVersion, first.DesiredETag, now.Add(4*time.Minute), true); err != nil {
		t.Fatal(err)
	}
	final, err := repo.GetStream(ctx, agent.AgentID, domain.NodeAgentStreamRoster)
	if err != nil {
		t.Fatal(err)
	}
	if !final.Converged() || final.PendingSince != nil || final.AppliedVersion == final.DesiredVersion {
		t.Fatalf("ETag convergence not preserved across A/B/A: %+v", final)
	}
	if final.AppliedEpoch != agent.Epoch {
		t.Fatalf("applied epoch = %d, want %d", final.AppliedEpoch, agent.Epoch)
	}
	loaded, err := repo.GetByAgentID(ctx, agent.AgentID)
	if err != nil || loaded.LastSeen == nil || !loaded.LastSeen.Equal(now.Add(4*time.Minute)) {
		t.Fatalf("agent last_seen not updated: (%+v, %v)", loaded, err)
	}
}

func TestNodeAgentRejectsPlaintextCredential(t *testing.T) {
	db, err := openTestDB(t)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureTestSchema(db); err != nil {
		t.Fatal(err)
	}
	err = NewRepos(db).NodeAgent.Create(context.Background(), &domain.NodeAgent{
		AgentID: "agt_bad", PanelID: 12, CredentialSHA256: "plaintext-secret",
	})
	if err == nil {
		t.Fatal("plaintext registration credential was accepted for persistence")
	}
}

// A report the panel did not mint is not an error: it is what a database
// restore looks like from the panel's side, and rejecting it would strand the
// node forever. The panel rebuilds its history instead, by moving the agent to
// a fresh epoch.
func TestNodeAgentRecordAppliedRebuildsEpochWhenAgentIsAhead(t *testing.T) {
	staleETag := strings.Repeat("0", 64)
	tests := []struct {
		name      string
		epochOff  uint64 // reported epoch = agent.Epoch + epochOff
		versionOf int64  // reported version = desired + versionOf
		etag      func(desired string) string
		wantEpoch func(agentEpoch uint64) uint64
	}{
		{name: "same epoch, version above desired", versionOf: 1,
			etag:      func(string) string { return staleETag },
			wantEpoch: func(e uint64) uint64 { return e + 1 }},
		{name: "same epoch and version, different etag", versionOf: 0,
			etag:      func(string) string { return staleETag },
			wantEpoch: func(e uint64) uint64 { return e + 1 }},
		{name: "reported epoch above the panel's", epochOff: 1, versionOf: -1,
			etag:      func(string) string { return staleETag },
			wantEpoch: func(e uint64) uint64 { return e + 2 }}, // reported+1
	}
	for n, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			db, err := openTestDB(t)
			if err != nil {
				t.Fatal(err)
			}
			if err := ensureTestSchema(db); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			repo := NewRepos(db).NodeAgent
			agent := &domain.NodeAgent{
				AgentID: "agt_rebuild", PanelID: int64(100 + n),
				CredentialSHA256: strings.Repeat("ef", 32),
			}
			if err := repo.Create(ctx, agent); err != nil {
				t.Fatal(err)
			}
			now := time.Date(2026, 9, 9, 13, 0, 0, 0, time.UTC)
			desired, _, err := repo.MintStream(ctx, agent.AgentID, domain.NodeAgentStreamRoster, []byte(`{"clients":[]}`), now)
			if err != nil {
				t.Fatal(err)
			}
			seen := now.Add(time.Minute)
			if _, err := repo.RecordApplied(ctx, agent.AgentID, domain.NodeAgentStreamRoster,
				agent.Epoch+test.epochOff, uint64(int64(desired.DesiredVersion)+test.versionOf),
				test.etag(desired.DesiredETag), seen, true); err != nil {
				t.Fatalf("a restored panel must rebuild, not refuse: %v", err)
			}
			loaded, err := repo.GetByAgentID(ctx, agent.AgentID)
			if err != nil {
				t.Fatal(err)
			}
			if want := test.wantEpoch(agent.Epoch); loaded.Epoch != want {
				t.Fatalf("epoch = %d, want %d", loaded.Epoch, want)
			}
			if loaded.LastSeen == nil || !loaded.LastSeen.Equal(seen) {
				t.Fatalf("last_seen not refreshed: %+v", loaded.LastSeen)
			}
			stream, err := repo.GetStream(ctx, agent.AgentID, domain.NodeAgentStreamRoster)
			if err != nil {
				t.Fatal(err)
			}
			if stream.Converged() || stream.PendingSince == nil {
				t.Fatalf("stream must stay pending under the new epoch: %+v", stream)
			}
			if stream.DesiredVersion != desired.DesiredVersion || stream.DesiredETag != desired.DesiredETag {
				t.Fatalf("rebuild rewrote the desired document: %+v", stream)
			}
			// Once the agent holds the new epoch's document the stream converges.
			if _, err := repo.RecordApplied(ctx, agent.AgentID, domain.NodeAgentStreamRoster,
				loaded.Epoch, desired.DesiredVersion, desired.DesiredETag, seen.Add(time.Minute), true); err != nil {
				t.Fatal(err)
			}
			after, _ := repo.GetByAgentID(ctx, agent.AgentID)
			stream, _ = repo.GetStream(ctx, agent.AgentID, domain.NodeAgentStreamRoster)
			if after.Epoch != loaded.Epoch || !stream.Converged() || stream.PendingSince != nil {
				t.Fatalf("steady state after rebuild: epoch=%d stream=%+v", after.Epoch, stream)
			}
		})
	}
}

func TestNodeAgentRecordAppliedKeepsBehindAndEqualCasesUnchanged(t *testing.T) {
	db, err := openTestDB(t)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureTestSchema(db); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	repo := NewRepos(db).NodeAgent
	agent := &domain.NodeAgent{AgentID: "agt_steady", PanelID: 120, CredentialSHA256: strings.Repeat("ab", 32)}
	if err := repo.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 9, 13, 0, 0, 0, time.UTC)
	first, _, err := repo.MintStream(ctx, agent.AgentID, domain.NodeAgentStreamRoster, []byte(`{"a":1}`), now)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := repo.MintStream(ctx, agent.AgentID, domain.NodeAgentStreamRoster, []byte(`{"a":2}`), now)
	if err != nil {
		t.Fatal(err)
	}
	// Behind, same epoch: recorded, not converged, epoch untouched.
	if _, err := repo.RecordApplied(ctx, agent.AgentID, domain.NodeAgentStreamRoster,
		agent.Epoch, first.DesiredVersion, first.DesiredETag, now.Add(time.Minute), true); err != nil {
		t.Fatal(err)
	}
	// Equal: converged.
	if _, err := repo.RecordApplied(ctx, agent.AgentID, domain.NodeAgentStreamRoster,
		agent.Epoch, second.DesiredVersion, second.DesiredETag, now.Add(2*time.Minute), true); err != nil {
		t.Fatal(err)
	}
	loaded, _ := repo.GetByAgentID(ctx, agent.AgentID)
	stream, _ := repo.GetStream(ctx, agent.AgentID, domain.NodeAgentStreamRoster)
	if loaded.Epoch != agent.Epoch || !stream.Converged() || stream.PendingSince != nil {
		t.Fatalf("steady state disturbed: epoch=%d stream=%+v", loaded.Epoch, stream)
	}
}

func TestNodeAgentRecordAppliedStillRejectsMalformedArguments(t *testing.T) {
	db, err := openTestDB(t)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureTestSchema(db); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	repo := NewRepos(db).NodeAgent
	agent := &domain.NodeAgent{AgentID: "agt_malformed", PanelID: 121, CredentialSHA256: strings.Repeat("cd", 32)}
	if err := repo.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err := repo.RecordApplied(ctx, "", domain.NodeAgentStreamRoster, 1, 1, "x", now, true); err == nil {
		t.Fatal("empty agent was accepted")
	}
	if _, err := repo.RecordApplied(ctx, agent.AgentID, domain.NodeAgentStreamName("bogus"), 1, 1, "x", now, true); err == nil {
		t.Fatal("unknown stream was accepted")
	}
}

// The caller owns the rate limit. A refused rebuild leaves the agent exactly as
// it was (last_seen included, the transaction rolls back) and says why with a
// sentinel the caller can classify.
func TestNodeAgentRecordAppliedHonoursARefusedRebuild(t *testing.T) {
	db, err := openTestDB(t)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureTestSchema(db); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	repo := NewRepos(db).NodeAgent
	agent := &domain.NodeAgent{AgentID: "agt_refused", PanelID: 122, CredentialSHA256: strings.Repeat("12", 32)}
	if err := repo.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 9, 13, 0, 0, 0, time.UTC)
	desired, _, err := repo.MintStream(ctx, agent.AgentID, domain.NodeAgentStreamRoster, []byte(`{"a":1}`), now)
	if err != nil {
		t.Fatal(err)
	}
	rebuilt, err := repo.RecordApplied(ctx, agent.AgentID, domain.NodeAgentStreamRoster,
		agent.Epoch, desired.DesiredVersion+5, strings.Repeat("0", 64), now.Add(time.Minute), false)
	if rebuilt || !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("refused rebuild = (%v, %v), want (false, ErrConflict)", rebuilt, err)
	}
	loaded, _ := repo.GetByAgentID(ctx, agent.AgentID)
	stream, _ := repo.GetStream(ctx, agent.AgentID, domain.NodeAgentStreamRoster)
	if loaded.Epoch != agent.Epoch || loaded.LastSeen != nil || stream.AppliedVersion != 0 {
		t.Fatalf("refused rebuild changed state: agent=%+v stream=%+v", loaded, stream)
	}
	// An ordinary report is unaffected by the flag and never reports a rebuild.
	rebuilt, err = repo.RecordApplied(ctx, agent.AgentID, domain.NodeAgentStreamRoster,
		agent.Epoch, desired.DesiredVersion, desired.DesiredETag, now.Add(2*time.Minute), false)
	if rebuilt || err != nil {
		t.Fatalf("ordinary report = (%v, %v)", rebuilt, err)
	}
	rebuilt, err = repo.RecordApplied(ctx, agent.AgentID, domain.NodeAgentStreamRoster,
		agent.Epoch, desired.DesiredVersion+5, strings.Repeat("0", 64), now.Add(3*time.Minute), true)
	if !rebuilt || err != nil {
		t.Fatalf("allowed rebuild = (%v, %v)", rebuilt, err)
	}
}

// Only a report that NEEDS a rebuild can be refused for overflow. One bad
// report must not turn every later honest report at the top epoch into an error.
func TestNodeAgentRecordAppliedOverflowOnlyRefusesWhatNeedsARebuild(t *testing.T) {
	db, err := openTestDB(t)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureTestSchema(db); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	repo := NewRepos(db).NodeAgent
	agent := &domain.NodeAgent{AgentID: "agt_top", PanelID: 123, CredentialSHA256: strings.Repeat("34", 32)}
	if err := repo.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 9, 13, 0, 0, 0, time.UTC)
	desired, _, err := repo.MintStream(ctx, agent.AgentID, domain.NodeAgentStreamRoster, []byte(`{"a":1}`), now)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&nodeAgentRow{}).Where("agent_id = ?", agent.AgentID).Update("epoch", uint64(math.MaxInt64)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := repo.RecordApplied(ctx, agent.AgentID, domain.NodeAgentStreamRoster,
		math.MaxInt64, desired.DesiredVersion, desired.DesiredETag, now.Add(time.Minute), true); err != nil {
		t.Fatalf("an ordinary report at the top epoch must keep working: %v", err)
	}
	if _, err := repo.RecordApplied(ctx, agent.AgentID, domain.NodeAgentStreamRoster,
		1, 1, "", now.Add(2*time.Minute), true); err != nil {
		t.Fatalf("a behind report at the top epoch must keep working: %v", err)
	}
	for _, reported := range []uint64{math.MaxInt64, math.MaxUint64} {
		rebuilt, err := repo.RecordApplied(ctx, agent.AgentID, domain.NodeAgentStreamRoster,
			reported, desired.DesiredVersion+1, strings.Repeat("0", 64), now.Add(3*time.Minute), true)
		if rebuilt || err == nil {
			t.Fatalf("a rebuild past the top epoch was accepted: (%v, %v)", rebuilt, err)
		}
	}
	loaded, _ := repo.GetByAgentID(ctx, agent.AgentID)
	if loaded.Epoch != math.MaxInt64 {
		t.Fatalf("epoch moved to %d", loaded.Epoch)
	}
}
