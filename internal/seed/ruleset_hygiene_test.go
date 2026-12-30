package seed

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type seedRule struct {
	line            int
	kind, value, to string
	options         string
}

// defaultDomainRules parses the shipped rule set's content into rules, in
// order. Only the fields the hygiene checks need are kept.
func defaultDomainRules(t *testing.T) []seedRule {
	t.Helper()
	body, err := defaultsFS.ReadFile("files/rulesets/default-rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Content string `yaml:"content"`
	}
	if err := yaml.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	var rules []seedRule
	for i, line := range strings.Split(doc.Content, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "- ") {
			continue
		}
		fields := strings.Split(line[2:], ",")
		r := seedRule{line: i + 1, kind: fields[0]}
		if len(fields) > 1 {
			r.value = strings.ToLower(fields[1])
		}
		if len(fields) > 2 {
			r.to = fields[2]
			r.options = strings.Join(fields[3:], ",")
		}
		if r.kind == "MATCH" && len(fields) > 1 {
			r.to = fields[1]
		}
		rules = append(rules, r)
	}
	return rules
}

// Rules match first-wins, so a rule repeated later, or covered by an earlier
// DOMAIN-SUFFIX or DOMAIN-KEYWORD, never applies. The shipped set once carried
// about 1,500 of them, and some hid real intent (kazuha.us DIRECT behind the
// bare DOMAIN-SUFFIX,us). Keep it free of them.
func TestDefaultRulesHaveNoDeadRules(t *testing.T) {
	type key struct{ kind, value, options string }
	seen := map[key]int{}
	suffixes := map[string]int{}
	var keywords []seedRule
	for _, r := range defaultDomainRules(t) {
		switch r.kind {
		case "AND", "GEOSITE", "GEOIP", "MATCH", "NETWORK":
			continue
		}
		k := key{r.kind, r.value, ""}
		if !strings.HasPrefix(r.kind, "DOMAIN") {
			k.options = r.options
		}
		if at, ok := seen[k]; ok {
			t.Errorf("line %d %s,%s repeats line %d", r.line, r.kind, r.value, at)
			continue
		}
		seen[k] = r.line
		if r.kind == "DOMAIN" || r.kind == "DOMAIN-SUFFIX" {
			parts := strings.Split(r.value, ".")
			for j := range parts {
				if r.kind == "DOMAIN-SUFFIX" && j == 0 {
					continue
				}
				if at, ok := suffixes[strings.Join(parts[j:], ".")]; ok {
					t.Errorf("line %d %s,%s is covered by the DOMAIN-SUFFIX at line %d", r.line, r.kind, r.value, at)
					break
				}
			}
		}
		if strings.HasPrefix(r.kind, "DOMAIN") {
			for _, kw := range keywords {
				if strings.Contains(r.value, kw.value) {
					t.Errorf("line %d %s,%s is covered by the DOMAIN-KEYWORD at line %d", r.line, r.kind, r.value, kw.line)
					break
				}
			}
		}
		switch r.kind {
		case "DOMAIN-SUFFIX":
			suffixes[r.value] = r.line
		case "DOMAIN-KEYWORD":
			keywords = append(keywords, r)
		}
	}
}

// routeDomain returns the target of the first domain rule matching host.
func routeDomain(rules []seedRule, host string) string {
	for _, r := range rules {
		switch r.kind {
		case "DOMAIN":
			if host == r.value {
				return r.to
			}
		case "DOMAIN-SUFFIX":
			if host == r.value || strings.HasSuffix(host, "."+r.value) {
				return r.to
			}
		case "DOMAIN-KEYWORD":
			if strings.Contains(host, r.value) {
				return r.to
			}
		case "MATCH":
			return r.to
		}
	}
	return ""
}

