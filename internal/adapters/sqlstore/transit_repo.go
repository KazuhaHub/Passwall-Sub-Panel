package sqlstore

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// transitForwardRow is the sync service's state for one managed relay line:
// the id its forward key is minted from, what the entry server last
// confirmed, and the relayed traffic. The line itself (address, port, entry
// server) stays in nodes.relays, which administrators own; keeping this state
// in its own row per line means the sync service never rewrites that column
// and two entry servers confirming lines of the same landing cannot lose each
// other's writes.
type transitForwardRow struct {
	ID      int64  `gorm:"primaryKey;autoIncrement"`
	NodeID  int64  `gorm:"not null;uniqueIndex:uk_transit_forward,priority:1"`
	RelayID string `gorm:"size:128;not null;uniqueIndex:uk_transit_forward,priority:2"`

	AppliedEntryPanelID int64  `gorm:"not null;default:0"`
	AppliedPort         int    `gorm:"not null;default:0"`
	AppliedTarget       string `gorm:"size:253;not null;default:''"`
	AppliedTargetPort   int    `gorm:"not null;default:0"`
	AppliedAt           *time.Time

	UpBytes          int64  `gorm:"not null;default:0"`
	DownBytes        int64  `gorm:"not null;default:0"`
	LastRawUp        int64  `gorm:"not null;default:0"`
	LastRawDown      int64  `gorm:"not null;default:0"`
	LastCounterEpoch uint64 `gorm:"not null;default:0"`

	CreatedAt time.Time
	UpdatedAt time.Time
}

func (transitForwardRow) TableName() string { return "transit_forwards" }

func (r transitForwardRow) toDomain() domain.TransitForward {
	return domain.TransitForward{
		ID: r.ID, NodeID: r.NodeID, RelayID: r.RelayID,
		Applied: domain.ManagedForward{
			EntryPanelID: r.AppliedEntryPanelID, Port: r.AppliedPort,
			Target: r.AppliedTarget, TargetPort: r.AppliedTargetPort,
		},
		AppliedAt: r.AppliedAt,
		UpBytes:   r.UpBytes, DownBytes: r.DownBytes,
		LastRawUp: r.LastRawUp, LastRawDown: r.LastRawDown, LastCounterEpoch: r.LastCounterEpoch,
	}
}

// transitForwardHourlyRow is one forward's relayed bytes in one UTC hour: the
// same deltas the lifetime totals above accumulate, booked into the hour the
// entry reported them in. It exists so a forward's today and this-month
// figures can be read the way a listener's are. Unlike a listener's hours it is
// written directly, not downsampled from raw samples: the delta is already
// known when the sample is folded, and a sample reported late lands in the hour
// it arrived (entries report every sync, so that is the hour it was relayed in
// unless the entry was unreachable).
//
// EntryPanelID is the entry server that reported the bytes (not the one last
// confirmed: counters are booked before the confirmation in a sync, so a moved
// line's first report would go to its old entry). The forward's own row is
// keyed by line, not by entry, so without it a line moved to another entry
// would carry its past traffic over to the new one.
type transitForwardHourlyRow struct {
	ID           int64     `gorm:"primaryKey;autoIncrement"`
	ForwardID    int64     `gorm:"not null;uniqueIndex:uk_forward_bucket_h,priority:1"`
	BucketStart  time.Time `gorm:"not null;uniqueIndex:uk_forward_bucket_h,priority:2;index:idx_forward_hourly_bucket"`
	EntryPanelID int64     `gorm:"not null;default:0;uniqueIndex:uk_forward_bucket_h,priority:3"`
	UpBytes      int64
	DownBytes    int64
}

func (transitForwardHourlyRow) TableName() string { return "transit_forward_traffic_hourly" }

type transitRepo struct{ db *gorm.DB }

// NewTransitRepo returns the managed relay state store.
func NewTransitRepo(db *gorm.DB) *transitRepo { return &transitRepo{db: db} }

// Ensure returns the row for a managed line, creating it on first sight. It is
// safe under concurrent callers: the unique (node_id, relay_id) index decides,
// and the loser reads the winner's row.
func (r *transitRepo) Ensure(ctx context.Context, nodeID int64, relayID string) (domain.TransitForward, error) {
	if nodeID <= 0 || relayID == "" {
		return domain.TransitForward{}, fmt.Errorf("transit forward needs a node and a relay id")
	}
	db := r.db.WithContext(ctx)
	row := transitForwardRow{NodeID: nodeID, RelayID: relayID}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return domain.TransitForward{}, err
	}
	var stored transitForwardRow
	if err := db.Where("node_id = ? AND relay_id = ?", nodeID, relayID).First(&stored).Error; err != nil {
		return domain.TransitForward{}, err
	}
	return stored.toDomain(), nil
}

