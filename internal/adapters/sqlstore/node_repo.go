package sqlstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

type nodeRepo struct{ db *gorm.DB }

func (r *nodeRepo) Create(ctx context.Context, n *domain.Node) error {
	domain.AssignRelayIDs(n.Relays)
	if err := domain.ValidateRelayIDs(n.Relays); err != nil {
		return err
	}
	// sort_order <= 0 means "append to the bottom": new nodes land after every
	// existing one (max+10, matching the drag-reorder 10-step spacing) instead
	// of at a fixed position in the middle. An explicit positive value is kept.
	// The reorder path only ever assigns positive values, so 0 is a safe "auto"
	// sentinel.
	if n.SortOrder <= 0 {
		var maxSort int
		if err := r.db.WithContext(ctx).Model(&nodeRow{}).
			Select("COALESCE(MAX(sort_order),0)").Scan(&maxSort).Error; err != nil {
			return err
		}
		// A relay line dragged to the bottom has a position of its own, past
		// every node's; a node appended below nodes alone could land above it.
		// Same rule as node.Service.nextSortOrder: only lines that still exist
		// count, so an orphan position row cannot push the new node out.
		maxLine, err := maxLivePosition(ctx, r.db)
		if err != nil {
			return err
		}
		maxSort = max(maxSort, maxLine)
		n.SortOrder = maxSort + 10
	}
	row, err := nodeFromDomain(n)
	if err != nil {
		return err
	}
	if err := r.db.WithContext(ctx).Create(row).Error; err != nil {
		return err
	}
	n.ID = row.ID
	n.CreatedAt = row.CreatedAt
	return nil
}

func (r *nodeRepo) Update(ctx context.Context, n *domain.Node) error {
	row, err := nodeFromDomain(n)
	if err != nil {
		return err
	}
	return r.db.WithContext(ctx).Save(row).Error
}

// UpdateMetadata writes ONLY the admin-editable identity columns, leaving the
// poll-owned columns untouched: traffic counters (poll), health (health probe),
// and the inbound-config snapshot + sync-state (reconcile/write-through). A
// full-row Save here would roll those back to whatever stale values the edit
// dialog loaded — double-counted/lost traffic, flapping health. Same
// column-scoped rationale as UpdateTrafficCounters / UpdateHealth.
//
// sort_order is NOT written either: it belongs to the reorder writers
// (BatchUpdateSortOrder, ApplySubscriptionOrder), which commit without any
// server lock. Every caller of this method carries a copy of the node it loaded
// earlier, so writing the column here could put back a position a reorder had
// just committed.
func (r *nodeRepo) UpdateMetadata(ctx context.Context, n *domain.Node) error {
	if n == nil || n.ID == 0 {
		return fmt.Errorf("UpdateMetadata requires a non-zero node ID; got %+v", n)
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&nodeRow{}).
			Where("id = ?", n.ID).
			Updates(map[string]any{
				"display_name":      n.DisplayName,
				"server_address":    n.ServerAddress,
				"address_v4":        n.AddressV4,
				"address_v6":        n.AddressV6,
				"flow":              n.Flow,
				"region":            n.Region,
				"tags":              jsonStrings(n.Tags),
				"relays":            jsonRelays(n.Relays),
				"hide_direct":       n.HideDirect,
				"show_relay_status": n.ShowRelayStatus,
				"egress_panel_id":   n.EgressPanelID,
				// The service resolves an omitted factor to the stored one
				// before it calls here.
				"traffic_factor_milli": n.EffectiveTrafficFactor(),
			}).Error; err != nil {
			return err
		}
		// A line this save removed takes its position with it (a re-created
		// line gets a new ID, so a stale row could never apply again). Lines that
		// stay keep theirs: positions are written only by ApplySubscriptionOrder.
		return pruneLinePositionsTx(tx, n.ID, n.Relays)
	})
}

