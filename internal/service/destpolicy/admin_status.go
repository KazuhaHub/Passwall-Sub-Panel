package destpolicy

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KazuhaHub/passwall-protocol/protocol"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/log"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

func zeroSettings() ports.UISettings { return ports.UISettings{} }

// describeRules names the rules of the published snapshot, so a test trace can
// say "blocked by BitTorrent" instead of "p12x2".
func describeRules(cb *cachedBase) map[string]TestStep {
	names := map[int64]string{}
	for _, p := range cb.doc.Policy {
		names[p.ID] = p.Name
	}
	out := map[string]TestStep{}
	for _, group := range [][]baseRule{cb.base.allow, cb.base.block, cb.base.watch} {
		for _, r := range group {
			kind := "block"
			if r.action == protocol.RuleAllow {
				kind = "allow"
			}
			// A report-only rule is named like an enforced one; report_only is
			// what says a hit on it does not block.
			out[r.id] = TestStep{Kind: kind, ReportOnly: r.report, PolicyID: r.policyID, Name: names[r.policyID]}
		}
	}
	for _, g := range cb.base.sources {
		for _, n := range g.nodes {
			out["s"+strconv.FormatInt(n, 10)] = TestStep{Kind: "source", ReportOnly: g.report, NodeID: n, SourceMode: g.mode}
		}
	}
	// An allowlist group's three rules (the group's name is read when a trace is
	// made: the snapshot does not carry it).
	for _, g := range cb.base.groups {
		id := "g" + strconv.FormatInt(g.id, 10)
		for _, rule := range []string{id, id + "x1", id + "x2"} {
			out[rule] = TestStep{Kind: "group", ReportOnly: g.report, GroupID: g.id}
		}
	}
	return out
}