// ListByNodes returns the rows of the given landing nodes.
func (r *transitRepo) ListByNodes(ctx context.Context, nodeIDs []int64) ([]domain.TransitForward, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	var rows []transitForwardRow
	if err := r.db.WithContext(ctx).Where("node_id IN ?", nodeIDs).Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]domain.TransitForward, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.toDomain())
	}
	return out, nil
}

// ListByIDs returns the rows with the given ids (unknown ids are absent).
func (r *transitRepo) ListByIDs(ctx context.Context, ids []int64) ([]domain.TransitForward, error) {
	out := make([]domain.TransitForward, 0, len(ids))
	const chunk = 500
	for start := 0; start < len(ids); start += chunk {
		var rows []transitForwardRow
		if err := r.db.WithContext(ctx).Where("id IN ?", ids[start:min(start+chunk, len(ids))]).Order("id ASC").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			out = append(out, row.toDomain())
		}
	}
	return out, nil
}

// SetApplied records what the entry confirmed. It reports whether the stored
// confirmation changed, so the caller refreshes rendering only on a
// transition and not on every replayed receipt.
func (r *transitRepo) SetApplied(ctx context.Context, id int64, applied domain.ManagedForward, at time.Time) (bool, error) {
	result := r.db.WithContext(ctx).Model(&transitForwardRow{}).
		Where("id = ? AND NOT (applied_at IS NOT NULL AND applied_entry_panel_id = ? AND applied_port = ? AND applied_target = ? AND applied_target_port = ?)",
			id, applied.EntryPanelID, applied.Port, applied.Target, applied.TargetPort).
		Updates(map[string]any{
			"applied_entry_panel_id": applied.EntryPanelID, "applied_port": applied.Port,
			"applied_target": applied.Target, "applied_target_port": applied.TargetPort,
			"applied_at": at,
		})
	return result.RowsAffected > 0, result.Error
}

// ClearApplied withdraws a confirmation (the entry rejected or dropped the
// forward). It reports whether there was one to withdraw.
func (r *transitRepo) ClearApplied(ctx context.Context, id int64) (bool, error) {
	result := r.db.WithContext(ctx).Model(&transitForwardRow{}).
		Where("id = ? AND applied_at IS NOT NULL", id).
		Updates(map[string]any{
			"applied_entry_panel_id": 0, "applied_port": 0, "applied_target": "", "applied_target_port": 0,
			"applied_at": nil,
		})
	return result.RowsAffected > 0, result.Error
}

// RecordCounters folds one cumulative sample into the lifetime totals. A new
// counter epoch is a reset (the entry's core restarted): the whole sample is
// new traffic. Within an epoch a sample below the last one is also read as a
// reset rather than as negative traffic.
func (r *transitRepo) RecordCounters(ctx context.Context, id, entryPanelID int64, up, down int64, epoch uint64) error {
	if up < 0 || down < 0 {
		return errors.New("transit counters cannot be negative")
	}
	// Retried: the forward's row lock serialises writers of ONE forward, but on
	// MySQL an hour's update that matches nothing takes a gap lock, and two
	// forwards booking their first rows into the same gap deadlock on the
	// inserts. The server aborts one; replaying it loses nothing, and without
	// the retry the entry's whole sync report would fail with it.
	return runTransactionWithRetry(ctx, r.db, func(tx *gorm.DB) error {
		var row transitForwardRow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&row, id).Error; err != nil {
			return err
		}
		deltaUp, deltaDown := up, down
		if epoch == row.LastCounterEpoch {
			if up >= row.LastRawUp {
				deltaUp = up - row.LastRawUp
			}
			if down >= row.LastRawDown {
				deltaDown = down - row.LastRawDown
			}
		}
		if err := tx.Model(&transitForwardRow{}).Where("id = ?", id).Updates(map[string]any{
			"up_bytes": row.UpBytes + deltaUp, "down_bytes": row.DownBytes + deltaDown,
			"last_raw_up": up, "last_raw_down": down, "last_counter_epoch": epoch,
		}).Error; err != nil {
			return err
		}
		if deltaUp == 0 && deltaDown == 0 {
			return nil
		}
		// The forward's row is locked above, so nothing else is writing this
		// forward's hour: update it, and insert only when there was none. That
		// is one statement shape on every dialect, where an upsert that adds
		// to the stored value is spelled three ways.
		bucket := time.Now().UTC().Truncate(time.Hour)
		res := tx.Model(&transitForwardHourlyRow{}).
			Where("forward_id = ? AND bucket_start = ? AND entry_panel_id = ?", id, bucket, entryPanelID).
			Updates(map[string]any{
				"up_bytes":   gorm.Expr("up_bytes + ?", deltaUp),
				"down_bytes": gorm.Expr("down_bytes + ?", deltaDown),
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected > 0 {
			return nil
		}
		return tx.Create(&transitForwardHourlyRow{ForwardID: id, BucketStart: bucket, EntryPanelID: entryPanelID, UpBytes: deltaUp, DownBytes: deltaDown}).Error
	})
}

// SumForwardTrafficSince is the bytes relayed (both directions) in the hours
// starting at or after since, one sum per forward and entry; a forward with
// none is absent. An hour that straddles since is left out whole, which only a
// zone off the hour (UTC+5:30, say) can make happen.
func (r *transitRepo) SumForwardTrafficSince(ctx context.Context, since time.Time) ([]domain.ForwardTrafficSum, error) {
	var rows []domain.ForwardTrafficSum
	err := r.db.WithContext(ctx).Model(&transitForwardHourlyRow{}).
		Select("forward_id, entry_panel_id, SUM(up_bytes + down_bytes) AS total_bytes").
		Where("bucket_start >= ?", since.UTC()).
		Group("forward_id, entry_panel_id").Scan(&rows).Error
	return rows, err
}

// PruneForwardHourlyBefore deletes the hours before cutoff. The lifetime
// totals live on the forward's own row and are not touched.
func (r *transitRepo) PruneForwardHourlyBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	res := r.db.WithContext(ctx).Where("bucket_start < ?", cutoff.UTC()).Delete(&transitForwardHourlyRow{})
	return res.RowsAffected, res.Error
}

