package handler

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// TestCoarseNodeStatus pins the user-facing health bucketing. The security
// point: every distinct failure state (panel unreachable vs inbound missing vs
// inbound disabled) must collapse to the same "down" so the user-facing server
// status can't reveal WHERE in the stack a node failed — only that it's up,
// down, or not yet probed.
func TestCoarseNodeStatus(t *testing.T) {
	cases := []struct {
		in   domain.NodeHealthState
		want string
	}{
		{domain.NodeHealthOK, "ok"},
		{domain.NodeHealthPanelUnreachable, "down"},
		{domain.NodeHealthInboundMissing, "down"},
		{domain.NodeHealthInboundDisabled, "down"},
		{domain.NodeHealthUnreachable, "down"},
		{domain.NodeHealthNotProbed, "not_probed"},
		{domain.NodeHealthUnknown, "unknown"},
		{domain.NodeHealthState("some-future-state"), "unknown"},
	}
	for _, tc := range cases {
		if got := coarseNodeStatus(tc.in); got != tc.want {
			t.Fatalf("coarseNodeStatus(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestUserStatusForNode_RelayVisibilityAndSanitization(t *testing.T) {
	checked := time.Date(2026, 7, 16, 12, 0, 0, 0, time.UTC)
	n := &domain.Node{
		DisplayName: "Tokyo", Region: "JP", DesiredPort: 443,
		HealthState: domain.NodeHealthOK, HealthCheckedAt: &checked,
		HideDirect: true,
		Relays: []domain.RelayLine{
			{Name: "Osaka relay", Address: "secret-relay.example", Port: 8443, Enabled: true},
			{Name: "disabled", Address: "disabled.example", Enabled: false},
		},
		RelayHealth: []domain.RelayHealth{{
			Index: 0, Address: "secret-relay.example", Port: 8443,
			State: domain.NodeHealthUnreachable, CheckedAt: &checked,
		}},
	}
	got := userStatusForNode(n)
	if got.ShowDirect {
		t.Fatal("hidden direct endpoint was exposed")
	}
	if len(got.RelayStatuses) != 1 || got.RelayStatuses[0].Status != "down" || got.RelayStatuses[0].Name != "Osaka relay" {
		t.Fatalf("relay statuses = %#v", got.RelayStatuses)
	}
	if strings.Contains(got.RelayStatuses[0].Name, "secret-relay.example") {
		t.Fatal("relay address leaked through user status")
	}
	n.HideDirect = false
	got = userStatusForNode(n)
	if !got.ShowDirect || len(got.RelayStatuses) != 1 {
		t.Fatal("relay status still depended on hiding the direct line")
	}
	n.Relays[0].Enabled = false
	if got := userStatusForNode(n); len(got.RelayStatuses) != 0 {
		t.Fatal("disabled relay exposed cached health")
	}
}

func TestUserStatusCarriesLineFactorsAndResolvesNamePlaceholder(t *testing.T) {
	direct, relay := 1500, 0
	n := &domain.Node{DisplayName: "HK {{ factor }}", Region: "HK", Enabled: true, TrafficFactorMilli: &direct,
		Relays: []domain.RelayLine{{Name: "relay {{ factor }}", Address: "r.example", Port: 1, Enabled: true, TrafficFactorMilli: &relay}}}
	got := userStatusForNode(n)
	if got.TrafficFactorMilli != 1500 || got.Name != "HK ×1.5" || len(got.RelayStatuses) != 1 ||
		got.RelayStatuses[0].Name != "relay ×0" || got.RelayStatuses[0].TrafficFactorMilli != 0 ||
		got.RelayStatuses[0].NodeName != "HK ×0" {
		t.Fatalf("status = %+v", got)
	}
	plain := userStatusForNode(&domain.Node{DisplayName: "JP", Enabled: true})
	if plain.Name != "JP" || plain.TrafficFactorMilli != 1000 {
		t.Fatalf("plain status = %+v", plain)
	}
}

// ADR 0045 §5: a v6 address skipped because the PSP host has no IPv6 egress is
// "not_probed" to a subscriber — never "down" — and neither the address nor the
// probe detail crosses the user boundary.
func TestUserStatusForNode_FamilyStatusesAreCoarseAndSanitized(t *testing.T) {
	checked := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	n := &domain.Node{
		DisplayName: "Tokyo", Region: "JP", Enabled: true, DesiredPort: 443,
		AddressV4: "203.0.113.5", AddressV6: "2001:db8::5",
		FamilyHealth: []domain.AddressFamilyHealth{
			{Family: "v4", Address: "203.0.113.5", Port: 443, State: domain.NodeHealthUnreachable, Detail: "tcp 203.0.113.5:443: refused", CheckedAt: &checked},
			{Family: "v6", Address: "2001:db8::5", Port: 443, State: domain.NodeHealthNotProbed, Detail: "PSP host has no IPv6 egress", CheckedAt: &checked},
		},
	}
	got := userStatusForNode(n)
	if len(got.Families) != 2 || got.Families[0].Family != "v4" || got.Families[0].Status != "down" ||
		got.Families[1].Family != "v6" || got.Families[1].Status != "not_probed" || got.Families[1].CheckedAt == nil {
		t.Fatalf("families = %#v", got.Families)
	}
	raw, _ := json.Marshal(got)
	for _, leak := range []string{"203.0.113.5", "2001:db8", "refused", "egress"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("%q leaked through user status: %s", leak, raw)
		}
	}
	n.HideDirect = true
	n.Relays = []domain.RelayLine{{Name: "r", Address: "r.example", Port: 1, Enabled: true}}
	if got := userStatusForNode(n); len(got.Families) != 0 {
		t.Fatalf("families belong to the direct line and must follow its visibility: %#v", got.Families)
	}
	if got := userStatusForNode(&domain.Node{DisplayName: "x"}); got.Families != nil {
		t.Fatalf("no family entries must stay absent: %#v", got.Families)
	}
}
