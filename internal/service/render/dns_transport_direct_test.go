package render

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// The shipped Mihomo template pins Cloudflare Gateway's DoT ranges DIRECT ahead
// of every other rule: the subscriber's personal rules and the generated
// node-address rules both come after it, so a router forwarding DoT to the
// Gateway is never pulled onto the node selector. Other non-CN DoT upstreams
// are deliberately not covered (see the template comment).
func TestSeedMihomoTemplatePinsDNSTransportDirectFirst(t *testing.T) {
	want := []string{
		"IP-CIDR,172.64.36.0/24,DIRECT,no-resolve",
		"IP-CIDR6,2a06:98c1:54::/48,DIRECT,no-resolve",
	}
	s, _, u, rule := referenceRenderFixture(t)
	rule.DirectNodeAddresses = true
	u.PersonalRules = "- DOMAIN,p.example,DIRECT"
	s.repos.Template = referenceTemplateRepo{content: map[domain.ClientType]string{domain.ClientMihomo: readTemplateContent(t, "../../seed/files/templates/default-mihomo.yaml")}}
	out, err := s.RenderForUser(context.Background(), u, domain.ClientMihomo)
	if err != nil {
		t.Fatal(err)
	}
	rules := mihomoRules(t, out)
	if len(rules) <= len(want) || !reflect.DeepEqual(rules[:len(want)], want) {
		t.Fatalf("first rules = %q, want the DNS transport block %q", rules, want)
	}
	personal := -1
	for i, r := range rules {
		if r == "DOMAIN,p.example,DIRECT" {
			personal = i
		}
	}
	if personal < len(want) {
		t.Fatalf("personal rule at %d, want after the DNS block: %q", personal, rules)
	}
}

// The block is narrow on purpose: a blanket :853 or public-resolver pin would
// send a phone's own DoT (Android Private DNS to dns.google, 1.1.1.1) DIRECT,
// which from mainland China fails, where the proxy used to carry it.
func TestSeedMihomoTemplateDoesNotPinForeignResolversOrAllDoT(t *testing.T) {
	content := readTemplateContent(t, "../../seed/files/templates/default-mihomo.yaml")
	for _, banned := range []string{"DST-PORT,853", "IP-CIDR,1.1.1.1/32", "IP-CIDR,1.0.0.1/32", "IP-CIDR,223.5.5.5/32", "IP-CIDR,119.29.29.29/32"} {
		if strings.Contains(content, banned) {
			t.Fatalf("default template must not carry %q", banned)
		}
	}
}