// NodeState is one node's delivery state, as the status page shows it.
type NodeState struct {
	PanelID      int64  `json:"panel_id"`
	AgentID      string `json:"agent_id"`
	PanelName    string `json:"panel_name"`
	Kind         string `json:"kind"`
	Engine       string `json:"engine"`
	AgentVersion string `json:"agent_version"`
	Supports     struct {
		Policy bool `json:"policy"`
		Hits   bool `json:"hits"`
		Usage  bool `json:"usage"`
	} `json:"supports"`
	// Collect is the panel's recording choice (off, hits, hits_and_usage),
	// CollectEffective what the node was told, and Collecting whether it is
	// recording now (derived, never reported). Empty/false for a node that is not
	// a Passwall Node.
	Collect          string `json:"collect"`
	CollectEffective string `json:"collect_effective"`
	Collecting       bool   `json:"collecting"`
	// CollectingUsage is Collecting at the per-site usage level (tier B).
	CollectingUsage bool `json:"collecting_usage"`
	// UsageRefused: the panel is set to per-site usage and the node refused the
	// collect-only policy that records it, so none is recorded and PSP does not
	// send it again until the node's capabilities or release change or the
	// administrator retries. Rules and hits are unaffected.
	UsageRefused bool `json:"usage_refused"`
	// Resolve is the panel's choice of how hostnames meet IP rules (as_is or
	// on_demand), ResolveEffective what the node was sent ("on_demand", or "" for
	// as_is), and ResolveUnavailable why a node set to on_demand does not run it:
	// "version" (it does not declare the capability) or "route_only" (an inbound's
	// sniffing would substitute the name), null when nothing holds it back. Empty
	// for a node that is not a Passwall Node.
	Resolve            string  `json:"resolve"`
	ResolveEffective   string  `json:"resolve_effective"`
	ResolveUnavailable *string `json:"resolve_unavailable"`
	// State is none, paused, unsupported_kind, not_enrolled, unsupported_version, pending,
	// applied, rejected, over_limit, sniffing or offline. "sniffing" is only the
	// node refusing the policy for its sniffing; inbounds the PANEL found unable
	// to sniff leave the state as it is and fill sniffing_insufficient, because
	// the node runs everything else.
	State          string                   `json:"state"`
	FallbackReason string                   `json:"fallback_reason"`
	OverLimit      *domain.DestPublishError `json:"over_limit"`
	Sniffing       []SniffView              `json:"sniffing_insufficient"`
	// SniffingAllowExemptLost: with inbounds listed in sniffing_insufficient AND
	// an enforced domain allow rule in force here, that allow does not apply on
	// those inbounds, so blocks that need no sniffing (ports, IP ranges, source)
	// can catch what it would have exempted.
	SniffingAllowExemptLost bool   `json:"sniffing_allow_exempt_lost"`
	MintedAt                *int64 `json:"minted_at"`
	PendingSince            *int64 `json:"pending_since"`
	AppliedAt               *int64 `json:"applied_at"`
	AppliedRules            int    `json:"applied_rules"`
	LastReportAt            *int64 `json:"last_report_at"`
	// RulesDataVersion is the geosite release behind the policy the node
	// reports it runs (null when unknown: a policy minted before this process
	// started, or none).
	RulesDataVersion *string `json:"rules_data_version"`
	// GeoIPUnavailable: a source rule of one of this node's inbounds could
	// not be expanded for want of a GeoIP database and is not enforced.
	GeoIPUnavailable bool `json:"geoip_unavailable"`
	// SourceRulesEmpty: a source rule of one of this node's inbounds comes to no
	// address, so it is not enforced.
	SourceRulesEmpty bool `json:"source_rules_empty"`
	// SourceSpoofable and SourceCDN name the inbounds here whose source rule
	// does not judge the user's own address (SourceReach).
	SourceSpoofable []string            `json:"source_spoofable,omitempty"`
	SourceCDN       []string            `json:"source_cdn,omitempty"`
	AllowlistGroups []AllowlistGroupRef `json:"allowlist_groups"`
	// SniffingGroupsDropped are the allowlist groups this node was not sent
	// because an enabled inbound cannot supply the sniffing their domain rules
	// need: the group does not apply on ANY inbound of this node.
	SniffingGroupsDropped []AllowlistGroupRef `json:"sniffing_groups_dropped"`
	Hits24h               *int64              `json:"hits_24h"`
	// ReportOnlyNotDeployed says why this node was sent the policy without its
	// report-only rules: "sniffing" (an inbound's sniffing cannot supply what
	// they need) or "limit" (they overrun the node's budget). Null when all
	// deployed. Enforced rules are unaffected either way. It is the status-page
	// face of the node issue destination_policy_report_only_not_deployed.
	ReportOnlyNotDeployed *string `json:"report_only_not_deployed"`
}

// AllowlistGroupRef is an allowlist group a node runs.
type AllowlistGroupRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// SniffView names an inbound whose sniffing cannot supply the policy's needs.
type SniffView struct {
	Listener string `json:"listener"`
	Label    string `json:"label"`
	NodeID   int64  `json:"node_id"`
	Reason   string `json:"reason,omitempty"`
}

// StatusView is the whole status.
type StatusView struct {
	Generation          int64                    `json:"generation"`
	PublishedGeneration int64                    `json:"published_generation"`
	LastWriteAt         *int64                   `json:"last_write_at"`
	NextPublishAt       *int64                   `json:"next_publish_at"`
	ApplyETAMS          int64                    `json:"apply_eta_ms"`
	Paused              bool                     `json:"paused"`
	PublishError        *domain.DestPublishError `json:"publish_error"`
	PublishErrorAt      *int64                   `json:"publish_error_at"`
	// GeositeRelease is the rule-data version in force; GeoIPUnavailable that
	// a country in force cannot be expanded.
	GeositeRelease   string         `json:"geosite_release"`
	GeoIPUnavailable bool           `json:"geoip_unavailable"`
	Totals           map[string]int `json:"totals"`
	Nodes            []NodeState    `json:"nodes"`
	Policies         map[string]any `json:"policy_notes"`
}

func ms(t *time.Time) *int64 {
	if t == nil {
		return nil
	}
	v := t.UnixMilli()
	return &v
}

