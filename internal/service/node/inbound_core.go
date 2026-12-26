package node

import (
	"context"
	"fmt"
	"maps"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/inboundcfg"
)

// SetInboundEngine binds the question "which core is this server's
// configuration compiled for": the desired engine of a Passwall Node server,
// "" for a panel that has none (3X-UI and S-UI judge their own inbounds). Left
// unbound nothing is refused (tests that do not exercise it).
func (s *Service) SetInboundEngine(engine func(ctx context.Context, panelID int64) (domain.NodeCoreEngine, error)) {
	s.inboundEngine = engine
}

func (s *Service) engineOf(ctx context.Context, panelID int64) (domain.NodeCoreEngine, error) {
	if s.inboundEngine == nil {
		return "", nil
	}
	engine, err := s.inboundEngine(ctx, panelID)
	if err != nil {
		return "", fmt.Errorf("read the core of server %d: %w", panelID, err)
	}
	return engine, nil
}

// checkInboundCore refuses an inbound its server's core cannot run. previous
// is the listener as stored, nil for a new one. A tunnel listener's edits also
// come from its line and its landing, so one that was already refused for the
// same reason is not held up by it.
func (s *Service) checkInboundCore(ctx context.Context, previous, next *domain.Node) error {
	engine, err := s.engineOf(ctx, next.PanelID)
	if err != nil || engine == "" {
		return err
	}
	refusal := domain.InboundCoreRefusal(next, engine)
	if refusal == nil {
		return nil
	}
	if previous != nil && previous.IsTunnelChild() {
		if before := domain.InboundCoreRefusal(previous, engine); before != nil && before.Code == refusal.Code && maps.Equal(before.Params, refusal.Params) {
			return nil
		}
	}
	return refusal
}

// fitEntrySniffing drops the sniffing document of a tunnel listener on a
// sing-box server, which takes none; the node sniffs there by its own rules.
func (s *Service) fitEntrySniffing(ctx context.Context, panelID int64, spec *ports.InboundSpec) error {
	engine, err := s.engineOf(ctx, panelID)
	if err == nil && engine == domain.NodeCoreSingBox {
		spec.Sniffing = "{}"
	}
	return err
}

// checkTunnelSync is checkInboundCore for a re-copy of the landing's settings,
// asked before anything of it is shown or stored.
func (s *Service) checkTunnelSync(ctx context.Context, child *domain.Node, spec ports.InboundSpec) error {
	next := *child
	inboundcfg.ApplySpec(&next, spec)
	return s.checkInboundCore(ctx, child, &next)
}
