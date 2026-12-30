package render

import (
	"strings"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"gopkg.in/yaml.v3"
)

// 💬 Ai平台 is the service group most often pinned to an exit of its own, so it
// is listed right under 🚀 节点选择, ahead of the UDP, QUIC and STUN controls, in
// both the seeded order and the order used when a rule set declares none.
func TestAIGroupIsListedRightAfterMainSelector(t *testing.T) {
	lines, order := seedRuleLines(t)
	content := "- " + strings.Join(lines, "\n- ")
	items := []renderItem{{name: "test-proxy", node: &domain.Node{ID: 1, DisplayName: "test-proxy"}}}
	want := []string{"🚀 节点选择", "💬 Ai平台", "🎮 UDP控制", "⚡ QUIC控制", "📡 STUN控制"}
	for _, tc := range []struct {
		name  string
		order []string
	}{{"seed order", order}, {"renderer fallback order", nil}} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := buildProxyGroupsYAMLWithMembers(content, tc.order, nil, nil, items)
			if err != nil {
				t.Fatal(err)
			}
			var groups []proxyGroup
			if err := yaml.Unmarshal([]byte(raw), &groups); err != nil {
				t.Fatal(err)
			}
			var mihomo []string
			for _, g := range groups {
				mihomo = append(mihomo, g.Name)
			}
			if len(mihomo) < len(want) || strings.Join(mihomo[:len(want)], "|") != strings.Join(want, "|") {
				t.Fatalf("mihomo groups start with %v, want %v", mihomo[:min(len(mihomo), len(want))], want)
			}
			var singbox []string
			for _, ob := range buildSingBoxSelectorOutboundsWithMembers(content, items, tc.order, nil) {
				if tag, _ := ob["tag"].(string); tag != "" {
					singbox = append(singbox, tag)
				}
			}
			if len(singbox) < len(want) || strings.Join(singbox[:len(want)], "|") != strings.Join(want, "|") {
				t.Fatalf("sing-box selectors start with %v, want %v", singbox[:min(len(singbox), len(want))], want)
			}
		})
	}
}
