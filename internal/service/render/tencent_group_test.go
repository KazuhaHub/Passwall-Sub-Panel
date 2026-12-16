package render

import (
	"os"
	"strings"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"gopkg.in/yaml.v3"
)

// seedTencentRules send Tencent's own domains and its overseas data-centre
// ASNs to 🐧 腾讯, a selector that defaults to DIRECT. WeChat accounts
// registered abroad talk to Singapore hosts (sg*.wechat.com) and to Tencent
// IPs that are not in GEOIP CN, so without these rules they fell through to
// 🐟 漏网之鱼 and the proxy, where they time out at peak hours.
var seedTencentRules = []string{
	"GEOSITE,tencent,🐧 腾讯",
	"IP-ASN,132203,🐧 腾讯,no-resolve",
	"IP-ASN,139341,🐧 腾讯,no-resolve",
}

func seedRuleLines(t *testing.T) ([]string, []string) {
	t.Helper()
	body, err := os.ReadFile("../../seed/files/rulesets/default-rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var rs struct {
		Content         string   `yaml:"content"`
		ProxyGroupOrder []string `yaml:"proxy_group_order"`
	}
	if err := yaml.Unmarshal(body, &rs); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(rs.Content, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "- ") {
			lines = append(lines, strings.TrimSpace(strings.TrimPrefix(l, "- ")))
		}
	}
	return lines, rs.ProxyGroupOrder
}

// The Tencent rules sit after every REJECT-family rule (ad blocking and app
// cleanup keep winning over Tencent's ad hosts) and after the QUIC policy, and
// ahead of the first rule that sends traffic to a proxy-default service group,
// so no broad overseas rule can capture a Tencent host first.
func TestSeedTencentRulesSitBetweenRejectAndProxyRules(t *testing.T) {
	lines, _ := seedRuleLines(t)
	index := map[string]int{}
	for i, l := range lines {
		index[l] = i
	}
	quic, ok := index["AND,((NETWORK,UDP),(DST-PORT,443)),⚡ QUIC控制"]
	if !ok {
		t.Fatal("QUIC rule missing")
	}
	first, last := -1, -1
	for _, r := range seedTencentRules {
		i, ok := index[r]
		if !ok {
			t.Fatalf("missing rule %q", r)
		}
		if first < 0 || i < first {
			first = i
		}
		if i > last {
			last = i
		}
	}
	if last-first != len(seedTencentRules)-1 {
		t.Fatalf("Tencent rules are not contiguous: %d..%d", first, last)
	}
	// vv.video.qq.com keeps its 🌏 国内媒体 selector: GEOSITE tencent covers it,
	// so it must come first or the broader Tencent rule would take it over.
	if vv, ok := index["DOMAIN-SUFFIX,vv.video.qq.com,🌏 国内媒体"]; !ok || vv >= first {
		t.Fatalf("vv.video.qq.com rule at %d (present=%t) must precede the Tencent rules at %d", vv, ok, first)
	}
	if first <= quic {
		t.Fatalf("Tencent rules at %d must follow the QUIC rule at %d", first, quic)
	}
	proxyTargets := []string{"🚀 节点选择", "🌍 国外媒体", "📢 谷歌FCM", "📹 油管视频", "🎥 奈飞视频",
		"📺 巴哈姆特", "🎮 游戏平台", "📲 电报消息", "Ⓜ️ 微软Bing", "🐟 漏网之鱼"}
	for i, l := range lines {
		target := ruleTargetForTest(l)
		if i > last && (target == "🛑 广告拦截" || target == "🍃 应用净化") {
			t.Fatalf("reject rule %q at %d follows the Tencent rules", l, i)
		}
		if i < first {
			for _, p := range proxyTargets {
				if target == p {
					t.Fatalf("proxy rule %q at %d precedes the Tencent rules", l, i)
				}
			}
		}
	}
}

func ruleTargetForTest(line string) string {
	fields := splitCSVLine(line)
	if len(fields) < 2 {
		return ""
	}
	if fields[len(fields)-1] == "no-resolve" && len(fields) >= 3 {
		return strings.TrimSpace(fields[len(fields)-2])
	}
	return strings.TrimSpace(fields[len(fields)-1])
}

// 🐧 腾讯 is a select group that defaults to DIRECT and still offers the main
// selector and every node, listed right after 🇨🇳 中国大陆 in both the seed
// order and the renderer fallback order.
func TestTencentGroupDefaultsToDirectWithProxyOptions(t *testing.T) {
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
			cn := -1
			for i, g := range groups {
				if g.Name == "🇨🇳 中国大陆" {
					cn = i
				}
			}
			if cn < 0 || cn+1 >= len(groups) || groups[cn+1].Name != "🐧 腾讯" {
				t.Fatalf("🐧 腾讯 must follow 🇨🇳 中国大陆")
			}
			g := groups[cn+1]
			if g.Type != "select" {
				t.Fatalf("type = %q", g.Type)
			}
			assertMemberStrings(t, g.Proxies, []string{"DIRECT", "🚀 节点选择", "test-proxy"})

			found := false
			for _, ob := range buildSingBoxSelectorOutboundsWithMembers(content, items, tc.order, nil) {
				if ob["tag"] != "🐧 腾讯" {
					continue
				}
				found = true
				if ob["default"] != "direct" {
					t.Fatalf("sing-box 🐧 腾讯 default = %v, want direct", ob["default"])
				}
			}
			if !found {
				t.Fatal("sing-box has no 🐧 腾讯 selector")
			}
		})
	}
}

// sing-box reaches Tencent through SagerNet's geosite-tencent rule set; it has
// no IP-ASN rule, so the ASN lines are dropped there instead of mis-matching.
func TestSeedTencentRulesCompileForSingBox(t *testing.T) {
	got := singBoxRouteRule("GEOSITE", "tencent")
	sets, _ := got["rule_set"].([]string)
	if len(sets) != 1 || sets[0] != "geosite-tencent" {
		t.Fatalf("GEOSITE,tencent -> %#v", got)
	}
	if got := singBoxRouteRule("IP-ASN", "132203"); got != nil {
		t.Fatalf("IP-ASN must not compile for sing-box: %#v", got)
	}
}