// attachTransitState fills RelayLine.ManagedReady on loaded nodes: a managed
// line is ready when its entry confirmed exactly the forward the line now asks
// for. Nodes without managed lines cost nothing.
func attachTransitState(ctx context.Context, db *gorm.DB, nodes []*domain.Node) error {
	// The listeners of tunnel-mode lines are loaded with the nodes that own the
	// lines, so a line can report whether its listener and link are running.
	// The listener nodes go through the same attach steps as any node.
	tunnels, err := loadTunnelNodes(ctx, db, nodes)
	if err != nil {
		return err
	}
	if len(tunnels.extra) > 0 {
		nodes = append(append(make([]*domain.Node, 0, len(nodes)+len(tunnels.extra)), nodes...), tunnels.extra...)
	}
	defer tunnels.attach()
	if err := attachEgressState(ctx, db, nodes); err != nil {
		return err
	}
	if err := attachRouteState(ctx, db, nodes); err != nil {
		return err
	}
	var ids []int64
	for _, node := range nodes {
		if node == nil {
			continue
		}
		for _, relay := range node.Relays {
			if relay.Managed() {
				ids = append(ids, node.ID)
				break
			}
		}
	}
	forwardIDs := map[probeLineRef]int64{}
	if len(ids) > 0 {
		forwards, err := (&transitRepo{db: db}).ListByNodes(ctx, ids)
		if err != nil {
			return fmt.Errorf("load managed relay state: %w", err)
		}
		byLine := make(map[probeLineRef]domain.TransitForward, len(forwards))
		for _, forward := range forwards {
			byLine[probeLineRef{forward.NodeID, forward.RelayID}] = forward
			forwardIDs[probeLineRef{forward.NodeID, forward.RelayID}] = forward.ID
		}
		for _, node := range nodes {
			if node == nil {
				continue
			}
			for i := range node.Relays {
				relay := &node.Relays[i]
				relay.ManagedReady = false
				if !relay.Managed() {
					continue
				}
				state, exists := byLine[probeLineRef{node.ID, relay.ID}]
				desired, publishable := domain.DesiredManagedForward(node, *relay)
				relay.ManagedReady = exists && publishable && state.AppliedAt != nil && state.Applied == desired
			}
		}
	}
	if err := attachSourceGuardState(ctx, db, nodes); err != nil {
		return err
	}
	return attachProbeState(ctx, db, nodes, forwardIDs)
}

// cloudflareRanges supplies the Cloudflare ranges a CDN line is checked against
// when it names none of its own; unset, the built-in snapshot.
var cloudflareRanges atomic.Pointer[func(ctx context.Context) []string]

// SetCloudflareRanges binds where the current Cloudflare ranges come from, so
// that the lines a loaded node withholds (attachSourceGuardState) are judged
// against the same ranges the landing is sent.
func SetCloudflareRanges(current func(ctx context.Context) []string) {
	if current == nil {
		cloudflareRanges.Store(nil)
		return
	}
	cloudflareRanges.Store(&current)
}