// UpdateTrafficCounters writes only the lifetime + last-raw counter columns.
// The traffic poll and the health checker run on separate goroutines and both
// loaded-mutated-Saved the same node row; a full-row Save from one would
// revert the other's columns (health flapping, or counters resetting and
// producing a bogus delta next poll). Narrow writes let them coexist.
func (r *nodeRepo) UpdateTrafficCounters(ctx context.Context, n *domain.Node) error {
	if n == nil || n.ID == 0 {
		return fmt.Errorf("UpdateTrafficCounters requires a non-zero node ID; got %+v", n)
	}
	return r.db.WithContext(ctx).
		Model(&nodeRow{}).
		Where("id = ?", n.ID).
		Updates(map[string]any{
			"lifetime_up_bytes":          n.LifetimeUpBytes,
			"lifetime_down_bytes":        n.LifetimeDownBytes,
			"lifetime_total_bytes":       n.LifetimeTotalBytes,
			"last_traffic_up_bytes":      n.LastTrafficUpBytes,
			"last_traffic_down_bytes":    n.LastTrafficDownBytes,
			"last_traffic_total_bytes":   n.LastTrafficTotalBytes,
			"last_inbound_up_bytes":      n.LastInboundUpBytes,
			"last_inbound_down_bytes":    n.LastInboundDownBytes,
			"last_inbound_total_bytes":   n.LastInboundTotalBytes,
			"last_inbound_counter_epoch": n.LastInboundCounterEpoch,
			"last_inbound_seeded":        n.LastInboundSeeded,
		}).Error
}

