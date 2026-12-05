package sqlstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	nodeprotocol "github.com/KazuhaHub/passwall-protocol/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	pkglog "github.com/KazuhaHub/passwall-sub-panel/internal/pkg/log"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

type nodeAgentRow struct {
	ID               int64  `gorm:"primaryKey;autoIncrement"`
	AgentID          string `gorm:"size:64;not null;uniqueIndex"`
	PanelID          int64  `gorm:"not null;uniqueIndex"`
	Epoch            uint64 `gorm:"not null;default:1"`
	CredentialSHA256 string `gorm:"size:64;not null;uniqueIndex"`
	// Nullable TEXT preserves digest-only legacy records. This private field
	// is omitted by ordinary agent reads and never mapped into domain.NodeAgent.
	CredentialCiphertext    *string     `gorm:"type:text" json:"-"`
	ObservedProtocolVersion int         `gorm:"not null;default:0"`
	ObservedCapabilities    jsonStrings `gorm:"type:text"`
	ProtocolObservedAt      *time.Time
	DesiredCoreEngine       string `gorm:"size:16;not null;default:'xray'"`
	DesiredCoreVersion      string `gorm:"size:32;not null;default:''"`
	AllowRestrictedReality  bool   `gorm:"not null;default:false"`
	ObservedCoreEngine      string `gorm:"size:16;not null;default:''"`
	ObservedAddress         string `gorm:"size:64;not null;default:''"`
	// InterfaceAddresses are the public addresses the agent reported for its own
	// interfaces (source guard, ADR 0044). Nullable text: a column added by
	// AutoMigrate to rows that never had it reads as none.
	InterfaceAddresses jsonStrings `gorm:"type:text"`
	LastSeen           *time.Time
	// Refusal columns are separate from the observation columns on purpose; see
	// domain.NodeAgent. Nullable so "never refused" is distinguishable from
	// "refused reporting generation 0", which is the legacy spelling of v1.
	RefusedProtocolVersion *int
	RefusedReason          string `gorm:"size:32;not null;default:''"`
	RefusedFirstAt         *time.Time
	RefusedAt              *time.Time
	CreatedAt              time.Time
	UpdatedAt              time.Time
}

func (nodeAgentRow) TableName() string { return "node_agents" }

type nodeAgentStreamRow struct {
	ID      int64  `gorm:"primaryKey;autoIncrement"`
	AgentID string `gorm:"size:64;not null;uniqueIndex:uk_node_agent_stream,priority:1"`
	Stream  string `gorm:"size:16;not null;uniqueIndex:uk_node_agent_stream,priority:2"`

	DesiredVersion uint64 `gorm:"not null;default:0"`
	DesiredETag    string `gorm:"column:desired_etag;size:64;not null;default:''"`
	DesiredBody    []byte

	AppliedVersion uint64 `gorm:"not null;default:0"`
	AppliedEpoch   uint64 `gorm:"not null;default:0"`
	AppliedETag    string `gorm:"column:applied_etag;size:64;not null;default:''"`
	PendingSince   *time.Time
	LastSeen       *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (nodeAgentStreamRow) TableName() string { return "node_agent_streams" }

type nodeAgentRepo struct{ db *gorm.DB }

func (r *nodeAgentRepo) Create(ctx context.Context, agent *domain.NodeAgent) error {
	if err := validateNewNodeAgent(agent); err != nil {
		return err
	}
	copy := *agent
	var row *nodeAgentRow
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		row, err = createNodeAgentRows(tx, &copy)
		return err
	})
	if err != nil {
		return err
	}
	applyCreatedNodeAgent(agent, row)
	return nil
}

