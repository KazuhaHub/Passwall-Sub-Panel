package render

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/rulematch"
)

// The rules name the address each entry dials: the node's own server for a
// direct entry, the relay's front when the line names one, and the listener of
// a tunnel line otherwise. Domains match exactly; IPs never trigger a lookup.
func TestNodeAddressDirectRules(t *testing.T) {
	node := &domain.Node{ID: 1, ServerAddress: " Node.Example.com. "}
	v6 := &domain.Node{ID: 2, ServerAddress: "[2001:db8::2]"}
	tunnelListener := &domain.Node{ID: 3, ServerAddress: "203.0.113.5"}
	items := []renderItem{
		{isSeparator: true, name: "---"},
		{node: node},
		{node: node, relay: &domain.RelayLine{ID: "r1", Address: "Relay.Example"}},
		{node: node, relay: &domain.RelayLine{ID: "r2"}}, // no front: dials the node itself
		{node: node, relay: &domain.RelayLine{ID: "t1", Mode: domain.RelayModeTunnel, TunnelNode: tunnelListener}},
		{node: v6},
		{node: &domain.Node{ID: 4, ServerAddress: "2001:db8::1"}},
		{node: &domain.Node{ID: 5, ServerAddress: "bad,host"}},
		{node: &domain.Node{ID: 9, ServerAddress: "ctl\x00host.example"}},
		{node: &domain.Node{ID: 10, ServerAddress: "{{proxies}}"}},
		{node: &domain.Node{ID: 11, ServerAddress: "a#b.example"}},
		{node: &domain.Node{ID: 12, ServerAddress: "under_score.example"}},
		// A CDN line dials a shared anycast front (or a public "optimised"
		// domain): sending it DIRECT would take unrelated sites with it.
		{node: node, relay: &domain.RelayLine{ID: "c1", Mode: domain.RelayModeCDN, Address: "104.16.1.1"}},
		{node: &domain.Node{ID: 6, ServerAddress: ""}},
		{node: &domain.Node{ID: 7, ServerAddress: "198.51.100.9"}},
		{node: &domain.Node{ID: 8, ServerAddress: "198.51.100.9"}},
	}
	want := []string{
		"- DOMAIN,node.example.com,DIRECT",
		"- DOMAIN,relay.example,DIRECT",
		"- DOMAIN,under_score.example,DIRECT",
		"- IP-CIDR,198.51.100.9/32,DIRECT,no-resolve",
		"- IP-CIDR,203.0.113.5/32,DIRECT,no-resolve",
		"- IP-CIDR6,2001:db8::1/128,DIRECT,no-resolve",
		"- IP-CIDR6,2001:db8::2/128,DIRECT,no-resolve",
	}
	if got := nodeAddressDirectRules(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("rules =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := nodeAddressDirectRules(nil); len(got) != 0 {
		t.Fatalf("no items: %q", got)
	}
}

func mihomoRules(t *testing.T, out *Output) []string {
	t.Helper()
	var doc struct {
		Rules []string `yaml:"rules"`
	}
	if err := yaml.Unmarshal(out.Body, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Rules
}

// With the option on, the user's node addresses go DIRECT ahead of every other
// rule, personal rules included, in both formats; with it off nothing is added.
func TestRenderPrependsNodeAddressRules(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		rs := ruleSet("common", "- MATCH,G", direct("G"))
		rs.DirectNodeAddresses = enabled
		s, u := explainFixture(t, rs)
		u.PersonalRules = "- DOMAIN,p.example,DIRECT"

		out, err := s.RenderForUser(context.Background(), u, domain.ClientMihomo)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"DOMAIN,p.example,DIRECT", "MATCH,G"}
		if enabled {
			want = append([]string{"DOMAIN,node.example.com,DIRECT", "DOMAIN,relay.example,DIRECT"}, want...)
		}
		if got := mihomoRules(t, out); !reflect.DeepEqual(got, want) {
			t.Fatalf("enabled=%v mihomo rules = %q, want %q", enabled, got, want)
		}

		out, err = s.RenderForUser(context.Background(), u, domain.ClientSingBox)
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			Route struct {
				Rules []map[string]any `json:"rules"`
			} `json:"route"`
		}
		if err := json.Unmarshal(out.Body, &cfg); err != nil {
			t.Fatal(err)
		}
		nodeAt, personalAt := -1, -1
		for i, r := range cfg.Route.Rules {
			raw, _ := json.Marshal(r["domain"])
			switch {
			case strings.Contains(string(raw), "node.example.com"):
				nodeAt = i
				if r["outbound"] != "direct" && r["action"] != "direct" {
					t.Fatalf("sing-box node rule does not go direct: %v", r)
				}
			case strings.Contains(string(raw), "p.example"):
				personalAt = i
			}
		}
		if personalAt < 0 {
			t.Fatalf("sing-box personal rule missing: %v", cfg.Route.Rules)
		}
		if enabled != (nodeAt >= 0 && nodeAt < personalAt) {
			t.Fatalf("enabled=%v sing-box node rule at %d, personal at %d", enabled, nodeAt, personalAt)
		}
	}
}

// The explanation names the generated rules as their own source and walks the
// same rules as the real subscription.
func TestExplainNodeAddressRules(t *testing.T) {
	rs := ruleSet("common", "- MATCH,G", direct("G"))
	rs.DirectNodeAddresses = true
	s, u := explainFixture(t, rs)
	u.PersonalRules = "- DOMAIN,p.example,DIRECT"

	got := explain(t, s, ExplainRequest{UserID: u.ID, Probe: rulematch.ProbeInput{Host: "node.example.com", Port: 443}})
	if r := got.Result; r.State != ExplainMatched || r.Source != "node_addresses" || r.Target != "DIRECT" {
		t.Fatalf("%+v", r)
	}
	got = explain(t, s, ExplainRequest{UserID: u.ID, Probe: rulematch.ProbeInput{Host: "p.example", Port: 443}})
	if r := got.Result; r.Source != "personal" || r.Line != 1 {
		t.Fatalf("personal rule after the generated ones: %+v", r)
	}
	real, err := s.RenderForUser(context.Background(), u, domain.ClientMihomo)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(mihomoRules(t, real)); got.TotalRules != n {
		t.Fatalf("explain walked %d rules, the subscription has %d", got.TotalRules, n)
	}
}
