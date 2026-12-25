package destpolicy

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// snapshotDoc is the published serialisation of every definition Compile reads.
// It holds only what is IN FORCE: policies that are on or report-only, the lists they
// (and the source rules) reference, the exemptions that have not expired, and
// the source rules that are on. Everything else is irrelevant to a node and
// would make an edit of a policy nobody enabled look like a change.
//
// It is canonical: every slice is in a fixed order and the struct field order
// is the key order, so the same definitions marshal to the same bytes.
type snapshotDoc struct {
	Version    int    `json:"v"`
	Generation int64  `json:"generation"`
	GeoIP      string `json:"geoip_sha256,omitempty"`
	// Geosite is the geosite release the lists in force were derived from.
	Geosite string       `json:"geosite_release,omitempty"`
	Lists   []snapList   `json:"lists"`
	Policy  []snapPolicy `json:"policies"`
	Exempt  []int64      `json:"exempt"`
	Sources []snapSource `json:"sources"`
	// Groups are the allowlist groups in force (report or on). Absent when there
	// are none, so a snapshot without any is byte-identical to what it was.
	Groups []snapGroup `json:"groups,omitempty"`
}

// snapGroup is one allowlist group in force. State is "report" or "on".
type snapGroup struct {
	ID    int64   `json:"id"`
	State string  `json:"state"`
	Lists []int64 `json:"lists,omitempty"`
	Base  int64   `json:"base,omitempty"`
	Extra int64   `json:"extra,omitempty"`
}

type snapList struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Side    string `json:"side"`
	Ready   bool   `json:"ready"`
	Entries string `json:"entries"`
}

type snapPolicy struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Action   string `json:"action"`
	Priority int    `json:"priority"`
	Scope    string `json:"scope"`
	// State is "report" for a report-only policy and absent for an enforced
	// one, so a snapshot of enforced policies is byte-identical to what it was
	// before the report state existed.
	State  string                  `json:"state,omitempty"`
	Groups []int64                 `json:"groups,omitempty"`
	Panels []int64                 `json:"panels,omitempty"`
	Lists  []int64                 `json:"lists,omitempty"`
	Inline domain.DestPolicyInline `json:"inline"`
}

type snapSource struct {
	Node int64 `json:"node"`
	// Mode is "allow" for an allow-only rule and absent for a deny, so a
	// snapshot from before the mode existed denies and one of deny rules is
	// byte-identical to what it was.
	Mode string `json:"mode,omitempty"`
	// State is "report" for a report-only source rule, absent when enforced.
	State     string   `json:"state,omitempty"`
	Countries []string `json:"countries,omitempty"`
	CIDRs     []string `json:"cidrs,omitempty"`
}

// newSnapshotDoc selects what is in force from a consistent read of the
// definitions. now decides which exemptions have expired: an expired one is
// left out even though the cleanup has not deleted it yet.
func newSnapshotDoc(defs *domain.DestDefinitions, state *domain.DestPolicyState, now time.Time) *snapshotDoc {
	doc := &snapshotDoc{
		Version: snapshotFormatVersion, Generation: defs.Generation,
		Lists: []snapList{}, Policy: []snapPolicy{}, Exempt: []int64{}, Sources: []snapSource{},
	}
	if state != nil {
		doc.GeoIP, doc.Geosite = state.GeoIPSHA256, state.GeositeRelease
	}
	used := map[int64]bool{}
	// Allow policies before block ones, each by priority then id: the order
	// the rules are emitted in. ReadDefinitions already orders by (action,
	// priority, id); sorting again keeps the document independent of that.
	policies := slices.Clone(defs.Policies)
	slices.SortStableFunc(policies, func(a, b *domain.DestPolicy) int {
		if a.Action != b.Action {
			if a.Action == domain.DestActionAllow {
				return -1
			}
			return 1
		}
		if a.Priority != b.Priority {
			return a.Priority - b.Priority
		}
		return int(a.ID - b.ID)
	})
	for _, p := range policies {
		// A policy is in force when it is on, or when it is a BLOCK policy in the
		// report state. An allow policy has no report state (it would have to
		// change a verdict to be reported); a stored one is treated as off.
		if p.State != domain.DestStateOn && !(p.State == domain.DestStateReport && p.Action == domain.DestActionBlock) {
			continue
		}
		sp := snapPolicy{
			ID: p.ID, Name: p.Name, Action: string(p.Action), Priority: p.Priority, Scope: string(p.Scope),
			Lists: slices.Clone(p.ListIDs), Inline: p.Inline,
		}
		if p.State == domain.DestStateReport {
			sp.State = string(domain.DestStateReport)
		}
		slices.Sort(sp.Lists)
		switch p.Scope {
		case domain.DestScopeGroups:
			sp.Groups = slices.Clone(p.GroupIDs)
			slices.Sort(sp.Groups)
		case domain.DestScopePanels:
			sp.Panels = slices.Clone(p.PanelIDs)
			slices.Sort(sp.Panels)
		}
		for _, id := range sp.Lists {
			used[id] = true
		}
		doc.Policy = append(doc.Policy, sp)
	}
	for _, r := range defs.SourceRules {
		if r.State != domain.DestStateOn && r.State != domain.DestStateReport {
			continue
		}
		src := snapSource{Node: r.NodeID, Countries: slices.Clone(r.Countries), CIDRs: slices.Clone(r.CIDRs)}
		if r.State == domain.DestStateReport {
			src.State = string(domain.DestStateReport)
		}
		if r.Mode == domain.DestSourceAllow {
			src.Mode = string(domain.DestSourceAllow)
		}
		doc.Sources = append(doc.Sources, src)
	}
	for _, m := range defs.GroupModes {
		if m.State != domain.DestStateOn && m.State != domain.DestStateReport {
			continue
		}
		g := snapGroup{ID: m.GroupID, State: string(m.State), Lists: slices.Clone(m.ListIDs), Base: m.BaseListID, Extra: m.ExtraListID}
		slices.Sort(g.Lists)
		g.Lists = slices.Compact(g.Lists)
		for _, id := range append([]int64{g.Base, g.Extra}, g.Lists...) {
			if id != 0 { // 0 is "none yet"; a negative id is a list a save has not stored (Admin's hypothesis)
				used[id] = true
			}
		}
		doc.Groups = append(doc.Groups, g)
	}
	slices.SortFunc(doc.Groups, func(a, b snapGroup) int { return int(a.ID - b.ID) })
	for _, l := range defs.Lists {
		if !used[l.ID] {
			continue
		}
		doc.Lists = append(doc.Lists, snapList{ID: l.ID, Name: l.Name, Side: string(l.Side), Ready: l.Ready(), Entries: string(l.Entries)})
	}
	for _, e := range defs.Exemptions {
		if e.ExpiresAt != nil && !e.ExpiresAt.After(now) {
			continue
		}
		doc.Exempt = append(doc.Exempt, e.UserID)
	}
	slices.Sort(doc.Exempt)
	return doc
}

// empty reports whether nothing in the document reaches a node.
func (d *snapshotDoc) empty() bool {
	return len(d.Policy) == 0 && len(d.Sources) == 0 && len(d.Groups) == 0
}

func (d *snapshotDoc) marshal() ([]byte, error) { return json.Marshal(d) }

func parseSnapshotDoc(body []byte) (*snapshotDoc, error) {
	var doc snapshotDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("destpolicy: the published snapshot does not decode: %w", err)
	}
	if doc.Version != snapshotFormatVersion {
		return nil, fmt.Errorf("destpolicy: snapshot format %d is not understood", doc.Version)
	}
	return &doc, nil
}
