package destpolicy

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/KazuhaHub/passwall-protocol/protocol"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/destlist"
)

// base is the snapshot expanded into rules, before it is specialised for one
// node. It is the heavy half of a compile (geosite entries, country ranges)
// and depends on nothing but the published generation, so it is built once per
// generation and shared by every node.
type base struct {
	generation int64
	geoip      string
	geosite    string

	// allow and block are in emission order (priority, then policy id). watch
	// holds the report-only block policies: they compile to observe rules in
	// the last phase, behind everything enforced, so they can never change a
	// verdict.
	allow, block, watch []baseRule
	// sources are the source-deny groups, by the lowest node id of each group.
	// Enforced and report-only groups are kept apart (see baseSource.report).
	sources []baseSource
	exempt  []int64
	// groups are the allowlist groups in force, by group id.
	groups []baseGroup
	// countries is each country the source rules name, packed for the wire
	// (DestinationPolicy.Countries). A node's policy carries the ones its own
	// rules use (withCountries).
	countries map[string]string

	// policies and sourceNotes are what the status page says about each
	// definition: which part could not be compiled and why.
	policies    map[int64]*PolicyNote
	sourceNotes map[int64]string
	// geoipUnavailable: some country could not be expanded for want of a
	// database. A rule that needs it is skipped, never treated as compiled.
	geoipUnavailable bool
}

// PolicyNote says how a policy compiled.
type PolicyNote struct {
	// State is "ok", "lists_not_ready" (some list part was skipped) or "empty"
	// (nothing was left to emit, so the policy is not in the document).
	State string `json:"state"`
	// NotReady / Empty are the ids of the lists that were skipped.
	NotReady []int64 `json:"not_ready_lists,omitempty"`
	Empty    []int64 `json:"empty_lists,omitempty"`
	// GeoIPUnavailable: a list part was skipped because a country in it needs
	// the GeoIP database and there is none.
	GeoIPUnavailable bool `json:"geoip_unavailable,omitempty"`
}

type baseRule struct {
	policyID int64
	// id is the rule id: p<policy> or p<policy>x1 / x2 when the policy split.
	id        string
	action    protocol.RuleAction
	report    bool
	scope     domain.DestScope
	groups    []int64
	panels    []int64
	domains   []string
	cidrs     []string
	ports     string
	network   string
	protocols []string
	private   bool
}

// baseGroup is one allowlist group: what its members may reach (x1 the lists,
// x2 the base and extra lists) and whether the rest is recorded (report) or
// refused (on).
type baseGroup struct {
	id     int64
	report bool
	x1, x2 groupAllow
}

type groupAllow struct {
	domains, cidrs []string
}

func (a groupAllow) empty() bool { return len(a.domains)+len(a.cidrs) == 0 }

type baseSource struct {
	nodes []int64
	// cidrs are the ranges refused: what a deny rule names, or everything an
	// allow-only rule does not.
	cidrs []string
	mode  domain.DestSourceMode
	// The same rule by name, for a node that takes the country table
	// (protocol.CapabilitySourceCountries): the countries that have ranges and
	// the rule's own ranges, negated when not is true (allow-only). Nothing is
	// complemented and nothing rounded, so membership is exact. compact is
	// false when a country cannot be packed; such a rule goes out expanded to
	// every node.
	codes, plain []string
	not, compact bool
	// report: the group is report-only (an s* observe rule in the last phase).
	// Two inbounds with the same countries share one rule only when they are in
	// the same state, or one of the two states would be a lie.
	report bool
	// key is "deny|CN,US|1.2.3.0/24|": the rule's own mode, definition and state,
	// what makes two inbounds share one rule.
	key string
	// definition is the rule's mode, countries and ranges as written, whatever
	// they expand to today: what makes it the same rule in two generations.
	definition string
}