// Hosts whose rule used to sit behind a broader one, plus AI services the AI
// group now covers.
func TestDefaultRulesRouteSpecificHostsToTheirGroup(t *testing.T) {
	rules := defaultDomainRules(t)
	for host, want := range map[string]string{
		"kazuha.us":                      "DIRECT",
		"panel.kazuha.us":                "DIRECT",
		"copilot.microsoft.com":          "💬 Ai平台",
		"copilot.cloud.microsoft":        "💬 Ai平台",
		"sydney.bing.com":                "💬 Ai平台",
		"ai.azure.com":                   "💬 Ai平台",
		"openaiapi-site.azureedge.net":   "💬 Ai平台",
		"grok.com":                       "💬 Ai平台",
		"x.ai":                           "💬 Ai平台",
		"notebooklm.google.com":          "💬 Ai平台",
		"netflix.com.edgesuite.net":      "🎥 奈飞视频",
		"dns.google":                     "🎥 奈飞视频",
		"appboot.netflix.com":            "REJECT",
		"ios.prod.cloud.netflix.com":     "REJECT",
		"ios.ngp.prod.cloud.netflix.com": "REJECT",
		"www.bing.com":                   "Ⓜ️ 微软Bing",
		"www.netflix.com":                "🎥 奈飞视频",
		// Hulu (United States only) has its own selector; Hulu Japan is a
		// separate service and stays with the other foreign media.
		"www.hulu.com":        "🎬 葫芦视频 Hulu",
		"play.hulustream.com": "🎬 葫芦视频 Hulu",
		"hulu.hb.omtrdc.net":  "🎬 葫芦视频 Hulu",
		"www.hulu.jp":         "🌍 国外媒体",
	} {
		if got := routeDomain(rules, host); got != want {
			t.Errorf("%s routes to %q, want %q", host, got, want)
		}
	}
}

// The moved special cases must still sit after the QUIC, STUN and general UDP
// rules, or their UDP would skip that policy (UDP/443 to kazuha.us would go
// DIRECT instead of through ⚡ QUIC控制).
func TestDefaultRulesSpecialCasesComeAfterUDPPolicy(t *testing.T) {
	rules := defaultDomainRules(t)
	udpAt := -1
	for i, r := range rules {
		if r.kind == "NETWORK" && r.value == "udp" {
			udpAt = i
		}
	}
	if udpAt < 0 {
		t.Fatal("general UDP rule not found")
	}
	for i, r := range rules {
		switch r.value {
		case "kazuha.org", "kazuha.us", "sydney.bing.com", "copilot.microsoft.com",
			"copilot.cloud.microsoft", "ai.azure.com", "openaiapi-site.azureedge.net":
			if i < udpAt {
				t.Errorf("line %d %s,%s comes before the general UDP rule", r.line, r.kind, r.value)
			}
		}
	}
}

// The Mihomo template resolves these names abroad (geosite geolocation-!cn), so
// from mainland China a DIRECT rule dials a Google address that times out. They
// must reach the proxy selector, whichever later rule sends them there.
func TestDefaultRulesSendGoogleNamesResolvedAbroadToTheProxy(t *testing.T) {
	rules := defaultDomainRules(t)
	for _, host := range []string{
		"dl.google.com", "dl.l.google.com", "cache.pack.google.com", "tools.google.com",
		"tools.l.google.com", "toolbarqueries.google.com", "safebrowsing-cache.google.com",
		"ssl-google-analytics.l.google.com", "googletraveladservices.com", "crl.pki.goog",
		"ocsp.pki.goog", "app-measurement.com", "clickserve.dartsearch.net",
	} {
		got := "no domain rule"
		for _, r := range rules {
			if r.kind == "DOMAIN" && host == r.value ||
				r.kind == "DOMAIN-SUFFIX" && (host == r.value || strings.HasSuffix(host, "."+r.value)) ||
				r.kind == "DOMAIN-KEYWORD" && strings.Contains(host, r.value) {
				got = r.to
				break
			}
		}
		if got != "🚀 节点选择" {
			t.Errorf("%s goes to %s, want 🚀 节点选择", host, got)
		}
	}
}