// Status reads the publish state and every node's delivery state.
func (a *Admin) Status(ctx context.Context) (*StatusView, error) {
	st, err := a.Service.state.Get(ctx)
	if err != nil {
		return nil, err
	}
	now := a.Now()
	eff := a.Service.effective(ctx)
	poll := 0
	if a.Settings != nil {
		if set, err := a.Settings.Load(ctx, zeroSettings()); err == nil {
			poll = set.NodePollSeconds
		}
	}
	if poll <= 0 {
		poll = protocol.DefaultNextPollSeconds
	}
	cycle := time.Duration(poll) * time.Second

	v := &StatusView{
		Generation: st.Generation, PublishedGeneration: st.PublishedGeneration, LastWriteAt: ms(st.LastWriteAt),
		Paused: st.Paused, PublishError: st.PublishError, PublishErrorAt: ms(st.PublishErrorAt),
		Totals: map[string]int{}, Nodes: []NodeState{}, Policies: map[string]any{},
	}
	// next_publish_at: when the debounce (or its cap) lets the pending change
	// out. apply_eta_ms adds one sync cycle: the node still has to fetch it.
	if st.Unpublished() {
		window := eff.PolicyApplyMin()
		next := now
		if st.LastWriteAt != nil {
			next = st.LastWriteAt.Add(window)
		}
		if st.FirstUnpublishedAt != nil {
			if capAt := st.FirstUnpublishedAt.Add(maxWaitFactor * window); capAt.Before(next) {
				next = capAt
			}
		}
		if next.Before(now) {
			next = now
		}
		v.NextPublishAt = ms(&next)
		v.ApplyETAMS = int64(next.Sub(now)/time.Millisecond) + cycle.Milliseconds()
	}
	info, err := a.Service.Info(ctx)
	if err != nil {
		return nil, err
	}
	v.GeositeRelease, v.GeoIPUnavailable = info.Geosite, info.GeoIPUnavailable
	for id, n := range info.Policies {
		v.Policies[strconv.FormatInt(id, 10)] = n
	}

	panels, err := a.Panels.List(ctx)
	if err != nil {
		return nil, err
	}
	agentByPanel := map[int64]*domain.NodeAgent{}
	if a.Agents != nil {
		agents, err := a.Agents.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, ag := range agents {
			agentByPanel[ag.PanelID] = ag
		}
	}
	var panelHits map[int64]int64
	if a.Hits != nil {
		since := now.UTC().Add(-24 * time.Hour).Truncate(time.Hour).UnixMilli()
		// A count that cannot be read costs hits_24h (null), never the status.
		if panelHits, err = a.Hits.PanelCounts(ctx, since); err != nil {
			log.Warn("destination status: 24-hour hit count unavailable", "err", err)
			panelHits = nil
		}
	}
	reach, err := a.Service.reachByServer(ctx)
	if err != nil {
		return nil, err
	}
	rows := map[string]*domain.DestAgentPolicy{}
	rowList, err := a.Service.agents.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rowList {
		rows[r.AgentID] = r
	}

	// A group's name is read once per status read, however many nodes apply it.
	groupNames := map[int64]string{}
	groupName := func(gid int64) string {
		if name, ok := groupNames[gid]; ok {
			return name
		}
		name := ""
		if a.Groups != nil {
			if g, err := a.Groups.GetByID(ctx, gid); err == nil && g != nil {
				name = g.Name
			}
		}
		groupNames[gid] = name
		return name
	}
	for _, panel := range panels {
		ns := NodeState{
			PanelID: panel.ID, PanelName: panel.Name, Kind: string(domain.NormalizePanelKind(panel.Kind)),
			Sniffing: []SniffView{}, AllowlistGroups: []AllowlistGroupRef{}, SniffingGroupsDropped: []AllowlistGroupRef{},
		}
		agent := agentByPanel[panel.ID]
		switch {
		case domain.NormalizePanelKind(panel.Kind) != domain.PanelKindPSP:
			ns.State = "unsupported_kind"
			v.Nodes = append(v.Nodes, ns)
			v.Totals[ns.State]++
			continue
		case agent == nil:
			// No agent has enrolled on this native panel yet: nothing can run a
			// policy here, and it is not an old node that needs an upgrade.
			ns.State = "not_enrolled"
			v.Nodes = append(v.Nodes, ns)
			v.Totals[ns.State]++
			continue
		}
		ns.AgentID, ns.Engine, ns.AgentVersion = agent.AgentID, string(agent.ObservedCoreEngine), panel.PanelVersion
		ns.Supports.Policy = policyHasCapability(agent.ObservedCapabilities)
		ns.Supports.Hits = slices.Contains(agent.ObservedCapabilities, capabilityAuditHits)
		ns.Supports.Usage = slices.Contains(agent.ObservedCapabilities, capabilityAuditUsage)
		ns.LastReportAt = ms(agent.LastSeen)
		row := rows[agent.AgentID]
		if row == nil {
			row = &domain.DestAgentPolicy{AgentID: agent.AgentID}
		}
		// Recording: what the panel is set to (collect), what the node was told
		// (collect_effective), whether it is recording now (collecting, derived,
		// never reported: a quiet node sends nothing) and its hits in 24 hours,
		// null where the node cannot record.
		ns.Collect = string(panel.AuditCollect.Normalized())
		ns.CollectEffective = row.CollectEffective
		ns.Collecting = Collecting(row, agent.ObservedCapabilities, agent.ObservedCoreEngine)
		ns.CollectingUsage = CollectingUsage(row, agent.ObservedCapabilities, agent.ObservedCoreEngine)
		ns.UsageRefused = panel.AuditCollect.Normalized() == domain.AuditCollectHitsAndUsage &&
			a.Service.CollectOnlyRefused(agent.AgentID, agent.ObservedCapabilities, panel.PanelVersion)
		// How hostnames meet IP rules: what the panel is set to, what the node was
		// sent, and why a node set to on_demand is not running it.
		ns.Resolve = string(panel.DestResolve.Normalized())
		ns.ResolveEffective = row.ResolveEffective
		if panel.DestResolve.Normalized() == domain.DestResolveOnDemand {
			switch {
			case resolveUnavailableVersion(panel.DestResolve, agent.ObservedCapabilities):
				why := "version"
				ns.ResolveUnavailable = &why
			case row.ResolveUnavailable != "":
				why := row.ResolveUnavailable
				ns.ResolveUnavailable = &why
			}
		}
		if panelHits != nil && ns.Supports.Hits {
			n := panelHits[panel.ID]
			ns.Hits24h = &n
		}
		if row.ReportOnlyShed != "" {
			shed := row.ReportOnlyShed
			ns.ReportOnlyNotDeployed = &shed
		}
		ns.FallbackReason = string(row.FallbackReason)
		ns.MintedAt, ns.AppliedAt, ns.AppliedRules = ms(row.MintedAt), ms(row.AppliedAt), row.AppliedRuleCount
		for _, gid := range row.AppliedGroups {
			ns.AllowlistGroups = append(ns.AllowlistGroups, AllowlistGroupRef{ID: gid, Name: groupName(gid)})
		}
		if row.SniffingGroupsDropped != "" {
			var ids []int64
			if json.Unmarshal([]byte(row.SniffingGroupsDropped), &ids) == nil {
				for _, gid := range ids {
					ns.SniffingGroupsDropped = append(ns.SniffingGroupsDropped, AllowlistGroupRef{ID: gid, Name: groupName(gid)})
				}
			}
		}
		if row.OverLimit != "" {
			var o domain.DestPublishError
			if json.Unmarshal([]byte(row.OverLimit), &o) == nil {
				ns.OverLimit = &o
			}
		}
		sniffRaw := row.PrecheckListeners
		if sniffRaw == "" && row.FallbackReason == domain.DestFallbackRejected && row.ReportedIssue == IssueSniffInsufficient {
			// The node itself reported the listeners (a plain list of keys).
			var keys []string
			if json.Unmarshal([]byte(row.ReportedListeners), &keys) == nil {
				var f []sniffFinding
				for _, k := range keys {
					id, _ := protocol.ListenerKey(k).RowID()
					f = append(f, sniffFinding{Listener: k, NodeID: id, Reason: "reported by the node"})
				}
				b, _ := json.Marshal(f)
				sniffRaw = string(b)
			}
		}
		if sniffRaw != "" {
			var f []sniffFinding
			if json.Unmarshal([]byte(sniffRaw), &f) == nil {
				for _, x := range f {
					ns.Sniffing = append(ns.Sniffing, SniffView{Listener: x.Listener, Label: x.Label, NodeID: x.NodeID, Reason: x.Reason})
				}
			}
		}
		ns.SniffingAllowExemptLost = len(ns.Sniffing) > 0 && (info.domainAllowAll || info.domainAllowPanels[panel.ID])
		if row.ReportedState == protocol.PolicyStateApplied && row.ReportedSHA256 != "" {
			a.Service.mu.Lock()
			if info, ok := a.Service.digests[row.ReportedSHA256]; ok {
				rel := info.geosite
				ns.RulesDataVersion = &rel
			}
			a.Service.mu.Unlock()
		}
		ns.SourceSpoofable, ns.SourceCDN = reach[panel.ID].Spoofable, reach[panel.ID].CDN
		for nodeID, note := range info.SourceNotes {
			if (note == noteGeoIPUnavailable || note == noteEmpty) && a.nodeOnPanel(ctx, nodeID, panel.ID) {
				ns.GeoIPUnavailable = ns.GeoIPUnavailable || note == noteGeoIPUnavailable
				ns.SourceRulesEmpty = ns.SourceRulesEmpty || note == noteEmpty
			}
		}

		offline := agent.OfflineAt(now, 3*cycle)
		unchanged := row.MintedSHA256 == row.ReportedSHA256
		switch {
		case !ns.Supports.Policy:
			ns.State = "unsupported_version"
		case st.Paused:
			ns.State = "paused"
		case offline:
			ns.State = "offline"
		case row.FallbackReason == domain.DestFallbackOverLimit:
			ns.State = "over_limit"
		case row.FallbackReason == domain.DestFallbackRejected && row.ReportedIssue == IssueSniffInsufficient:
			// The NODE refused the policy for sniffing the panel's own check let
			// through; PSP itself sends a policy restricted to the inbounds that
			// can sniff and leaves the state at applied (sniffing_insufficient
			// then lists the inbounds).
			ns.State = "sniffing"
		case row.FallbackReason == domain.DestFallbackRejected:
			ns.State = "rejected"
		case row.MintedSHA256 == "" && row.ReportedSHA256 == "":
			ns.State = "none"
		case !unchanged || row.ReportedState != protocol.PolicyStateApplied:
			ns.State = "pending"
			if row.MintedAt != nil {
				ns.PendingSince = ms(row.MintedAt)
			}
		default:
			ns.State = "applied"
		}
		if (row.ReportedSHA256 == "" || row.ReportedSHA256 == collectOnlyDigest) && row.ReportedState == protocol.PolicyStateApplied {
			// The node has reported that it runs no policy (nothing in force, or
			// a pause it has synced). The record of what it last applied is kept
			// for a fallback, but it is not what the node runs now. Until it
			// reports, a paused node still runs what it had.
			ns.AllowlistGroups, ns.AppliedRules = []AllowlistGroupRef{}, 0
		}
		v.Nodes = append(v.Nodes, ns)
		v.Totals[ns.State]++
	}
	slices.SortFunc(v.Nodes, func(x, y NodeState) int { return strings.Compare(x.PanelName, y.PanelName) })
	return v, nil
}

// nodeOnPanel reports whether inbound nodeID belongs to the panel.
func (a *Admin) nodeOnPanel(ctx context.Context, nodeID, panelID int64) bool {
	n, err := a.Nodes.GetByID(ctx, nodeID)
	return err == nil && n.PanelID == panelID
}