// listRefs are the expansions of the lists of one policy.
func (s *Service) buildBase(ctx context.Context, doc *snapshotDoc) (*base, error) {
	b := &base{
		generation: doc.Generation, geoip: doc.GeoIP, geosite: doc.Geosite,
		exempt: slices.Clone(doc.Exempt), policies: map[int64]*PolicyNote{}, sourceNotes: map[int64]string{},
		countries: map[string]string{},
	}
	lists := make(map[int64]*snapList, len(doc.Lists))
	for i := range doc.Lists {
		lists[doc.Lists[i].ID] = &doc.Lists[i]
	}
	for _, p := range doc.Policy {
		note := &PolicyNote{State: "ok"}
		b.policies[p.ID] = note
		var domains, cidrs []string
		for _, id := range p.Lists {
			l := lists[id]
			if l == nil || !l.Ready || l.Side != string(domain.DestSideDest) {
				note.NotReady = append(note.NotReady, id)
				continue
			}
			exp, err := s.lists.Expand(ctx, &domain.DestList{ID: l.ID, Name: l.Name, Entries: []byte(l.Entries)})
			switch {
			case err == nil:
			case errors.Is(err, destlist.ErrGeoIPUnavailable):
				note.GeoIPUnavailable, b.geoipUnavailable = true, true
				note.NotReady = append(note.NotReady, id)
				continue
			case errors.Is(err, destlist.ErrGeositeUnavailable):
				note.NotReady = append(note.NotReady, id)
				continue
			default:
				return nil, fmt.Errorf("destpolicy: expand list %d: %w", id, err)
			}
			if len(exp.Domains)+len(exp.CIDRs) == 0 {
				note.Empty = append(note.Empty, id)
				continue
			}
			domains = append(domains, exp.Domains...)
			cidrs = append(cidrs, exp.CIDRs...)
		}
		cidrs = append(cidrs, p.Inline.CIDRs...)
		domains = sortedUnique(domains)
		cidrs = mergeCIDRStrings(cidrs)

		// A part of the match the lists were supposed to supply and did not is
		// SKIPPED, and the narrowing fields (ports, network) are not left to
		// stand in for it: a block rule on "this list, port 25" whose list is
		// not ready would otherwise become "port 25 for everyone", a rule
		// nobody wrote. The ports-and-network-only rule exists only for a
		// policy that has no address side at all (the SMTP group).
		addrIntent := len(p.Lists) > 0 || len(p.Inline.CIDRs) > 0 || p.Inline.Private
		hasAddr := len(domains) > 0 || len(cidrs) > 0 || p.Inline.Private
		hasProto := len(p.Inline.Protocols) > 0

		var parts []baseRule
		mk := func() baseRule {
			r := baseRule{
				policyID: p.ID, action: protocol.RuleAction(p.Action), scope: domain.DestScope(p.Scope),
				groups: p.Groups, panels: p.Panels, ports: p.Inline.Ports, network: p.Inline.Network,
			}
			if p.State == string(domain.DestStateReport) {
				// Report-only: the same match, but it only records.
				r.action, r.report = protocol.RuleObserve, true
			}
			return r
		}
		switch {
		case addrIntent:
			if hasAddr {
				r := mk()
				r.domains, r.cidrs, r.private = domains, cidrs, p.Inline.Private
				parts = append(parts, r)
			}
			if hasProto {
				r := mk()
				r.protocols = slices.Clone(p.Inline.Protocols)
				parts = append(parts, r)
			}
		case hasProto:
			r := mk()
			r.protocols = slices.Clone(p.Inline.Protocols)
			parts = append(parts, r)
		case p.Inline.Ports != "" || p.Inline.Network != "":
			parts = append(parts, mk())
		}
		if len(parts) == 0 {
			note.State = "empty"
			continue
		}
		if len(note.NotReady) > 0 || len(note.Empty) > 0 {
			note.State = "lists_not_ready"
		}
		for i := range parts {
			parts[i].id = "p" + strconv.FormatInt(p.ID, 10)
			if len(parts) > 1 {
				parts[i].id += "x" + strconv.Itoa(i+1)
			}
			switch {
			case parts[i].report:
				b.watch = append(b.watch, parts[i])
			case p.Action == string(domain.DestActionAllow):
				b.allow = append(b.allow, parts[i])
			default:
				b.block = append(b.block, parts[i])
			}
		}
	}

	for _, g := range doc.Groups {
		bg := baseGroup{id: g.ID, report: g.State == string(domain.DestStateReport)}
		var err error
		if bg.x1, err = s.groupAllowOf(ctx, b, lists, g.Lists); err != nil {
			return nil, err
		}
		var own []int64
		for _, id := range []int64{g.Base, g.Extra} {
			if id != 0 {
				own = append(own, id)
			}
		}
		if bg.x2, err = s.groupAllowOf(ctx, b, lists, own); err != nil {
			return nil, err
		}
		b.groups = append(b.groups, bg)
	}
	slices.SortFunc(b.groups, func(x, y baseGroup) int { return int(x.id - y.id) })

	groups := map[string]*baseSource{}
	// Inbounds usually share a definition, and working out what one refuses is
	// the expensive part.
	expanded := map[string]sourceSet{}
	for _, src := range doc.Sources {
		mode := domain.DestSourceMode(src.Mode).OrDeny()
		definition := string(mode) + "|" + strings.Join(src.Countries, ",") + "|" + strings.Join(src.CIDRs, ",")
		x, done := expanded[definition]
		if !done {
			var err error
			if x, err = s.deniedSources(ctx, mode, src.Countries, src.CIDRs); err != nil {
				return nil, fmt.Errorf("destpolicy: expand source countries of node %d: %w", src.Node, err)
			}
			expanded[definition] = x
		}
		cidrs, note := x.denied, x.note
		if note != "" {
			b.sourceNotes[src.Node] = note
			b.geoipUnavailable = b.geoipUnavailable || note == noteGeoIPUnavailable
		}
		if len(cidrs) == 0 {
			continue
		}
		report := src.State == string(domain.DestStateReport)
		key := definition + "|" + src.State
		g := groups[key]
		if g == nil {
			g = &baseSource{
				key: key, definition: definition, cidrs: cidrs, mode: mode, report: report,
				plain: mergeCIDRStrings(src.CIDRs), not: mode == domain.DestSourceAllow,
				compact: len(src.Countries) == 0 || x.tables != nil,
			}
			for code, packed := range x.tables {
				g.codes = append(g.codes, code)
				b.countries[code] = packed
			}
			slices.Sort(g.codes)
			groups[key] = g
		}
		g.nodes = append(g.nodes, src.Node)
	}
	for _, g := range groups {
		slices.Sort(g.nodes)
		b.sources = append(b.sources, *g)
	}
	slices.SortFunc(b.sources, func(x, y baseSource) int { return int(x.nodes[0] - y.nodes[0]) })
	return b, nil
}

