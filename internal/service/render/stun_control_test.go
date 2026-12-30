package render

import (
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// seedSTUNRules are the shipped rules that send WebRTC STUN/TURN to their own
// 📡 STUN控制 selector (default 🚀 节点选择) while every other non-local UDP
// packet keeps 🎮 UDP控制's location-neutral DIRECT default. One port or range
// per rule: sing-box cannot express Mihomo's "a/b" port lists.
var seedSTUNRules = []string{
	"AND,((NETWORK,UDP),(DST-PORT,3478)),📡 STUN控制",
	"AND,((NETWORK,UDP),(DST-PORT,5349)),📡 STUN控制",
	"AND,((NETWORK,UDP),(DST-PORT,19302-19309)),📡 STUN控制",
}

func TestSeedRulesSendSTUNThroughTheNodeBeforeGeneralUDP(t *testing.T) {
	rules := readTemplateContent(t, "../../seed/files/rulesets/default-rules.yaml")
	private := strings.Index(rules, "IP-CIDR6,fd00::/8,🎯 全球直连")
	udp := strings.Index(rules, "NETWORK,udp,🎮 UDP控制")
	for _, rule := range seedSTUNRules {
		at := strings.Index(rules, "- "+rule+"\n")
		if at < 0 || at <= private || at >= udp {
			t.Fatalf("%q missing or not between the private-range rules and general UDP: private=%d rule=%d udp=%d", rule, private, at, udp)
		}
	}
}

func TestSeedSTUNRulesCompileForSingBox(t *testing.T) {
	rules := readTemplateContent(t, "../../seed/files/rulesets/default-rules.yaml")
	passThrough := singBoxPassThroughProxyGroups(nil, nil, rules)
	compiled, _ := buildSingBoxRouteRulesWithPassThrough(passThrough, rules)
	want := []map[string]any{
		{"network": "udp", "port": []int{3478}, "action": "route", "outbound": "📡 STUN控制"},
		{"network": "udp", "port": []int{5349}, "action": "route", "outbound": "📡 STUN控制"},
		{"network": "udp", "port_range": []string{"19302:19309"}, "action": "route", "outbound": "📡 STUN控制"},
	}
	udp := -1
	for i, rule := range compiled {
		if rule["outbound"] == "🎮 UDP控制" && rule["network"] == "udp" && rule["port"] == nil {
			udp = i
		}
	}
	for _, w := range want {
		found := -1
		for i, rule := range compiled {
			if reflect.DeepEqual(rule, w) {
				found = i
			}
		}
		if found < 0 || udp < 0 || found > udp {
			t.Fatalf("sing-box rule %#v missing or after general UDP (found=%d udp=%d)", w, found, udp)
		}
	}
}

// 📡 STUN控制 defaults to the node so STUN reports the proxy exit, and lets a
// subscriber follow general UDP, go direct or reject instead: port 3478 also
// carries domestic TURN, console NAT checks and Tailscale endpoint discovery.
func TestSTUNControlDefaultsToTheNodeWithOptOuts(t *testing.T) {
	rules := readTemplateContent(t, "../../seed/files/rulesets/default-rules.yaml")
	raw, err := buildProxyGroupsYAMLWithMembers(rules, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var groups []proxyGroup
	if err := yaml.Unmarshal([]byte(raw), &groups); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, g := range groups {
		names = append(names, g.Name)
		if g.Name == "📡 STUN控制" {
			assertMemberStrings(t, g.Proxies, []string{"🚀 节点选择", "🎮 UDP控制", "DIRECT", "REJECT"})
		}
	}
	if len(names) < 5 {
		t.Fatalf("groups = %v", names)
	}
	assertMemberStrings(t, names[:5], []string{"🚀 节点选择", "💬 Ai平台", "🎮 UDP控制", "⚡ QUIC控制", "📡 STUN控制"})

	found := false
	for _, selector := range buildSingBoxSelectorOutboundsWithMembers(rules, nil, nil, nil) {
		if selector["tag"] == "📡 STUN控制" {
			found = true
			assertMemberStrings(t, selector["outbounds"].([]string), []string{"🚀 节点选择", "🎮 UDP控制", "direct", "block"})
			if selector["default"] != "🚀 节点选择" {
				t.Fatalf("sing-box STUN default = %#v", selector["default"])
			}
		}
	}
	if !found {
		t.Fatal("sing-box STUN selector missing")
	}
}

// Without proxy_group_order the built-in order places 📡 STUN控制 after QUIC.
func TestDefaultProxyGroupOrderListsSTUNAfterQUIC(t *testing.T) {
	quic, stun := -1, -1
	for i, name := range defaultProxyGroupOrder {
		switch name {
		case "⚡ QUIC控制":
			quic = i
		case "📡 STUN控制":
			stun = i
		}
	}
	if quic < 0 || stun != quic+1 {
		t.Fatalf("QUIC at %d, STUN at %d", quic, stun)
	}
}

// Only the shipped name gets the STUN defaults. A custom group whose name merely
// contains "STUN控制" keeps the catch-all defaults it had before.
func TestSTUNDefaultsMatchOnlyTheShippedName(t *testing.T) {
	assertMemberStrings(t, proxyGroupChoices("📡 STUN控制"), []string{"🚀 节点选择", "🎮 UDP控制", "DIRECT", "REJECT"})
	if got := proxyGroupChoices("STUN控制 备用"); len(got) == 0 || got[0] == "🚀 节点选择" && len(got) == 4 {
		t.Fatalf("custom group took the STUN defaults: %v", got)
	}
}
