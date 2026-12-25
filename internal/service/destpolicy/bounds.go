package destpolicy

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/KazuhaHub/passwall-protocol/protocol"
	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// serverViews are the upper-bound views the limits are judged on, one for each
// server, by panel id.
//
// THE LIMITS ARE A NODE'S OWN. A server is only sent the source rules of its
// own inbounds (and of the landings whose tunnel listeners it has), in the form
// its node takes, so judging every server's rules as one policy refuses a fleet
// whose servers each fit. Everything else is the same upper bound for all of
// them: every policy and every group, whatever its scope.
//
// "Takes" is what the node's last report declared. A node that is offline still
// counts, one that never reported is judged as taking the expanded form, and
// one that loses the capability after a publish is caught by Compile's own
// per-node limit. Nil without the fleet's inbounds and reports (Deps).
//
// added are inbounds about to be made, counted with the stored ones.
func (s *Service) serverViews(ctx context.Context, added ...*domain.Node) (map[int64]nodeView, error) {
	if s.nodes == nil || s.reports == nil {
		return nil, nil
	}
	nodes, err := s.nodes.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("destpolicy: list the inbounds: %w", err)
	}
	agents, err := s.reports.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("destpolicy: list the node agents: %w", err)
	}
	capable := map[int64]bool{}
	for _, a := range agents {
		capable[a.PanelID] = slices.Contains(a.ObservedCapabilities, protocol.CapabilitySourceCountries)
	}
	views := map[int64]nodeView{}
	for _, n := range append(slices.Clone(nodes), added...) {
		v, ok := views[n.PanelID]
		if !ok {
			v = nodeView{bound: true, enforcedSources: true, countries: capable[n.PanelID],
				nodeIDs: map[int64]bool{}, parents: map[int64]int64{}}
			views[n.PanelID] = v
		}
		v.nodeIDs[n.ID] = true
		if n.IsTunnelChild() {
			v.parents[n.ID] = n.ParentNodeID
		}
	}
	return views, nil
}

// CheckTunnelListeners refuses making listeners of landing's tunnel lines on the
// servers panels when its source rule, which they take with them, would not be
// enforced there (judgement.refusedAfter). A listener is neither a publish nor a
// rule save, so it is asked about here.
func (s *Service) CheckTunnelListeners(ctx context.Context, landing int64, panels []int64) error {
	st, err := s.state.Get(ctx)
	if err != nil {
		return err
	}
	if st.PublishedGeneration == 0 {
		return nil
	}
	cb, err := s.baseFor(ctx, st.PublishedGeneration)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(cb.base.sources, func(g baseSource) bool { return !g.report && slices.Contains(g.nodes, landing) }) {
		return nil
	}
	// Stand-ins for the listeners, which have no row yet: ids no inbound has.
	added := make([]*domain.Node, len(panels))
	for i, panel := range panels {
		added[i] = &domain.Node{ID: math.MaxInt64 - int64(i), PanelID: panel, ParentNodeID: landing}
	}
	views, err := s.serverViews(ctx)
	if err != nil {
		return err
	}
	with, err := s.serverViews(ctx, added...)
	if err != nil {
		return err
	}
	panel, over := judge(cb.base, with).refusedAfter(judge(cb.base, views))
	if over == nil {
		return nil
	}
	server := s.serverName(ctx, panel)
	return &domain.CodedValidationError{
		Code:   CodePolicyOverLimit,
		Params: map[string]string{"server": server, "kind": over.Kind, "used": strconv.Itoa(over.Used), "limit": strconv.Itoa(over.Limit)},
		Msg: fmt.Sprintf("the listener would take its landing's source rule to server %s, whose policy would be over its %s limit (%d of %d)",
			server, over.Kind, over.Used, over.Limit),
	}
}

// judgement is one set of definitions on one set of servers, as the limits see
// it.
type judgement struct {
	base  *base
	views map[int64]nodeView
	boundOf
}

func judge(b *base, views map[int64]nodeView) judgement {
	return judgement{base: b, views: views, boundOf: bounds(b, views)}
}

// refusedAfter is why going from was to now must be refused, with the server it
// is about, or nil. It is the ONE question of a publish, a save and a new tunnel
// listener, and it has two halves:
//
//   - now adds to a limit (worseThan);
//   - a server over a limit would get an ENFORCED source rule on an inbound that
//     neither was nor any of also enforces, with that same definition. A node over
//     a limit runs its last known good, so such a rule is simply not there: the
//     inbound would accept every source although it grew no figure (the same set
//     on one more inbound, or report to on). A changed definition counts as new,
//     whichever way it changed.
//
// Removing a rule, switching it off or to report, and anything that leaves the
// enforced source rules as they are, are not refused by the second half.
func (now judgement) refusedAfter(was judgement, also ...judgement) (int64, *domain.DestPublishError) {
	if panel, refused := worseThan(now.usage, was.usage); refused != nil {
		return panel, refused
	}
	for _, panel := range slices.Sorted(maps.Keys(now.views)) {
		over := now.usage[panel].over()
		if over == nil {
			continue
		}
		known := was.enforced(panel)
		for _, a := range also {
			maps.Copy(known, a.enforced(panel))
		}
		for pair := range now.enforced(panel) {
			if !known[pair] {
				return panel, over
			}
		}
	}
	return 0, nil
}

// enforcedOn is one enforced source definition on one inbound.
type enforcedOn struct {
	inbound    int64
	definition string
}