// Why a source rule is not enforced, wholly or in part (Info.SourceNotes).
const (
	noteGeoIPUnavailable = "geoip_unavailable"
	noteEmpty            = "empty"
	noteAllowsAll        = "allows_all"
)

// sourceSet is what one source rule's definition comes to.
type sourceSet struct {
	// denied are the ranges the rule refuses, in the wire's order; empty when
	// it is not enforced at all.
	denied []string
	// tables are the named countries that have ranges, each packed for the
	// wire; nil when no country is named or one of them cannot be packed.
	tables map[string]string
	// note says when part or all of the rule could not be made into ranges.
	note string
}

// deniedSources is the ranges a source rule refuses and the countries it names,
// with a note when part or all of the rule could not be made into any.
//
// A deny rule refuses what it names, less the countries that cannot be expanded.
// An allow-only rule refuses the complement of what it names, and only of the
// WHOLE of it: leaving out a country that cannot be expanded would refuse the
// sources the rule exists to let in. So with no GeoIP database, or a selection
// that comes to no address, the rule refuses nothing and the note says so.
//
// Whether a rule is enforced is decided here, on the expanded ranges, for both
// forms it can be sent in.
func (s *Service) deniedSources(ctx context.Context, mode domain.DestSourceMode, countries, cidrs []string) (sourceSet, error) {
	var out sourceSet
	var expanded []string
	if len(countries) > 0 {
		var err error
		expanded, out.tables, err = s.countries.Tables(ctx, countries)
		switch {
		case errors.Is(err, destlist.ErrGeoIPUnavailable):
			out.note = noteGeoIPUnavailable
		case err != nil:
			return sourceSet{}, err
		}
	}
	if mode != domain.DestSourceAllow {
		out.denied = mergeCIDRStrings(append(expanded, cidrs...))
		if len(out.denied) == 0 && out.note == "" {
			out.note = noteEmpty
		}
		return out, nil
	}
	if out.note != "" {
		return out, nil
	}
	if len(countries) > 0 && len(expanded) == 0 {
		out.note = noteEmpty
		return out, nil
	}
	ranges := destlist.DenyAllBut(parsePrefixes(expanded), parsePrefixes(cidrs))
	switch {
	case len(ranges) == 0:
		out.note = noteAllowsAll
	case len(ranges) == 2 && ranges[0].Bits() == 0 && ranges[1].Bits() == 0:
		// Every address of both families: nobody could connect.
		out.note = noteEmpty
	default:
		out.denied = prefixStrings(ranges)
	}
	return out, nil
}

// groupAllowOf is the union of the entries of the given lists that are ready. A
// list that is not (missing, not fetched, a category or database that is not
// there) contributes nothing: it is not guessed at.
func (s *Service) groupAllowOf(ctx context.Context, b *base, lists map[int64]*snapList, ids []int64) (groupAllow, error) {
	var domains, cidrs []string
	for _, id := range ids {
		l := lists[id]
		if l == nil || !l.Ready || l.Side != string(domain.DestSideDest) {
			continue
		}
		exp, err := s.lists.Expand(ctx, &domain.DestList{ID: l.ID, Name: l.Name, Entries: []byte(l.Entries)})
		switch {
		case err == nil:
		case errors.Is(err, destlist.ErrGeoIPUnavailable):
			b.geoipUnavailable = true
			continue
		case errors.Is(err, destlist.ErrGeositeUnavailable):
			continue
		default:
			return groupAllow{}, fmt.Errorf("destpolicy: expand list %d: %w", id, err)
		}
		domains = append(domains, exp.Domains...)
		cidrs = append(cidrs, exp.CIDRs...)
	}
	return groupAllow{domains: sortedUnique(domains), cidrs: mergeCIDRStrings(cidrs)}, nil
}

func sortedUnique(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

// mergeCIDRStrings merges overlapping and adjacent prefixes into the smallest
// canonical set and returns it in the wire's bytewise string order. A string
// that does not parse as a prefix is dropped: the stores only hold canonical
// ones, so it cannot occur, and the validation before publishing would catch
// it if it did.
func mergeCIDRStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	return prefixStrings(destlist.MergePrefixes(parsePrefixes(in)))
}

func parsePrefixes(in []string) []netip.Prefix {
	ps := make([]netip.Prefix, 0, len(in))
	for _, c := range in {
		if p, err := netip.ParsePrefix(c); err == nil {
			ps = append(ps, p)
		}
	}
	return ps
}

// prefixStrings writes prefixes in the wire's bytewise string order.
func prefixStrings(ps []netip.Prefix) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.String())
	}
	slices.Sort(out)
	return out
}
