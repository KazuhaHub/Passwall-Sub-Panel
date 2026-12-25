package handler

import (
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// The health snapshot of a tunnel line carries its listener's port. Both pages
// that show it must look for that port, and must not show a snapshot taken on
// the landing's.
func TestTunnelLineHealthMatchesItsListenerPort(t *testing.T) {
	listener := &domain.Node{ID: 2, ParentNodeID: 1, ParentLineID: "l1", DesiredPort: 18443}
	tunnel := domain.RelayLine{ID: "l1", Address: "entry.example", Enabled: true,
		Mode: domain.RelayModeTunnel, EntryPanelID: 20, TunnelNodeID: 2, TunnelNode: listener}
	missing := tunnel
	missing.TunnelNode = nil
	direct := domain.RelayLine{ID: "l1", Address: "entry.example", Enabled: true}

	cases := []struct {
		name       string
		line       domain.RelayLine
		healthPort int
		state      domain.NodeHealthState
		wantAdmin  string
		wantUser   string
	}{
		{"listener port", tunnel, 18443, domain.NodeHealthOK, "ok", "ok"},
		{"stale landing port", tunnel, 443, domain.NodeHealthOK, "unknown", "unknown"},
		{"listener missing", missing, 0, domain.NodeHealthUnreachable, "unreachable", "down"},
		{"direct relay on the landing port", direct, 443, domain.NodeHealthOK, "ok", "ok"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := &domain.Node{ID: 1, DesiredPort: 443, Relays: []domain.RelayLine{tc.line},
				RelayHealth: []domain.RelayHealth{{Index: 0, Address: "entry.example", Port: tc.healthPort, State: tc.state}}}
			if got := relayHealthOf(n, tc.line).State; got != tc.wantAdmin {
				t.Errorf("admin state = %q, want %q", got, tc.wantAdmin)
			}
			if got := relayStatusForNode(n, 0).Status; got != tc.wantUser {
				t.Errorf("user status = %q, want %q", got, tc.wantUser)
			}
		})
	}
}
