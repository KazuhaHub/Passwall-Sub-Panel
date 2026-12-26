package destpolicy

import (
	"context"
	"fmt"
	"slices"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// SourceReach is where an inbound's source rule does not judge the user's own
// address, by the name of the inbound it happens on: the inbound itself, or a
// tunnel listener that takes its rule.
type SourceReach struct {
	// Spoofable: the core takes the source from something the client sends
	// (domain.ListenerGuardable), so a client can name any address.
	Spoofable []string `json:"spoofable,omitempty"`
	// CDN: a line reaches it through a CDN, so the source is the CDN's address,
	// or whatever it reports.
	CDN []string `json:"cdn,omitempty"`
}

// SourceReach is SourceReach of every inbound that has one, by node id, whether
// or not it has a rule yet. It warns and refuses nothing. Empty without the
// fleet's inbounds and reports (Deps).
func (s *Service) SourceReach(ctx context.Context) (map[int64]SourceReach, error) {
	found, err := s.reaches(ctx)
	if err != nil {
		return nil, err
	}
	out := map[int64]SourceReach{}
	for _, f := range found {
		out[f.owner] = f.addTo(out[f.owner])
	}
	return out, nil
}

// reachByServer is the same for the rules in force, by the server each inbound
// is on: what a node's status says.
func (s *Service) reachByServer(ctx context.Context) (map[int64]SourceReach, error) {
	st, err := s.state.Get(ctx)
	if err != nil {
		return nil, err
	}
	out := map[int64]SourceReach{}
	if st.PublishedGeneration == 0 {
		return out, nil
	}
	cb, err := s.baseFor(ctx, st.PublishedGeneration)
	if err != nil {
		return nil, err
	}
	found, err := s.reaches(ctx)
	if err != nil {
		return nil, err
	}
	for _, f := range found {
		if slices.ContainsFunc(cb.base.sources, func(g baseSource) bool { return slices.Contains(g.nodes, f.owner) }) {
			out[f.panel] = f.addTo(out[f.panel])
		}
	}
	return out, nil
}

// reached is one inbound a source rule would not judge the user's address on.
// owner is the node whose rule it takes: itself, or a listener's landing.
type reached struct {
	owner, panel   int64
	name           string
	spoofable, cdn bool
}

func (f reached) addTo(r SourceReach) SourceReach {
	if f.spoofable {
		r.Spoofable = append(r.Spoofable, f.name)
	}
	if f.cdn {
		r.CDN = append(r.CDN, f.name)
	}
	return r
}

func (s *Service) reaches(ctx context.Context) ([]reached, error) {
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
	engines := map[int64][]domain.NodeCoreEngine{}
	for _, a := range agents {
		engines[a.PanelID] = a.GuardEngines()
	}
	var out []reached
	for _, n := range nodes {
		// A server without an agent is not a native node: it enforces no rule.
		on, native := engines[n.PanelID]
		if !native || n.IsSeparator() {
			continue
		}
		f := reached{owner: n.ID, panel: n.PanelID, name: n.DisplayName,
			spoofable: !domain.ListenerGuardable(n, on),
			cdn:       slices.ContainsFunc(n.Relays, func(l domain.RelayLine) bool { return l.Enabled && l.CDN() })}
		if n.IsTunnelChild() {
			f.owner = n.ParentNodeID
		}
		if f.spoofable || f.cdn {
			out = append(out, f)
		}
	}
	return out, nil
}