// BatchUpdateTrafficCounters applies UpdateTrafficCounters to every node in one
// transaction — the end-of-cycle flush for the traffic poll's per-node lifetime
// accounting, collapsing what used to be one inline UPDATE per inbound into a
// single batched round-trip (see ports.NodeRepo). Column-scoped, so it never
// clobbers the concurrent health pass.
func (r *nodeRepo) BatchUpdateTrafficCounters(ctx context.Context, nodes []*domain.Node) error {
	if len(nodes) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, n := range nodes {
			if n == nil || n.ID == 0 {
				return fmt.Errorf("BatchUpdateTrafficCounters requires a non-zero node ID; got %+v", n)
			}
			if err := tx.Model(&nodeRow{}).
				Where("id = ?", n.ID).
				Updates(map[string]any{
					"lifetime_up_bytes":          n.LifetimeUpBytes,
					"lifetime_down_bytes":        n.LifetimeDownBytes,
					"lifetime_total_bytes":       n.LifetimeTotalBytes,
					"last_traffic_up_bytes":      n.LastTrafficUpBytes,
					"last_traffic_down_bytes":    n.LastTrafficDownBytes,
					"last_traffic_total_bytes":   n.LastTrafficTotalBytes,
					"last_inbound_up_bytes":      n.LastInboundUpBytes,
					"last_inbound_down_bytes":    n.LastInboundDownBytes,
					"last_inbound_total_bytes":   n.LastInboundTotalBytes,
					"last_inbound_counter_epoch": n.LastInboundCounterEpoch,
					"last_inbound_seeded":        n.LastInboundSeeded,
				}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// UpdateHealth writes only the health-probe columns (see UpdateTrafficCounters
// for why this is column-scoped rather than a full-row Save).
//
// port / protocol are DELIBERATELY absent, and this is load-bearing. They used
// to be written here under a comment saying the health pass "refreshes the
// cached probe target learned from the inbound" — a premise that died at v3.5,
// when health stopped calling 3X-UI at all. Since then it learns nothing: it
// hands back the values off the Node it read at the START of the pass, and a
// pass is bounded by (nodeCount/concurrency) x probeTimeout, so a snapshot tens
// of seconds stale could overwrite a port written meanwhile by reconcile or by
// an admin edit. Column scoping does not help here — UpdateInboundConfig writes
// the same pair, so the two writers collided on the same columns rather than on
// different ones. It also made health the only writer in the repo able to put a
// port back to 0, which reverse-push would then have sent to 3X-UI.
//
// The probe TARGET is desired state, owned by the inbound snapshot writers.
// Health only reads it. See docs/adr/0025-push-pull-decision-rule.md, debt 3d.
func (r *nodeRepo) UpdateHealth(ctx context.Context, n *domain.Node) error {
	if n == nil || n.ID == 0 {
		return fmt.Errorf("UpdateHealth requires a non-zero node ID; got %+v", n)
	}
	return r.db.WithContext(ctx).
		Model(&nodeRow{}).
		Where("id = ?", n.ID).
		Updates(map[string]any{
			"health_state":      string(n.HealthState),
			"health_detail":     n.HealthDetail,
			"health_checked_at": n.HealthCheckedAt,
			"relay_health":      jsonRelayHealth(n.RelayHealth),
			"family_health":     jsonFamilyHealth(n.FamilyHealth),
		}).Error
}

// UpdateInboundConfig writes only the v3.5 inbound-config snapshot columns
// (plus desired_port/desired_protocol which the snapshot solely owns). Same column-scoping
// rationale as UpdateHealth / UpdateTrafficCounters: snapshot writers (admin
// create/update, reconcile backfill, post-push capture) run concurrently
// with the health pass and the traffic poll, so a full-row Save would
// clobber their writes.
func (r *nodeRepo) UpdateInboundConfig(ctx context.Context, n *domain.Node) error {
	if n == nil || n.ID == 0 {
		return fmt.Errorf("UpdateInboundConfig requires a non-zero node ID; got %+v", n)
	}
	inboundSettings, err := encryptSecret(n.InboundSettings)
	if err != nil {
		return fmt.Errorf("encrypt inbound_settings: %w", err)
	}
	streamSettings, err := encryptSecret(n.StreamSettings)
	if err != nil {
		return fmt.Errorf("encrypt stream_settings: %w", err)
	}
	return r.db.WithContext(ctx).
		Model(&nodeRow{}).
		Where("id = ?", n.ID).
		Updates(map[string]any{
			"inbound_listen":       n.InboundListen,
			"inbound_remark":       n.InboundRemark,
			"inbound_settings":     inboundSettings,
			"stream_settings":      streamSettings,
			"sniffing":             n.Sniffing,
			"allocate":             n.Allocate,
			"inbound_expiry_time":  n.InboundExpiryTime,
			"config_synced_at":     n.ConfigSyncedAt,
			"config_sync_state":    n.ConfigSyncState,
			"config_pending_since": n.ConfigPendingSince,
			"desired_port":         n.DesiredPort,
			"desired_protocol":     n.DesiredProtocol,
		}).Error
}

// CompareAndSwapRealityStream updates only the stream and sync metadata under
// a row lock. In particular, it must not write an old SpecFromNode snapshot:
// an admin may have changed the listener's port, certificate, or protocol after
// the migration listed the node. Comparing decrypted JSON also works when the
// encrypted-at-rest representation uses a fresh nonce on every write.
func (r *nodeRepo) CompareAndSwapRealityStream(ctx context.Context, panelID, nodeID int64, observedStream, normalizedStream string) (bool, error) {
	changed := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		read := tx.Where("id = ? AND panel_id = ?", nodeID, panelID)
		if tx.Dialector.Name() != "sqlite" {
			read = read.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var row nodeRow
		if err := read.First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		current, err := row.toDomain()
		if err != nil {
			return err
		}
		if current.ConfigSyncedAt == nil || current.StreamSettings != observedStream {
			return nil
		}
		encoded, err := encryptSecret(normalizedStream)
		if err != nil {
			return err
		}
		now := time.Now()
		current.ConfigSyncedAt = &now
		current.SetConfigSyncState(domain.ConfigSyncPending, now)
		result := tx.Model(&nodeRow{}).
			Where("id = ? AND panel_id = ?", nodeID, panelID).
			Updates(map[string]any{
				"stream_settings":      encoded,
				"config_synced_at":     current.ConfigSyncedAt,
				"config_sync_state":    current.ConfigSyncState,
				"config_pending_since": current.ConfigPendingSince,
			})
		if result.Error != nil {
			return result.Error
		}
		changed = result.RowsAffected == 1
		return nil
	})
	return changed, err
}

// UpdateObservedEndpoint is intentionally unable to write desired endpoint
// columns: its payload contains only the last reported values, and this SQL
// statement names only observed_port/observed_protocol. Agent reports and
// panel probes use this boundary; admin intent uses UpdateInboundConfig.
func (r *nodeRepo) UpdateObservedEndpoint(ctx context.Context, nodeID int64, observed domain.NodeObservedEndpoint) error {
	if nodeID == 0 {
		return fmt.Errorf("UpdateObservedEndpoint requires a non-zero node ID")
	}
	return r.db.WithContext(ctx).
		Model(&nodeRow{}).
		Where("id = ?", nodeID).
		Updates(map[string]any{
			"observed_port":     observed.Port,
			"observed_protocol": observed.Protocol,
		}).Error
}

// ConfirmAppliedConfig clears pending state only while the acknowledged
// listener intent still matches the current row. Acknowledgment may be a native
// applied receipt or a completed synchronous panel update. Locking the row keeps an admin
// edit from landing between the comparison and the narrow acknowledgment write.
// SQLite omits FOR UPDATE; its transaction and single-connection pool serialize
// local writers, and any transaction conflict is returned rather than bypassed.
func (r *nodeRepo) ConfirmAppliedConfig(ctx context.Context, nodeID, panelID int64, expected domain.NodeConfigIntent) (bool, error) {
	changed := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		read := tx.Where("id = ? AND panel_id = ?", nodeID, panelID)
		if tx.Dialector.Name() != "sqlite" {
			read = read.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var row nodeRow
		if err := read.First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		current, err := row.toDomain()
		if err != nil {
			return err
		}
		if current.ConfigIntent() != expected {
			return nil
		}
		if current.ConfigSyncState == domain.ConfigSyncSynced && current.ConfigPendingSince == nil &&
			current.ObservedPort == expected.Port && current.ObservedProtocol == expected.Protocol {
			return nil
		}
		current.SetConfigSyncState(domain.ConfigSyncSynced, time.Time{})
		result := tx.Model(&nodeRow{}).
			Where("id = ? AND panel_id = ?", nodeID, panelID).
			Updates(map[string]any{
				"observed_port":        expected.Port,
				"observed_protocol":    expected.Protocol,
				"config_sync_state":    current.ConfigSyncState,
				"config_pending_since": current.ConfigPendingSince,
			})
		changed = result.RowsAffected > 0
		return result.Error
	})
	if err != nil {
		return false, err
	}
	return changed, nil
}

// UpdateEnabled writes only the `enabled` column (see UpdateHealth for the
// column-scoping rationale). SetEnabled, DeleteAndSync, and reconcile's
// disappeared-inbound branch flip enabled on a node snapshot read at cycle
// start; a full-row Save there would revert health/traffic/config columns the
// concurrent loops write.
func (r *nodeRepo) UpdateEnabled(ctx context.Context, id int64, enabled bool) error {
	if id == 0 {
		return fmt.Errorf("UpdateEnabled requires a non-zero node ID")
	}
	return r.db.WithContext(ctx).
		Model(&nodeRow{}).
		Where("id = ?", id).
		Update("enabled", enabled).Error
}

// BatchUpdateSortOrder rewrites sort_order for the listed nodes inside one
// transaction. Used by the drag-to-reorder UI: the admin drags a row, the
// frontend re-numbers the visible list in 10-step increments, and POSTs the
// whole list back here. Doing this row-by-row outside a tx would leave the
// table in a half-reordered state if the request was interrupted.
func (r *nodeRepo) BatchUpdateSortOrder(ctx context.Context, updates []ports.NodeSortUpdate) error {
	if len(updates) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, u := range updates {
			if err := tx.Model(&nodeRow{}).
				Where("id = ?", u.NodeID).
				Update("sort_order", u.SortOrder).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *nodeRepo) Delete(ctx context.Context, id int64) error {
	// The node's destination source rule leaves with it, in the same
	// transaction: it is keyed by node id with no foreign key, so nothing
	// else would ever find it again, and the compiler would keep reading a
	// rule for an inbound that no longer exists.
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// The state lock first (see lockDestState): the source rule goes with
		// the node, and its removal is a definition write.
		if err := lockDestState(tx); err != nil {
			return err
		}
		if err := tx.Delete(&nodeRow{}, id).Error; err != nil {
			return err
		}
		if err := tx.Where("node_id = ?", id).Delete(&subscriptionLinePositionRow{}).Error; err != nil {
			return err
		}
		if err := deleteNodeRoutesTx(tx, id); err != nil {
			return err
		}
		return deleteDestSourceRuleTx(tx, id)
	})
}