func validateNewNodeAgent(agent *domain.NodeAgent) error {
	if agent == nil || agent.AgentID == "" || agent.PanelID == 0 {
		return errors.New("create node agent: agent ID and panel ID required")
	}
	if len(agent.CredentialSHA256) != sha256.Size*2 {
		return errors.New("create node agent: credential must be a SHA-256 hex digest")
	}
	if _, err := hex.DecodeString(agent.CredentialSHA256); err != nil {
		return errors.New("create node agent: credential must be a SHA-256 hex digest")
	}
	agent.DesiredCoreEngine = domain.NormalizeNodeCoreEngine(agent.DesiredCoreEngine)
	if !agent.DesiredCoreEngine.Valid() {
		return errors.New("create node agent: desired core engine is unsupported")
	}
	if agent.ObservedCoreEngine != "" && !agent.ObservedCoreEngine.Valid() {
		return errors.New("create node agent: observed core engine is unsupported")
	}
	if agent.ProtocolObservedAt == nil {
		if agent.ObservedProtocolVersion != 0 || len(agent.ObservedCapabilities) != 0 {
			return errors.New("create node agent: protocol observation time is required with observed protocol data")
		}
	} else {
		if agent.ProtocolObservedAt.IsZero() {
			return errors.New("create node agent: protocol observation time is invalid")
		}
		canonical, err := canonicalProtocolCapabilities(agent.ObservedProtocolVersion, agent.ObservedCapabilities)
		if err != nil {
			return fmt.Errorf("create node agent: %w", err)
		}
		agent.ObservedCapabilities = canonical
		observedAt := agent.ProtocolObservedAt.UTC()
		agent.ProtocolObservedAt = &observedAt
	}
	agent.CredentialSHA256 = strings.ToLower(agent.CredentialSHA256)
	return nil
}

func createNodeAgentRows(tx *gorm.DB, agent *domain.NodeAgent) (*nodeAgentRow, error) {
	epoch := agent.Epoch
	if epoch == 0 {
		epoch = 1
	}
	row := &nodeAgentRow{
		AgentID: agent.AgentID, PanelID: agent.PanelID, Epoch: epoch,
		CredentialSHA256:        agent.CredentialSHA256,
		ObservedProtocolVersion: agent.ObservedProtocolVersion,
		ObservedCapabilities:    append(jsonStrings(nil), agent.ObservedCapabilities...),
		ProtocolObservedAt:      agent.ProtocolObservedAt,
		DesiredCoreEngine:       string(agent.DesiredCoreEngine),
		DesiredCoreVersion:      agent.DesiredCoreVersion,
		AllowRestrictedReality:  agent.AllowRestrictedReality,
		ObservedCoreEngine:      string(agent.ObservedCoreEngine),
		LastSeen:                agent.LastSeen,
	}
	if err := tx.Create(row).Error; err != nil {
		return nil, err
	}
	for _, stream := range []domain.NodeAgentStreamName{
		domain.NodeAgentStreamConfig,
		domain.NodeAgentStreamRoster,
		domain.NodeAgentStreamDirectives,
	} {
		if err := tx.Create(&nodeAgentStreamRow{AgentID: agent.AgentID, Stream: string(stream)}).Error; err != nil {
			return nil, err
		}
	}
	return row, nil
}

func applyCreatedNodeAgent(agent *domain.NodeAgent, row *nodeAgentRow) {
	agent.ID = row.ID
	agent.Epoch = row.Epoch
	agent.CredentialSHA256 = row.CredentialSHA256
	agent.ObservedProtocolVersion = row.ObservedProtocolVersion
	agent.ObservedCapabilities = append([]string(nil), row.ObservedCapabilities...)
	agent.ProtocolObservedAt = row.ProtocolObservedAt
	agent.DesiredCoreEngine = domain.NormalizeNodeCoreEngine(domain.NodeCoreEngine(row.DesiredCoreEngine))
	agent.DesiredCoreVersion = row.DesiredCoreVersion
	agent.AllowRestrictedReality = row.AllowRestrictedReality
	agent.ObservedCoreEngine = domain.NodeCoreEngine(row.ObservedCoreEngine)
	agent.CreatedAt = row.CreatedAt
	agent.UpdatedAt = row.UpdatedAt
}

