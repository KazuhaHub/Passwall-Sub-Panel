package render

import (
	"strings"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"gopkg.in/yaml.v3"
)

const applePushGroup = "📢 苹果推送"

// seedApplePushRules send the APNs connection to 📢 苹果推送. iPhones hold one
// long-lived TCP connection to *.push.apple.com (5223, falling back to 443)
// and every app's notifications arrive over it; left to the apple.com rule it
// went DIRECT and, from mainland China, notifications arrived late or not at
// all. The ranges are Apple's published APNs ranges (support.apple.com/102266),
// not 17.0.0.0/8, which would proxy all Apple traffic.
var seedApplePushRules = []string{
	"DOMAIN-SUFFIX,push.apple.com,📢 苹果推送",
	"IP-CIDR,17.249.0.0/16,📢 苹果推送,no-resolve",
	"IP-CIDR,17.252.0.0/16,📢 苹果推送,no-resolve",
	"IP-CIDR,17.57.144.0/22,📢 苹果推送,no-resolve",
	"IP-CIDR,17.188.128.0/18,📢 苹果推送,no-resolve",
	"IP-CIDR,17.188.20.0/23,📢 苹果推送,no-resolve",
	"IP-CIDR6,2620:149:a44::/48,📢 苹果推送,no-resolve",
	"IP-CIDR6,2403:300:a42::/48,📢 苹果推送,no-resolve",
	"IP-CIDR6,2403:300:a51::/48,📢 苹果推送,no-resolve",
	"IP-CIDR6,2a01:b740:a42::/48,📢 苹果推送,no-resolve",
}

// Every APNs rule must come before the broad Apple rules that would otherwise
// capture it first (apple.com and the 17.0.0.0/8 catch-all, both 🍎 苹果服务),
// and no earlier rule may already match the same value.
func TestSeedApplePushRulesPrecedeBroadAppleRules(t *testing.T) {
	lines, _ := seedRuleLines(t)
	index := map[string]int{}
	for i, l := range lines {
		index[l] = i
	}
	last := -1
	for _, r := range seedApplePushRules {
		i, ok := index[r]
		if !ok {
			t.Fatalf("missing rule %q", r)
		}
		if i > last {
			last = i
		}
	}
	for _, broad := range []string{
		"DOMAIN-SUFFIX,apple.com,🍎 苹果服务",
		"IP-CIDR,17.0.0.0/8,🍎 苹果服务,no-resolve",
	} {
		b, ok := index[broad]
		if !ok {
			t.Fatalf("broad Apple rule %q missing", broad)
		}
		if b < last {
			t.Fatalf("%q at %d precedes the APNs rules (last at %d)", broad, b, last)
		}
	}
	// A rule with the same type and value but another target ahead of ours
	// would win; none may exist.
	for _, r := range seedApplePushRules {
		parts := strings.SplitN(r, ",", 3)
		for i, l := range lines {
			if i >= index[r] {
				break
			}
			if strings.HasPrefix(l, parts[0]+","+parts[1]+",") {
				t.Fatalf("earlier rule %q at %d shadows %q", l, i, r)
			}
		}
	}
	// 17.0.0.0/8 must never be sent to the push group.
	for _, l := range lines {
		if strings.HasPrefix(l, "IP-CIDR,17.0.0.0/8,"+applePushGroup) {
			t.Fatalf("17.0.0.0/8 must not target %s", applePushGroup)
		}
	}
}

// Both renderers send push.apple.com and an APNs address to 📢 苹果推送, and
// the matching rules precede the apple.com one.
func TestSeedApplePushRulesRouteInMihomoAndSingBox(t *testing.T) {
	lines, _ := seedRuleLines(t)
	content := "- " + strings.Join(lines, "\n- ") + "\n"

	// Mihomo passes rule lines through verbatim, so first match = line order.
	firstTarget := func(kind, value string) string {
		for _, l := range lines {
			k, v, target, ok := parseClashRuleLine(l)
			if ok && k == kind && v == value {
				return target
			}
		}
		return ""
	}
	for _, tc := range []struct{ kind, value string }{
		{"DOMAIN-SUFFIX", "push.apple.com"},
		{"IP-CIDR", "17.249.0.0/16"},
		{"IP-CIDR6", "2620:149:a44::/48"},
	} {
		if got := firstTarget(tc.kind, tc.value); got != applePushGroup {
			t.Fatalf("mihomo %s,%s -> %q, want %s", tc.kind, tc.value, got, applePushGroup)
		}
	}

	rules, _ := buildSingBoxRouteRules(content)
	pos := func(key, value string) (int, any) {
		for i, r := range rules {
			if vs, ok := r[key].([]string); ok && len(vs) == 1 && vs[0] == value {
				return i, r["outbound"]
			}
		}
		return -1, nil
	}
	pushAt, out := pos("domain_suffix", "push.apple.com")
	if pushAt < 0 || out != applePushGroup {
		t.Fatalf("sing-box push.apple.com at %d -> %v", pushAt, out)
	}
	if appleAt, _ := pos("domain_suffix", "apple.com"); appleAt < pushAt {
		t.Fatalf("sing-box apple.com at %d precedes push.apple.com at %d", appleAt, pushAt)
	}
	for _, cidr := range []string{
		"17.249.0.0/16", "17.252.0.0/16", "17.57.144.0/22", "17.188.128.0/18", "17.188.20.0/23",
		"2620:149:a44::/48", "2403:300:a42::/48", "2403:300:a51::/48", "2a01:b740:a42::/48",
	} {
		at, out := pos("ip_cidr", cidr)
		if at < 0 || out != applePushGroup {
			t.Fatalf("sing-box %s at %d -> %v, want %s", cidr, at, out, applePushGroup)
		}
		if allAt, _ := pos("ip_cidr", "17.0.0.0/8"); allAt >= 0 && allAt < at {
			t.Fatalf("sing-box 17.0.0.0/8 precedes %s", cidr)
		}
	}
}

// 📢 苹果推送 is proxy-first like 📢 谷歌FCM: 🚀 节点选择, every node, then
// DIRECT, listed right after 📢 谷歌FCM in the seed and fallback orders.
func TestApplePushGroupIsProxyFirstAfterFCM(t *testing.T) {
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
			fcm := -1
			for i, g := range groups {
				if g.Name == "📢 谷歌FCM" {
					fcm = i
				}
			}
			if fcm < 0 || fcm+1 >= len(groups) || groups[fcm+1].Name != applePushGroup {
				t.Fatalf("%s must follow 📢 谷歌FCM", applePushGroup)
			}
			g := groups[fcm+1]
			if g.Type != "select" {
				t.Fatalf("type = %q", g.Type)
			}
			assertMemberStrings(t, g.Proxies, []string{"🚀 节点选择", "test-proxy", "DIRECT"})

			found := false
			for _, ob := range buildSingBoxSelectorOutboundsWithMembers(content, items, tc.order, nil) {
				if ob["tag"] != applePushGroup {
					continue
				}
				found = true
				if ob["default"] != "🚀 节点选择" {
					t.Fatalf("sing-box %s default = %v, want 🚀 节点选择", applePushGroup, ob["default"])
				}
			}
			if !found {
				t.Fatalf("sing-box has no %s selector", applePushGroup)
			}
		})
	}
}