func (r *nodeRepo) GetByID(ctx context.Context, id int64) (*domain.Node, error) {
	var row nodeRow
	if err := r.db.WithContext(ctx).First(&row, id).Error; err != nil {
		return nil, wrapNotFound(err)
	}
	node, err := row.toDomain()
	return r.withTransit(ctx, node, err)
}

func (r *nodeRepo) GetByPanelInbound(ctx context.Context, panelID int64, inboundID int) (*domain.Node, error) {
	var row nodeRow
	err := r.db.WithContext(ctx).
		Where("panel_id = ? AND inbound_id = ?", panelID, inboundID).
		First(&row).Error
	if err != nil {
		return nil, wrapNotFound(err)
	}
	node, err := row.toDomain()
	return r.withTransit(ctx, node, err)
}

// GetByPanelInboundBare is GetByPanelInbound without attachNodeState: the node
// row alone (ports.NodeBareReader). Its routes, readiness, probe and position
// fields are zero, so only a caller that reads the node's own columns may use it.
func (r *nodeRepo) GetByPanelInboundBare(ctx context.Context, panelID int64, inboundID int) (*domain.Node, error) {
	var row nodeRow
	err := r.db.WithContext(ctx).
		Where("panel_id = ? AND inbound_id = ?", panelID, inboundID).
		First(&row).Error
	if err != nil {
		return nil, wrapNotFound(err)
	}
	return row.toDomain()
}

func (r *nodeRepo) UpdateCertBinding(ctx context.Context, nodeID int64, source domain.CertSource, certID int64) error {
	if nodeID == 0 {
		return fmt.Errorf("UpdateCertBinding requires a non-zero node ID")
	}
	return r.db.WithContext(ctx).
		Model(&nodeRow{}).
		Where("id = ?", nodeID).
		Updates(map[string]any{
			"cert_source": string(source),
			"cert_id":     certID,
		}).Error
}