func rowToNodeAgent(row *nodeAgentRow) *domain.NodeAgent {
	return &domain.NodeAgent{
		ID: row.ID, AgentID: row.AgentID, PanelID: row.PanelID, Epoch: row.Epoch,
		CredentialSHA256:        row.CredentialSHA256,
		ObservedProtocolVersion: row.ObservedProtocolVersion,
		ObservedCapabilities:    append([]string(nil), row.ObservedCapabilities...),
		ProtocolObservedAt:      row.ProtocolObservedAt,
		DesiredCoreEngine:       domain.NormalizeNodeCoreEngine(domain.NodeCoreEngine(row.DesiredCoreEngine)),
		DesiredCoreVersion:      row.DesiredCoreVersion,
		AllowRestrictedReality:  row.AllowRestrictedReality,
		ObservedCoreEngine:      domain.NodeCoreEngine(row.ObservedCoreEngine),
		ObservedAddress:         row.ObservedAddress,
		InterfaceAddresses:      append([]string(nil), row.InterfaceAddresses...),
		LastSeen:                row.LastSeen,
		RefusedProtocolVersion:  row.RefusedProtocolVersion,
		RefusedReason:           row.RefusedReason,
		RefusedFirstAt:          row.RefusedFirstAt,
		RefusedAt:               row.RefusedAt,
		CreatedAt:               row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func (r *nodeAgentRepo) List(ctx context.Context) ([]*domain.NodeAgent, error) {
	var rows []nodeAgentRow
	if err := r.db.WithContext(ctx).Omit("CredentialCiphertext").Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*domain.NodeAgent, len(rows))
	for i := range rows {
		out[i] = rowToNodeAgent(&rows[i])
	}
	return out, nil
}

func (r *nodeAgentRepo) ListByPanelIDs(ctx context.Context, panelIDs []int64) ([]*domain.NodeAgent, error) {
	if len(panelIDs) == 0 {
		return []*domain.NodeAgent{}, nil
	}
	var rows []nodeAgentRow
	if err := r.db.WithContext(ctx).Omit("CredentialCiphertext").Where("panel_id IN ?", panelIDs).Order("panel_id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*domain.NodeAgent, len(rows))
	for i := range rows {
		out[i] = rowToNodeAgent(&rows[i])
	}
	return out, nil
}

func streamRowToDomain(row *nodeAgentStreamRow) *domain.NodeAgentStream {
	body := append([]byte(nil), row.DesiredBody...)
	return &domain.NodeAgentStream{
		AgentID: row.AgentID, Stream: domain.NodeAgentStreamName(row.Stream),
		DesiredVersion: row.DesiredVersion, DesiredETag: row.DesiredETag, DesiredBody: body,
		AppliedVersion: row.AppliedVersion, AppliedEpoch: row.AppliedEpoch, AppliedETag: row.AppliedETag,
		PendingSince: row.PendingSince, LastSeen: row.LastSeen,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func (r *nodeAgentRepo) GetByAgentID(ctx context.Context, agentID string) (*domain.NodeAgent, error) {
	var row nodeAgentRow
	if err := r.db.WithContext(ctx).Omit("CredentialCiphertext").Where("agent_id = ?", agentID).First(&row).Error; err != nil {
		return nil, wrapNotFound(err)
	}
	return rowToNodeAgent(&row), nil
}

func (r *nodeAgentRepo) GetByCredentialSHA256(ctx context.Context, digest string) (*domain.NodeAgent, error) {
	if len(digest) != sha256.Size*2 {
		return nil, domain.ErrNotFound
	}
	var row nodeAgentRow
	if err := r.db.WithContext(ctx).Omit("CredentialCiphertext").Where("credential_sha256 = ?", strings.ToLower(digest)).First(&row).Error; err != nil {
		return nil, wrapNotFound(err)
	}
	return rowToNodeAgent(&row), nil
}

func (r *nodeAgentRepo) GetByPanelID(ctx context.Context, panelID int64) (*domain.NodeAgent, error) {
	var row nodeAgentRow
	if err := r.db.WithContext(ctx).Omit("CredentialCiphertext").Where("panel_id = ?", panelID).First(&row).Error; err != nil {
		return nil, wrapNotFound(err)
	}
	return rowToNodeAgent(&row), nil
}

func (r *nodeAgentRepo) UpdateCoreSelection(ctx context.Context, agentID string, engine domain.NodeCoreEngine, version string, allowRestrictedReality bool) error {
	engine = domain.NormalizeNodeCoreEngine(engine)
	if agentID == "" || version == "" || !engine.Valid() {
		return errors.New("update node agent core selection: agent ID, supported engine and version required")
	}
	result := r.db.WithContext(ctx).Model(&nodeAgentRow{}).Where("agent_id = ?", agentID).Updates(map[string]any{
		"desired_core_engine":      string(engine),
		"desired_core_version":     version,
		"allow_restricted_reality": allowRestrictedReality,
	})
	return r.finishNodeAgentUpdate(ctx, agentID, result)
}

func (r *nodeAgentRepo) UpdateCoreObservation(ctx context.Context, agentID string, engine domain.NodeCoreEngine) error {
	if agentID == "" || !engine.Valid() {
		return errors.New("update node agent core observation: agent ID and supported engine required")
	}
	result := r.db.WithContext(ctx).Model(&nodeAgentRow{}).Where("agent_id = ?", agentID).
		Update("observed_core_engine", string(engine))
	return r.finishNodeAgentUpdate(ctx, agentID, result)
}

func (r *nodeAgentRepo) UpdateProtocolObservation(ctx context.Context, agentID string, protocolVersion int, capabilities []string, observedAt time.Time) error {
	if agentID == "" || observedAt.IsZero() {
		return errors.New("update node agent protocol observation: valid agent ID, protocol version and observation time required")
	}
	canonical, err := canonicalProtocolCapabilities(protocolVersion, capabilities)
	if err != nil {
		return fmt.Errorf("update node agent protocol observation: %w", err)
	}
	result := r.db.WithContext(ctx).Model(&nodeAgentRow{}).Where("agent_id = ?", agentID).Updates(map[string]any{
		"observed_protocol_version": protocolVersion,
		"observed_capabilities":     jsonStrings(canonical),
		"protocol_observed_at":      observedAt.UTC(),
		// An accepted report ENDS a refusal run. Clearing here rather than
		// comparing timestamps at read time keeps a recovered node from carrying a
		// stale mark, which is the same rule capabilities follow: a current fact,
		// never a sticky one.
		"refused_protocol_version": nil,
		"refused_reason":           "",
		"refused_first_at":         nil,
		"refused_at":               nil,
	})
	return r.finishNodeAgentUpdate(ctx, agentID, result)
}

// RecordProtocolRefusal records that an AUTHENTICATED report was refused at the
// wire boundary.
//
// IT NEVER TOUCHES THE OBSERVATION COLUMNS, and it never touches last_seen.
// last_seen would be the obvious place and is the wrong one: nodehealth reads it
// to decide whether an agent is offline, and the installation view reads it to
// decide whether a node is still applying. Moving it would flip a refused node to
// "online" and then measure it against thresholds using frozen host metrics.
//
// refused_first_at is set once per run via COALESCE, so a node retrying every
// thirty seconds does not reset the operator's "since when".
func (r *nodeAgentRepo) RecordProtocolRefusal(ctx context.Context, agentID string, protocolVersion int, reason string, refusedAt time.Time) error {
	if agentID == "" || reason == "" || refusedAt.IsZero() {
		return errors.New("record node agent protocol refusal: valid agent ID, reason and refusal time required")
	}
	at := refusedAt.UTC()
	result := r.db.WithContext(ctx).Model(&nodeAgentRow{}).Where("agent_id = ?", agentID).Updates(map[string]any{
		"refused_protocol_version": protocolVersion,
		"refused_reason":           reason,
		"refused_first_at":         gorm.Expr("COALESCE(refused_first_at, ?)", at),
		"refused_at":               at,
	})
	return r.finishNodeAgentUpdate(ctx, agentID, result)
}

// canonicalProtocolCapabilities refuses a value this panel does not admit before
// it can reach a row.
//
// THE CEILING IS PSP'S DECLARATION, not the shared package's, for the reason
// given on nodecompat.Policy: reading a dependency's constant here would let a
// go.mod bump widen what this panel stores without a review in this repository.
// This guard is why an out-of-range generation is structurally unstorable, and
// therefore why the persisted observation keeps naming the last generation that
// was actually accepted.
func canonicalProtocolCapabilities(protocolVersion int, capabilities []string) ([]string, error) {
	generations := domain.SupportedNodeProtocolGenerations()
	if protocolVersion < 0 || protocolVersion > generations.Max {
		return nil, errors.New("protocol version is unsupported")
	}
	if len(capabilities) > nodeprotocol.MaxCapabilitiesPerReport {
		return nil, fmt.Errorf("capabilities exceeds maximum of %d", nodeprotocol.MaxCapabilitiesPerReport)
	}
	canonical := append([]string(nil), capabilities...)
	sort.Strings(canonical)
	for i, capability := range canonical {
		if strings.TrimSpace(capability) == "" || (i > 0 && canonical[i-1] == capability) {
			return nil, errors.New("capabilities must be nonempty and unique")
		}
	}
	return canonical, nil
}

// finishNodeAgentUpdate distinguishes an absent row from an idempotent no-op.
// MySQL normally reports only changed rows, so assigning the already-stored
// engine can yield RowsAffected == 0 even though the agent still exists.
func (r *nodeAgentRepo) finishNodeAgentUpdate(ctx context.Context, agentID string, result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 0 {
		return nil
	}
	_, err := r.GetByAgentID(ctx, agentID)
	return err
}

func (r *nodeAgentRepo) TouchLastSeen(ctx context.Context, agentID string, seenAt time.Time) error {
	return r.db.WithContext(ctx).Model(&nodeAgentRow{}).Where("agent_id = ?", agentID).
		Update("last_seen", seenAt.UTC()).Error
}

func (r *nodeAgentRepo) GetStream(ctx context.Context, agentID string, stream domain.NodeAgentStreamName) (*domain.NodeAgentStream, error) {
	if !stream.Valid() {
		return nil, fmt.Errorf("get node agent stream: invalid stream %q", stream)
	}
	var row nodeAgentStreamRow
	if err := r.db.WithContext(ctx).Where("agent_id = ? AND stream = ?", agentID, stream).
		First(&row).Error; err != nil {
		return nil, wrapNotFound(err)
	}
	return streamRowToDomain(&row), nil
}

func (r *nodeAgentRepo) ListStreams(ctx context.Context, agentID string) ([]*domain.NodeAgentStream, error) {
	var rows []nodeAgentStreamRow
	if err := r.db.WithContext(ctx).Where("agent_id = ?", agentID).Order("stream").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*domain.NodeAgentStream, len(rows))
	for i := range rows {
		out[i] = streamRowToDomain(&rows[i])
	}
	return out, nil
}

func contentETag(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// MintStream implements an optimistic compare-and-swap. The content check is
// deliberately before the version increment; retrying identical input is a
// read-only operation even when another writer raced this one.
func (r *nodeAgentRepo) MintStream(ctx context.Context, agentID string, stream domain.NodeAgentStreamName, canonicalBody []byte, now time.Time) (*domain.NodeAgentStream, bool, error) {
	if agentID == "" || !stream.Valid() || len(canonicalBody) == 0 {
		return nil, false, errors.New("mint node agent stream: agent, valid stream and body required")
	}
	body := append([]byte(nil), canonicalBody...)
	etag := contentETag(body)
	now = now.UTC()
	for attempt := 0; attempt < 8; attempt++ {
		// THE IDENTITY COLUMNS ONLY. This read runs every sync for every node,
		// and a config body that carries a destination policy is up to several
		// MiB: reading it back just to learn that nothing changed is what
		// the equal-content path must not cost. The ETag is the SHA-256 of the
		// body, so equal ETags are equal bodies; a collision that fooled this
		// would have to be a SHA-256 collision, which is not a risk worth a
		// whole-row read every thirty seconds per node (the old whole-body
		// comparison here guarded against exactly that and nothing else).
		var current nodeAgentStreamRow
		if err := r.db.WithContext(ctx).
			Select("id", "agent_id", "stream", "desired_version", "desired_etag").
			Where("agent_id = ? AND stream = ?", agentID, stream).
			First(&current).Error; err != nil {
			return nil, false, wrapNotFound(err)
		}
		if current.DesiredETag == etag {
			return streamRowToDomain(&current), false, nil
		}
		if current.DesiredVersion == math.MaxUint64 {
			return nil, false, errors.New("mint node agent stream: version exhausted; rebuild epoch")
		}
		nextVersion := current.DesiredVersion + 1
		result := r.db.WithContext(ctx).Model(&nodeAgentStreamRow{}).
			Where("id = ? AND desired_version = ?", current.ID, current.DesiredVersion).
			Updates(map[string]any{
				"desired_version": nextVersion,
				"desired_etag":    etag,
				"desired_body":    body,
				"pending_since":   now,
			})
		if result.Error != nil {
			return nil, false, result.Error
		}
		if result.RowsAffected == 0 {
			continue
		}
		minted, err := r.GetStream(ctx, agentID, stream)
		return minted, true, err
	}
	return nil, false, errors.New("mint node agent stream: compare-and-swap retry limit exceeded")
}

// RecordApplied stores what an agent says it holds for one stream.
//
// An agent that is AHEAD of the panel (a newer epoch, a higher version in the
// same epoch, or the same version with different content) is not malformed: it
// is what a restore of the panel database from an older backup looks like, and
// the protocol calls that routine. The agent never accepts a document older than
// the one it holds, so refusing the report would strand the node for good (the
// whole transaction used to roll back, last_seen included, and the node read
// offline forever). The panel instead REBUILDS its history for this agent: the
// epoch moves above everything the agent has seen, which makes every document
// minted from now on strictly newer to it, and the agent clears its applied
// version on a higher epoch and accepts what it is given.
//
// allowRebuild is the caller's rate limit. A rebuild rewrites the roster body (it
// embeds the epoch), so an agent build that keeps reporting a state the panel
// never minted would otherwise make the node reload its core on every poll. When
// the agent is ahead and a rebuild is not allowed the report is refused with an
// ErrConflict and nothing is written.
//
// At most one bump happens per call and nothing extra is written at steady
// state: the bump is decided from rows already locked here, and the siblings of
// the reported stream are only touched on the (rare) rebuild path. The returned
// rebuilt reports whether the epoch moved.
func (r *nodeAgentRepo) RecordApplied(ctx context.Context, agentID string, stream domain.NodeAgentStreamName, epoch, version uint64, etag string, seenAt time.Time, allowRebuild bool) (bool, error) {
	if agentID == "" || !stream.Valid() {
		return false, errors.New("record applied node agent stream: agent and valid stream required")
	}
	seenAt = seenAt.UTC()
	var rebuilt *nodeAgentRebuild
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		rebuilt = nil
		agent, err := lockNodeAgentByAgentID(tx, agentID)
		if err != nil {
			return err
		}
		var current nodeAgentStreamRow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("agent_id = ? AND stream = ?", agentID, stream).First(&current).Error; err != nil {
			return wrapNotFound(err)
		}
		// Older versions and older epochs stay acceptable (historical ETags keep
		// A/B/A content convergence valid). What the panel could never have minted
		// is the signal that its own history was rebuilt underneath the agent.
		agentAhead := epoch > agent.Epoch ||
			(epoch == agent.Epoch && (version > current.DesiredVersion ||
				(version == current.DesiredVersion && etag != current.DesiredETag)))
		currentEpoch := agent.Epoch
		agentUpdates := map[string]any{"last_seen": seenAt}
		if agentAhead {
			if !allowRebuild {
				return fmt.Errorf("%w: node agent reports %d:%d for stream %s, ahead of the panel's %d:%d, and a rebuild was refused",
					domain.ErrConflict, epoch, version, stream, agent.Epoch, current.DesiredVersion)
			}
			// Above both sides: the panel's own epoch for a same-epoch conflict,
			// the reported one when the panel was restored to before a bump. The
			// column is a signed 64-bit integer on PostgreSQL, so a rebuild whose
			// result would not fit is refused; ordinary reports at any epoch the
			// column holds never reach this branch and keep working.
			base := max(agent.Epoch, epoch)
			if base >= math.MaxInt64 {
				return fmt.Errorf("record applied node agent stream: cannot rebuild past epoch %d", base)
			}
			currentEpoch = base + 1
			agentUpdates["epoch"] = currentEpoch
			// Siblings that were converged under the old epoch are pending again
			// under the new one, by the same rule that applies to this stream
			// below. Their own reports in this sync would set it too; doing it here
			// keeps the rows consistent if that sync is cut short.
			if err := tx.Model(&nodeAgentStreamRow{}).
				Where("agent_id = ? AND stream <> ? AND pending_since IS NULL", agentID, stream).
				Update("pending_since", seenAt).Error; err != nil {
				return err
			}
			rebuilt = &nodeAgentRebuild{
				from: agent.Epoch, to: currentEpoch, reported: nodeprotocol.Version{Epoch: epoch, Version: version},
				desired: current.DesiredVersion,
			}
		}
		// Column-scoped. No epoch predicate: the owner row was read FOR UPDATE
		// above and stays locked until this transaction ends, so nothing else can
		// have moved the epoch since it was read.
		if err := tx.Model(&nodeAgentRow{}).Where("id = ?", agent.ID).
			Updates(agentUpdates).Error; err != nil {
			return err
		}
		pendingSince := current.PendingSince
		if epoch == currentEpoch && etag != "" && etag == current.DesiredETag {
			pendingSince = nil
		} else if pendingSince == nil {
			pendingSince = &seenAt
		}
		return tx.Model(&nodeAgentStreamRow{}).Where("id = ?", current.ID).Updates(map[string]any{
			"applied_epoch":   epoch,
			"applied_version": version,
			"applied_etag":    etag,
			"pending_since":   pendingSince,
			"last_seen":       seenAt,
		}).Error
	})
	if err != nil {
		return false, err
	}
	if rebuilt != nil {
		// Logged after the commit, so a rolled-back attempt is never reported.
		pkglog.Warn("native node agent is ahead of the panel; rebuilding its epoch (panel database restored?)",
			"agent_id", agentID, "stream", string(stream),
			"reported_version", rebuilt.reported.String(),
			"desired_version", nodeprotocol.Version{Epoch: rebuilt.from, Version: rebuilt.desired}.String(),
			"epoch_from", rebuilt.from, "epoch_to", rebuilt.to)
	}
	return rebuilt != nil, nil
}

// nodeAgentRebuild carries what the single rebuild warning needs out of the
// transaction, so it is logged only once the transaction has committed.
type nodeAgentRebuild struct {
	from, to uint64
	reported nodeprotocol.Version
	desired  uint64
}

// lockNodeAgentByAgentID is the canonical owner-row lock for every transaction
// that coordinates native-agent state. InnoDB also locks the secondary index
// record used to reach a row. Entering the same row through panel_id in one
// transaction and agent_id in another can therefore deadlock later when the
// former deletes the row and needs the latter's secondary-index lock. Callers
// that start from a panel ID must resolve AgentID with a non-locking read, then
// enter this exact lock path.
func lockNodeAgentByAgentID(tx *gorm.DB, agentID string) (*nodeAgentRow, error) {
	var agent nodeAgentRow
	if err := tx.Omit("CredentialCiphertext").Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("agent_id = ?", agentID).First(&agent).Error; err != nil {
		return nil, fmt.Errorf("node agent owner: %w", wrapNotFound(err))
	}
	// Agent IDs predate the task protocol and may legitimately contain upper
	// case. Do not normalize them: require byte identity after lookup so a
	// case-insensitive MySQL collation cannot alias two spellings.
	if agent.AgentID != agentID {
		return nil, fmt.Errorf("%w: agent ID must match stored identity exactly", domain.ErrConflict)
	}
	return &agent, nil
}

var _ ports.NodeAgentRepo = (*nodeAgentRepo)(nil)

// RecordObservedAddress stores where an agent's sync came from. It writes only
// on a change, so a steady server costs no write per poll.
func (r *nodeAgentRepo) RecordObservedAddress(ctx context.Context, agentID, address string) error {
	if agentID == "" || len(address) > 64 {
		return errors.New("record node agent address: valid agent ID and address required")
	}
	return r.db.WithContext(ctx).Model(&nodeAgentRow{}).
		Where("agent_id = ? AND observed_address <> ?", agentID, address).
		Update("observed_address", address).Error
}

// RecordInterfaceAddresses stores the public addresses an agent reported for
// its own interfaces. It writes only on a change, like RecordObservedAddress.
func (r *nodeAgentRepo) RecordInterfaceAddresses(ctx context.Context, agentID string, addresses []string) error {
	if agentID == "" {
		return errors.New("record node agent interface addresses: agent ID required")
	}
	var row nodeAgentRow
	if err := r.db.WithContext(ctx).Select("id", "interface_addresses").Where("agent_id = ?", agentID).First(&row).Error; err != nil {
		return err
	}
	if slices.Equal([]string(row.InterfaceAddresses), addresses) {
		return nil
	}
	return r.db.WithContext(ctx).Model(&nodeAgentRow{}).Where("id = ?", row.ID).
		Update("interface_addresses", jsonStrings(addresses)).Error
}
