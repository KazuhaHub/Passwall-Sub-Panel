package render

import (
	"sort"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// renderItem is one entry in the rendered proxy sequence: either a real
// node (node != nil) or a separator placeholder (isSeparator == true).
type renderItem struct {
	isSeparator bool
	name        string
	node        *domain.Node
	// relay, when non-nil, marks this item as a transit variant of node: the
	// emit dispatchers dial the relay's endpoint (and apply its optional SNI /
	// Host override) instead of the node's own ServerAddress. nil = direct.
	// Populated by expandRelays.
	relay *domain.RelayLine
	// family, on a direct entry (relay == nil), is the IP family this entry
	// dials: "" the original ServerAddress, domain.FamilyV4 / FamilyV6 the
	// node's address for that family (ADR 0045). It is a spelling of the
	// direct line, not a line: lineID() stays "direct", so credentials,
	// proxy-group membership and visibility treat a variant as the direct
	// line. Populated by expandAddressFamilies.
	family string
	// familySuffix is the " IPv4" / " IPv6" that expandAddressFamilies
	// appended to name when it published both families of one node, so the
	// name catalog can still answer to the node's plain name. Empty otherwise.
	familySuffix string
	// slot is where the entry sits on the shared sort scale, for the line
	// placement rule (domain.PlaceFloatingLines). Set by applyLayout for nodes
	// and standalone separators and by expandRelays for lines; positional group
	// separators stay keyless on purpose.
	slot domain.LineSlot
}

// region and tags are the entry's effective subscription labels: a relay
// line uses its own values (ADR 0040), the direct entry uses
// the node's. Rendering must read labels only through these two methods;
// authorization and ordering keep reading the node.
func (it renderItem) region() string {
	switch {
	case it.node == nil || it.isSeparator:
		return ""
	case it.relay != nil:
		return it.relay.Region
	}
	return it.node.Region
}

func (it renderItem) tags() []string {
	switch {
	case it.node == nil || it.isSeparator:
		return nil
	case it.relay != nil:
		return it.relay.Tags
	}
	return it.node.Tags
}

// listener is the node whose inbound this entry dials and whose server holds
// the client: the node itself, or for a tunnel-mode relay line the hidden
// listener on the entry server (the landing's own listener is not involved).
// Names, labels, factors and group references stay with it.node.
func (it renderItem) listener() *domain.Node {
	if it.relay != nil && it.relay.Tunnel() && it.relay.TunnelNode != nil {
		return it.relay.TunnelNode
	}
	return it.node
}

func (it renderItem) lineID() string {
	if it.relay != nil {
		return it.relay.ID
	}
	return domain.DirectLineID
}

// variantID is the line's identity plus its family spelling: what must be
// unique per rendered entry (name tokens, legacy name suffixes), where lineID
// deliberately is not, because both family entries are the same line. Only an
// entry published next to its sibling (familySuffix set, the `both`
// preference) carries the spelling: under v4 or v6 the entry is still the
// node's one direct entry, and every reference written against it
// ("Tokyo [12:direct]", "Tokyo [直连:12]") must keep resolving.
func (it renderItem) variantID() string {
	if it.familySuffix != "" {
		return it.lineID() + "@" + it.family
	}
	return it.lineID()
}

// applyLayout returns the ordered list of items to emit, applying:
//  1. Explicit sort weights from layout.Sort.
//  2. Fallback sort strategy from layout.DefaultSortStrategy for un-weighted
//     nodes (defaults to "by_region_then_id").
//  3. Standalone separators (from the nodes_separator table, filtered by
//     SeparatorEntry.VisibleInGroup), inserted into the node sequence by
//     their SortOrder — the same int space nodes use so admins can
//     interleave a divider between two specific nodes.
//  4. Per-group layout.Separators[] positional inserts (the legacy
//     group-config divider; still supported as it serves a different use
//     case — "always between position N and N+1" rather than
//     "between regions tagged X and Y").
//
// Out-of-range positional separators clamp to either end rather than
// failing the render.
func applyLayout(nodes []*domain.Node, separators []*domain.SeparatorEntry, layout domain.Layout) []renderItem {
	sorted := sortNodes(nodes, layout.Sort, layout.DefaultSortStrategy)

	items := make([]renderItem, 0, len(sorted)+len(separators)+len(layout.Separators))

	// Merge nodes + separators by their shared SortOrder space. Stable
	// sort so equal SortOrder values preserve "separator above node"
	// (separator preferred as anchor) for predictable layouts.
	type pre struct {
		sortOrder   int
		isSeparator bool
		name        string
		node        *domain.Node
	}
	pres := make([]pre, 0, len(sorted)+len(separators))
	for _, n := range sorted {
		pres = append(pres, pre{sortOrder: n.SortOrder, name: n.DisplayName, node: n})
	}
	for _, s := range separators {
		pres = append(pres, pre{sortOrder: s.SortOrder, isSeparator: true, name: s.DisplayName})
	}
	sort.SliceStable(pres, func(i, j int) bool {
		if pres[i].sortOrder != pres[j].sortOrder {
			return pres[i].sortOrder < pres[j].sortOrder
		}
		// On tie: separator first (so it sits above the node group it
		// labels). Matches admin's mental model of "----- TW -----"
		// followed by TW nodes.
		if pres[i].isSeparator != pres[j].isSeparator {
			return pres[i].isSeparator
		}
		return false
	})
	for _, p := range pres {
		items = append(items, renderItem{isSeparator: p.isSeparator, name: p.name, node: p.node,
			slot: domain.LineSlot{Key: p.sortOrder, Keyed: true}})
	}

	// Insert positional separators highest-position-first so earlier
	// inserts don't shift the indices of later ones.
	seps := append([]domain.Separator(nil), layout.Separators...)
	sort.Slice(seps, func(i, j int) bool {
		return seps[i].Position > seps[j].Position
	})
	for _, sep := range seps {
		pos := sep.Position
		if pos < 0 {
			pos = 0
		}
		if pos > len(items) {
			pos = len(items)
		}
		items = append(items[:pos],
			append([]renderItem{{isSeparator: true, name: sep.Name}}, items[pos:]...)...)
	}
	return items
}

func sortNodes(nodes []*domain.Node, entries []domain.SortEntry, strategy string) []*domain.Node {
	weights := make(map[int64]int, len(entries))
	for _, e := range entries {
		weights[e.NodeID] = e.Weight
	}
	sorted := append([]*domain.Node(nil), nodes...)
	sort.SliceStable(sorted, func(i, j int) bool {
		wi, oki := weights[sorted[i].ID]
		wj, okj := weights[sorted[j].ID]
		switch {
		case oki && okj:
			return wi < wj
		case oki:
			return true
		case okj:
			return false
		}
		return fallbackLess(sorted[i], sorted[j], strategy)
	})
	return sorted
}

func fallbackLess(a, b *domain.Node, strategy string) bool {
	if strategy == "by_region_then_id" || strategy == "" {
		if a.Region != b.Region {
			return a.Region < b.Region
		}
	}
	if a.SortOrder != b.SortOrder {
		return a.SortOrder < b.SortOrder
	}
	return a.ID < b.ID
}
