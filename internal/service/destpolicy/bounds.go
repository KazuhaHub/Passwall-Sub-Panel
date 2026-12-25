package destpolicy

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/KazuhaHub/passwall-protocol/protocol"
)

// boundPolicies are the upper bounds the limits are judged on, one for each
// server that differs in what it can be sent.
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
// per-node limit.
func (s *Service) boundPolicies(ctx context.Context, b *base) ([]*protocol.DestinationPolicy, error) {
	if len(b.sources) == 0 || s.nodes == nil || s.reports == nil {
		return []*protocol.DestinationPolicy{b.assemble(nodeView{bound: true})}, nil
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
	for _, n := range nodes {
		v, ok := views[n.PanelID]
		if !ok {
			v = nodeView{bound: true, countries: capable[n.PanelID], nodeIDs: map[int64]bool{}, parents: map[int64]int64{}}
			views[n.PanelID] = v
		}
		v.nodeIDs[n.ID] = true
		if n.IsTunnelChild() {
			v.parents[n.ID] = n.ParentNodeID
		}
	}
	// The bound with no source rules stands for every server that has none.
	out := []*protocol.DestinationPolicy{b.assemble(nodeView{bound: true, nodeIDs: map[int64]bool{}})}
	// Servers whose policies differ only in their inbounds' numbers are the
	// same size, and assembling and measuring one is not free.
	seen := map[string]bool{}
	for _, panel := range slices.Sorted(maps.Keys(views)) {
		v := views[panel]
		shape := v.sourceShape(b)
		if shape == "" || seen[shape] {
			continue
		}
		seen[shape] = true
		out = append(out, b.assemble(v))
	}
	return out, nil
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
