package destpolicy

import (
	"slices"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// A source rule judges the address the core takes as the source. Where the
// client chooses that address, or a CDN stands in front, the rule does not
// judge the user, and the panel says so for the inbound and for the tunnel
// listeners that take its rule.
func TestSourceReach(t *testing.T) {
	h := newHarness(t)
	plain := node(1, goodSniffing)
	ws := node(2, goodSniffing)
	ws.StreamSettings = `{"network":"ws"}`
	trusting := node(3, goodSniffing)
	trusting.PanelID, trusting.StreamSettings = 10, `{"sockopt":{"trustedXForwardedFor":["X-Forwarded-For"]}}`
	fronted := node(4, goodSniffing)
	fronted.Relays = []domain.RelayLine{{ID: "c1", Mode: domain.RelayModeCDN, Enabled: true, Name: "cdn"}}
	child := node(20, goodSniffing)
	child.PanelID, child.ParentNodeID, child.DisplayName, child.StreamSettings = 9, 1, "plain via singbox", `{"network":"grpc"}`
	h.svc.nodes = serverList{plain, ws, trusting, fronted, child}
	h.svc.reports = agentList{
		{PanelID: 9, DesiredCoreEngine: domain.NodeCoreSingBox},
		{PanelID: 10, DesiredCoreEngine: domain.NodeCoreXray},
	}
	for _, p := range []*domain.Node{plain, ws, fronted} {
		p.PanelID = 9
	}
	reach, err := h.svc.SourceReach(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]SourceReach{
		1: {Spoofable: []string{"plain via singbox"}},
		2: {Spoofable: []string{ws.DisplayName}},
		3: {Spoofable: []string{trusting.DisplayName}},
		4: {CDN: []string{fronted.DisplayName}},
	} {
		got := reach[id]
		if !slices.Equal(got.Spoofable, want.Spoofable) || !slices.Equal(got.CDN, want.CDN) {
			t.Errorf("node %d = %+v, want %+v", id, got, want)
		}
	}
	if _, ok := reach[20]; ok {
		t.Error("a listener has no rule of its own")
	}
}

// The status says it for the server the inbound is on, and only for a rule in
// force.
func TestSourceReach_ByServer(t *testing.T) {
	h := newHarness(t)
	h.sourceRule(domain.DestSourceRule{NodeID: 1, CIDRs: []string{"203.0.113.0/24"}})
	h.publishNow()
	ws := node(2, goodSniffing)
	ws.PanelID, ws.StreamSettings = 9, `{"network":"ws"}`
	ruled := node(1, goodSniffing)
	ruled.PanelID = 9
	child := node(20, goodSniffing)
	child.PanelID, child.ParentNodeID, child.DisplayName, child.StreamSettings = 10, 1, "listener", `{"network":"ws"}`
	h.svc.nodes = serverList{ruled, ws, child}
	h.svc.reports = agentList{{PanelID: 9, DesiredCoreEngine: domain.NodeCoreSingBox}, {PanelID: 10, DesiredCoreEngine: domain.NodeCoreSingBox}}
	got, err := h.svc.reachByServer(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !slices.Equal(got[10].Spoofable, []string{"listener"}) {
		t.Fatalf("by server = %+v, want only the listener's, on its own server", got)
	}
}