// attachSourceGuardState fills RelayLine.SourceWithheld (ADR 0044): the lines a
// landing must not publish because it cannot tell them from the direct line, or
// because it guards and the line's class cannot be guarded (its addresses are
// unknown, overlap another class's, or do not fit a set). Only a node with a
// line of another factor than the direct line costs the agent read: a line
// that costs what the direct line costs needs no sources.
func attachSourceGuardState(ctx context.Context, db *gorm.DB, nodes []*domain.Node) error {
	panels := map[int64]bool{}
	for _, node := range nodes {
		if node == nil || node.IsTunnelChild() || node.IsSeparator() {
			continue
		}
		for i := range node.Relays {
			node.Relays[i].SourceWithheld = ""
			line := node.Relays[i]
			if !line.Guarded() || line.EffectiveTrafficFactor() == node.EffectiveTrafficFactor() {
				continue
			}
			panels[node.PanelID] = true
		}
	}
	if len(panels) == 0 {
		return nil
	}
	for _, node := range nodes {
		if node == nil || node.IsTunnelChild() || node.IsSeparator() || !panels[node.PanelID] {
			continue
		}
		for _, line := range node.Relays {
			if line.Guarded() && line.Managed() {
				panels[line.EntryPanelID] = true
			}
		}
	}
	ids := make([]int64, 0, len(panels))
	for id := range panels {
		ids = append(ids, id)
	}
	var rows []nodeAgentRow
	if err := db.WithContext(ctx).Omit("CredentialCiphertext").Where("panel_id IN ?", ids).Find(&rows).Error; err != nil {
		return fmt.Errorf("load source guard state: %w", err)
	}
	in := domain.SourceInputs{
		Cloudflare: domain.BuiltinCloudflare, EntryAddresses: map[int64][]string{},
		Servers: map[int64]domain.SourceGuardServer{},
	}
	if current := cloudflareRanges.Load(); current != nil {
		in.Cloudflare = (*current)(ctx)
	}
	for i := range rows {
		agent := rowToNodeAgent(&rows[i])
		in.EntryAddresses[agent.PanelID] = agent.SourceAddresses()
		in.Servers[agent.PanelID] = domain.SourceGuardServer{Capable: agent.CanSourceGuard(), Engines: agent.GuardEngines()}
	}
	for _, node := range nodes {
		if node == nil || node.IsTunnelChild() || node.IsSeparator() || !panels[node.PanelID] {
			continue
		}
		withheld := node.AnalyzeSourceGuard(in).Withheld
		for i := range node.Relays {
			node.Relays[i].SourceWithheld = withheld[node.Relays[i].ID]
		}
	}
	return nil
}

// tunnelNodes are the listener nodes of the tunnel lines of a set of loaded
// nodes. extra are the ones not already in the set, loaded here; byID is every
// one.
type tunnelNodes struct {
	nodes []*domain.Node
	extra []*domain.Node
	byID  map[int64]*domain.Node
}

func loadTunnelNodes(ctx context.Context, db *gorm.DB, nodes []*domain.Node) (tunnelNodes, error) {
	out := tunnelNodes{nodes: nodes, byID: map[int64]*domain.Node{}}
	have := make(map[int64]*domain.Node, len(nodes))
	var missing []int64
	for _, node := range nodes {
		if node != nil {
			have[node.ID] = node
		}
	}
	seen := map[int64]bool{}
	for _, node := range nodes {
		if node == nil {
			continue
		}
		for _, relay := range node.Relays {
			if !relay.Tunnel() || relay.TunnelNodeID == 0 || seen[relay.TunnelNodeID] {
				continue
			}
			seen[relay.TunnelNodeID] = true
			if child, ok := have[relay.TunnelNodeID]; ok {
				out.byID[child.ID] = child
			} else {
				missing = append(missing, relay.TunnelNodeID)
			}
		}
	}
	if len(missing) == 0 {
		return out, nil
	}
	var rows []nodeRow
	if err := db.WithContext(ctx).Where("id IN ?", missing).Find(&rows).Error; err != nil {
		return out, fmt.Errorf("load tunnel listeners: %w", err)
	}
	for i := range rows {
		child, err := rows[i].toDomain()
		if err != nil {
			return out, err
		}
		out.extra = append(out.extra, child)
		out.byID[child.ID] = child
	}
	return out, nil
}

// attach fills each tunnel line's loaded listener and what the line reports
// from it: running (ManagedReady) when the listener is applied on the entry and
// its link is ready, and the quality of the link, which can withhold the line.
// It runs after the egress, route and probe state of the listener nodes is in.
func (t tunnelNodes) attach() {
	for _, node := range t.nodes {
		if node == nil {
			continue
		}
		for i := range node.Relays {
			relay := &node.Relays[i]
			relay.TunnelNode = nil
			if !relay.Tunnel() {
				continue
			}
			child := t.byID[relay.TunnelNodeID]
			relay.TunnelNode = child
			relay.ManagedReady = domain.TunnelRunning(node, *relay, child)
			if child != nil {
				relay.Probe, relay.ProbeWithheld = child.EgressProbe, child.EgressWithheld
			}
		}
	}
}