// enforced is what the source rules enforce on a server's inbounds. Nothing for
// a judgement of nothing (the zero value).
func (j judgement) enforced(panel int64) map[enforcedOn]bool {
	out := map[enforcedOn]bool{}
	if j.base == nil {
		return out
	}
	v := j.views[panel]
	for _, g := range j.base.sources {
		if g.report {
			continue
		}
		for _, n := range g.nodes {
			if v.nodeIDs[n] {
				out[enforcedOn{n, g.definition}] = true
			}
		}
		for child, parent := range v.parents {
			if v.nodeIDs[child] && slices.Contains(g.nodes, parent) {
				out[enforcedOn{child, g.definition}] = true
			}
		}
	}
	return out
}

// sharedServer is the key of the policy every server shares: no source rules.
const sharedServer int64 = 0

// boundOf is the upper bounds of b: the one every server shares, under
// sharedServer, and one for each server that has source rules of its own.
type boundOf struct {
	usage map[int64]Usage
	// policies are the distinct ones, for validation: servers whose policies
	// differ only in their inbounds' numbers are the same size, and assembling
	// and measuring one is not free.
	policies []serverBound
}

type serverBound struct {
	panel  int64
	policy *protocol.DestinationPolicy
}

// bounds measures b on views (serverViews).
func bounds(b *base, views map[int64]nodeView) boundOf {
	out := boundOf{usage: map[int64]Usage{}}
	add := func(panel int64, p *protocol.DestinationPolicy) Usage {
		var u Usage
		if p != nil {
			u = usageOf(p)
		}
		out.usage[panel] = u
		out.policies = append(out.policies, serverBound{panel, p})
		return u
	}
	if views == nil || len(b.sources) == 0 {
		add(sharedServer, b.assemble(nodeView{bound: true}))
		return out
	}
	add(sharedServer, b.assemble(nodeView{bound: true, nodeIDs: map[int64]bool{}}))
	seen := map[string]Usage{}
	for _, panel := range slices.Sorted(maps.Keys(views)) {
		v := views[panel]
		shape := v.sourceShape(b)
		if shape == "" {
			continue
		}
		if u, ok := seen[shape]; ok {
			out.usage[panel] = u
			continue
		}
		seen[shape] = add(panel, b.assemble(v))
	}
	return out
}

// worseThan is the first limit a server passes that it did not already pass, or
// passes by more than it did, under was (nil: nothing was there before).
//
// A SERVER THAT IS ALREADY OVER MUST NOT STOP THE FLEET. A node that loses a
// capability can leave its server's expanded rules over a limit; its node keeps
// the last known good and says so. Refusing every later change for that would
// freeze the policy of every other server, so only what this change adds to a
// limit is refused. The size in bytes of a server that was already over is not
// held against a change either: any unrelated rule grows it, and that node does
// not take the new policy whatever its size. The content every server shares is
// judged on its own (sharedServer), and is allowed no excess at all: it is
// every node's policy.
func worseThan(now, was map[int64]Usage) (int64, *domain.DestPublishError) {
	for _, panel := range slices.Sorted(maps.Keys(now)) {
		before, known := was[panel]
		if !known {
			before = was[sharedServer]
		}
		if panel == sharedServer {
			// Refused whenever it is over, whatever was there before.
			before = Usage{}
		}
		broken := before.over() != nil
		old := before.figures()
		for i, f := range now[panel].figures() {
			if f.used > f.most && f.used > old[i].used && !(broken && f.kind == "bytes") {
				return panel, &domain.DestPublishError{Kind: f.kind, Used: f.used, Limit: f.most}
			}
		}
	}
	return 0, nil
}

// serverName is what a refusal calls a server, "" for the shared content.
func (s *Service) serverName(ctx context.Context, panel int64) string {
	if panel == sharedServer {
		return ""
	}
	if s.panels != nil {
		if p, err := s.panels.GetByID(ctx, panel); err == nil && p.Name != "" {
			return p.Name
		}
	}
	return "#" + strconv.FormatInt(panel, 10)
}

// sourceShape is which source groups a server has, on how many inbounds each and
// in which form; "" when it has none.
func (v nodeView) sourceShape(b *base) string {
	var shape strings.Builder
	for i, g := range b.sources {
		on := 0
		for _, n := range g.nodes {
			if v.nodeIDs[n] {
				on++
			}
		}
		for child, parent := range v.parents {
			if v.nodeIDs[child] && slices.Contains(g.nodes, parent) {
				on++
			}
		}
		if on > 0 {
			shape.WriteString(strconv.Itoa(i) + ":" + strconv.Itoa(on) + ";")
		}
	}
	if shape.Len() == 0 {
		return ""
	}
	return shape.String() + strconv.FormatBool(v.countries)
}

// packedRanges is how many prefixes a packed country table entry holds, counted
// without building them: a country can be hundreds of thousands, and a policy is
// measured several times over one compile.
func packedRanges(packed string) int {
	raw, err := base64.RawStdEncoding.DecodeString(packed)
	if err != nil {
		return 0
	}
	n := 0
	// A four-byte header, then a length byte and that many bits of address.
	for i := 4; i < len(raw); i += 1 + (int(raw[i])+7)/8 {
		n++
	}
	return n
}

// busiest is, figure by figure, the larger of two usages: what the budget shows
// is the server that comes closest to each limit.
func (u Usage) busiest(o Usage) Usage {
	return Usage{
		Rules: max(u.Rules, o.Rules), Domains: max(u.Domains, o.Domains), Regexps: max(u.Regexps, o.Regexps),
		CIDRs: max(u.CIDRs, o.CIDRs), SourceCIDRs: max(u.SourceCIDRs, o.SourceCIDRs),
		Countries: max(u.Countries, o.Countries), CountryRanges: max(u.CountryRanges, o.CountryRanges),
		Subjects: max(u.Subjects, o.Subjects), Inbounds: max(u.Inbounds, o.Inbounds), Bytes: max(u.Bytes, o.Bytes),
	}
}