func (r *nodeRepo) ListByCertID(ctx context.Context, certID int64) ([]*domain.Node, error) {
	var rows []nodeRow
	if err := r.db.WithContext(ctx).
		Where("cert_id = ? AND cert_source = ?", certID, string(domain.CertSourceManaged)).
		Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*domain.Node, len(rows))
	for i := range rows {
		n, err := rows[i].toDomain()
		if err != nil {
			return nil, err
		}
		out[i] = n
	}
	if err := attachNodeState(ctx, r.db.WithContext(ctx), out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *nodeRepo) List(ctx context.Context) ([]*domain.Node, error) {
	var rows []nodeRow
	if err := r.db.WithContext(ctx).Order("sort_order ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*domain.Node, len(rows))
	for i := range rows {
		n, err := rows[i].toDomain()
		if err != nil {
			return nil, err
		}
		out[i] = n
	}
	if err := attachNodeState(ctx, r.db.WithContext(ctx), out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListByPanelBare is List narrowed to one server and without attachNodeState:
// that server's node rows alone, in List's order (ports.NodePanelBareLister).
// Their routes, readiness, probe and position fields are zero, so only a caller
// that reads the nodes' own columns may use it.
func (r *nodeRepo) ListByPanelBare(ctx context.Context, panelID int64) ([]*domain.Node, error) {
	var rows []nodeRow
	if err := r.db.WithContext(ctx).Where("panel_id = ?", panelID).
		Order("sort_order ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*domain.Node, len(rows))
	for i := range rows {
		n, err := rows[i].toDomain()
		if err != nil {
			return nil, err
		}
		out[i] = n
	}
	return out, nil
}

var nodeSortAllowlist = map[string]string{
	"id":           "id",
	"display_name": "display_name",
	"sort_order":   "sort_order",
	"created_at":   "created_at",
	"panel_id":     "panel_id",
	"region":       "region",
}

func (r *nodeRepo) ListPaged(ctx context.Context, p ports.Pagination) ([]*domain.Node, int64, error) {
	// The hidden listeners of tunnel-mode lines are not nodes an administrator
	// lists; they are reached through the lines of their parent.
	q := r.db.WithContext(ctx).Model(&nodeRow{}).Where("parent_node_id = 0")
	if like := keywordLike(p.Keyword); like != "" {
		// tags is a JSON-encoded text column; the LIKE on it gives "any
		// tag substring matches" which is what admin expects.
		q = q.Where(
			likeCols("display_name", "server_address", "region", "tags"),
			like, like, like, like,
		)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []nodeRow
	if err := applyPagination(q, p, nodeSortAllowlist, "sort_order").Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]*domain.Node, len(rows))
	for i := range rows {
		n, err := rows[i].toDomain()
		if err != nil {
			return nil, 0, err
		}
		out[i] = n
	}
	if err := attachNodeState(ctx, r.db.WithContext(ctx), out); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

func (r *nodeRepo) ListEnabled(ctx context.Context) ([]*domain.Node, error) {
	var rows []nodeRow
	// ListEnabled feeds group membership and subscriptions, which never see the
	// hidden listener of a tunnel line: the subscription renders it as a line
	// of its parent.
	err := r.db.WithContext(ctx).
		Where("enabled = ? AND parent_node_id = 0", true).
		Order("sort_order ASC, id ASC").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]*domain.Node, len(rows))
	for i := range rows {
		n, err := rows[i].toDomain()
		if err != nil {
			return nil, err
		}
		out[i] = n
	}
	if err := attachNodeState(ctx, r.db.WithContext(ctx), out); err != nil {
		return nil, err
	}
	return out, nil
}

// withTransit attaches managed relay readiness to one loaded node.
func (r *nodeRepo) withTransit(ctx context.Context, node *domain.Node, err error) (*domain.Node, error) {
	if err != nil {
		return nil, err
	}
	if err := attachNodeState(ctx, r.db.WithContext(ctx), []*domain.Node{node}); err != nil {
		return nil, err
	}
	return node, nil
}

// attachNodeState is every piece of loaded, non-column state a node read
// carries: transit readiness and each line's explicit position. All node read
// paths that feed render or an admin list go through it, so a new piece of
// state added here reaches all of them.
func attachNodeState(ctx context.Context, db *gorm.DB, nodes []*domain.Node) error {
	if err := attachTransitState(ctx, db, nodes); err != nil {
		return err
	}
	return attachLinePositions(ctx, db, nodes)
}
