package render

import (
	"strings"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"gopkg.in/yaml.v3"
)

const huluGroup = "🎬 葫芦视频 Hulu"

// Hulu serves only the United States and checks the region on every playback
// request, so it has its own selector: an administrator can pin it to a US exit
// apart from the other foreign media. It defaults to 🚀 节点选择, like
// 🎥 奈飞视频, so nothing changes for installations that do not care, and is
// listed right after 🎥 奈飞视频 in the seed and fallback orders.
func TestHuluGroupFollowsMainSelectorAfterNetflix(t *testing.T) {
	lines, order := seedRuleLines(t)
	content := "- " + strings.Join(lines, "\n- ")
	items := []renderItem{{name: "test-proxy", node: &domain.Node{ID: 1, DisplayName: "test-proxy"}}}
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
			netflix := -1
			for i, g := range groups {
				if g.Name == "🎥 奈飞视频" {
					netflix = i
				}
			}
			if netflix < 0 || netflix+1 >= len(groups) || groups[netflix+1].Name != huluGroup {
				t.Fatalf("%s must follow 🎥 奈飞视频", huluGroup)
			}
			g := groups[netflix+1]
			if g.Type != "select" {
				t.Fatalf("type = %q", g.Type)
			}
			assertMemberStrings(t, g.Proxies, []string{"🚀 节点选择", "test-proxy", "DIRECT"})

			found := false
			for _, ob := range buildSingBoxSelectorOutboundsWithMembers(content, items, tc.order, nil) {
				if ob["tag"] != huluGroup {
					continue
				}
				found = true
				if ob["default"] != "🚀 节点选择" {
					t.Fatalf("sing-box %s default = %v, want 🚀 节点选择", huluGroup, ob["default"])
				}
			}
			if !found {
				t.Fatalf("sing-box has no %s selector", huluGroup)
			}
		})
	}
}
