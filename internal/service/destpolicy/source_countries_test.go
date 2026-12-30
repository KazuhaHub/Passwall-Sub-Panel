package destpolicy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/KazuhaHub/passwall-protocol/protocol"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// mixedSourceRules is one of every shape a source rule takes: a country deny, an
// allow-only of a country and a range, a report-only deny of two countries and a
// deny of ranges alone.
func mixedSourceRules(h *harness) {
	h.mmdb(cnAndUS())
	h.sourceRule(domain.DestSourceRule{NodeID: 1, Countries: []string{"CN"}})
	a := allowCN(2)
	a.CIDRs = []string{"203.0.113.0/24"}
	h.sourceRule(a)
	h.sourceRule(domain.DestSourceRule{NodeID: 3, State: domain.DestStateReport, Countries: []string{"CN", "US"}})
	h.sourceRule(domain.DestSourceRule{NodeID: 4, CIDRs: []string{"198.51.100.0/24"}})
}

func fourInbounds() fleet {
	return fleet{panelID: 9, nodes: []*domain.Node{
		node(1, goodSniffing), node(2, goodSniffing), node(3, goodSniffing), node(4, goodSniffing),
	}}
}

// A node that does not know the country table is sent what it always was, byte
// for byte: the digest is the one the compiler gave before there was a table.
func TestSourceCountries_AnOlderNodesPolicyDoesNotMove(t *testing.T) {
	h := newHarness(t)
	mixedSourceRules(h)
	h.publishNow()
	got := protocol.PolicyDigest(h.compile(fourInbounds()).Policy)
	const want = "7361358f393cca4c15bce7240bddbcb92249bc9ad920adc8203cea5bff7837dc"
	if got != want {
		t.Fatalf("digest = %s, want %s", got, want)
	}
}

const countriesCap = protocol.CapabilitySourceCountries

// capable and older are the capabilities of a node that takes the country table
// and of one that does not.
var (
	capable = []string{policyCap, countriesCap}
	older   = []string{policyCap}
)

func rangesOf(t *testing.T, p *protocol.DestinationPolicy, code string) []string {
	t.Helper()
	for _, c := range p.Countries {
		if c.Code == code {
			ps, err := protocol.UnpackCountryRanges(c.Ranges)
			if err != nil {
				t.Fatal(err)
			}
			return prefixStrings(ps)
		}
	}
	t.Fatalf("no table for %s", code)
	return nil
}

func tableCodes(p *protocol.DestinationPolicy) string {
	var out []string
	for _, c := range p.Countries {
		out = append(out, c.Code)
	}
	return strings.Join(out, ",")
}

func ruleOf(t *testing.T, p *protocol.DestinationPolicy, id string) protocol.DestinationRule {
	t.Helper()
	if p != nil {
		for _, r := range p.Rules {
			if r.ID == id {
				return r
			}
		}
	}
	t.Fatalf("no rule %s in %v", id, ruleIDs(p))
	return protocol.DestinationRule{}
}

// describe is a source rule's source set in one line.
func describe(r protocol.DestinationRule) string {
	out := fmt.Sprintf("%s countries=%v cidrs=%v not=%v", r.Action, r.SourceCountries, r.SourceCIDRs, r.SourceNot)
	if len(r.SourceExtraCIDRs) > 0 {
		out += fmt.Sprintf(" extra=%v", r.SourceExtraCIDRs)
	}
	return out
}

func valid(t *testing.T, p *protocol.DestinationPolicy) {
	t.Helper()
	if err := protocol.ValidateDestinationPolicy(p); err != nil {
		t.Fatal(err)
	}
}

func TestSourceCountries_ACapableNodeIsSentCountriesByName(t *testing.T) {
	h := newHarness(t)
	mixedSourceRules(h)
	h.publishNow()
	p := h.compile(fourInbounds(), capable...).Policy
	valid(t, p)
	for id, want := range map[string]string{
		"s1": "block countries=[CN] cidrs=[] not=false",
		"s2": "block countries=[CN] cidrs=[] not=true extra=[203.0.113.0/24]",
		"s3": "observe countries=[CN US] cidrs=[] not=false",
		"s4": "block countries=[] cidrs=[198.51.100.0/24] not=false",
	} {
		if got := describe(ruleOf(t, p, id)); got != want {
			t.Errorf("%s = %s, want %s", id, got, want)
		}
	}
	// Each country once, however many rules name it.
	if got := tableCodes(p); got != "CN,US" {
		t.Fatalf("table = %s", got)
	}
	if got := rangesOf(t, p, "CN"); !slices.Equal(got, []string{"1.0.0.0/24", "2400::/32"}) {
		t.Fatalf("CN = %v", got)
	}
	wantVerdicts(t, p, 1, map[string]string{"1.0.0.9": "block", "8.8.8.8": "default"})
	wantVerdicts(t, p, 2, map[string]string{"1.0.0.9": "default", "2400::9": "default", "203.0.113.9": "default", "8.8.8.8": "block", "2a00::1": "block"})
	wantVerdicts(t, p, 3, map[string]string{"8.8.8.8": "observe"})
}

// Only the countries a node's own rules use travel to it.
func TestSourceCountries_TheTableHoldsOnlyWhatTheNodesRulesName(t *testing.T) {
	h := newHarness(t)
	mixedSourceRules(h)
	h.publishNow()
	p := h.compile(fleet{panelID: 9, nodes: []*domain.Node{node(1, goodSniffing)}}, capable...).Policy
	valid(t, p)
	if got := tableCodes(p); got != "CN" {
		t.Fatalf("table = %s, want CN", got)
	}
}

// Ranges alone need no table: a deny of them is the same bytes for every node,
// an allow-only of them is negated on a node that can, rather than complemented.
func TestSourceCountries_RangesAlone(t *testing.T) {
	h := newHarness(t)
	h.sourceRule(domain.DestSourceRule{NodeID: 1, CIDRs: []string{"198.51.100.0/24"}})
	h.publishNow()
	if a, b := h.compile(base1(), older...), h.compile(base1(), capable...); a.Digest != b.Digest {
		t.Fatalf("a deny of ranges moved: %s -> %s", a.Digest, b.Digest)
	}
	h.sourceRule(domain.DestSourceRule{NodeID: 1, Mode: domain.DestSourceAllow, CIDRs: []string{"198.51.100.0/24"}})
	h.publishNow()
	p := h.compile(base1(), capable...).Policy
	valid(t, p)
	if got, want := describe(ruleOf(t, p, "s1")), "block countries=[] cidrs=[] not=true extra=[198.51.100.0/24]"; got != want {
		t.Fatalf("s1 = %s, want %s", got, want)
	}
	if len(p.Countries) != 0 {
		t.Fatalf("table = %s", tableCodes(p))
	}
	wantVerdicts(t, p, 1, map[string]string{"198.51.100.1": "default", "8.8.8.8": "block", "2a00::1": "block"})
}

// Membership is exact on a capable node: no /56 rounding.
func TestSourceCountries_IPv6IsExact(t *testing.T) {
	h := newHarness(t)
	h.mmdb(map[string]string{"1.0.0.0/24": "CN", "2a00:1::/64": "CN"})
	h.sourceRule(allowCN(1))
	h.publishNow()
	inCountry, sameSite := "2a00:1::5", "2a00:1:0:1::5"
	wantVerdicts(t, h.compile(base1(), capable...).Policy, 1, map[string]string{inCountry: "default", sameSite: "block"})
	wantVerdicts(t, h.compile(base1(), older...).Policy, 1, map[string]string{inCountry: "block", sameSite: "block"})
}

// A country the database does not hold is left out of the table, as its ranges
// are missing from the expanded form; a rule left with nothing is not sent.
func TestSourceCountries_ACountryWithoutRanges(t *testing.T) {
	h := newHarness(t)
	h.mmdb(cnAndUS())
	h.sourceRule(domain.DestSourceRule{NodeID: 1, Countries: []string{"AQ", "CN"}})
	a := allowCN(2)
	a.Countries = []string{"AQ", "CN"}
	h.sourceRule(a)
	h.sourceRule(domain.DestSourceRule{NodeID: 3, Countries: []string{"AQ"}})
	b := allowCN(4)
	b.Countries, b.CIDRs = []string{"AQ"}, []string{"203.0.113.0/24"}
	h.sourceRule(b)
	h.publishNow()
	p := h.compile(fourInbounds(), capable...).Policy
	valid(t, p)
	if got := joinIDs(ruleIDs(p)); got != "s1,s2" {
		t.Fatalf("rules = %s, want s1,s2", got)
	}
	if got := describe(ruleOf(t, p, "s2")); got != "block countries=[CN] cidrs=[] not=true" {
		t.Fatalf("s2 = %s", got)
	}
}

func TestSourceCountries_WithoutADatabaseNothingIsEnforced(t *testing.T) {
	h := newHarness(t)
	h.sourceRule(allowCN(1))
	a := allowCN(2)
	a.CIDRs = []string{"203.0.113.0/24"}
	h.sourceRule(a)
	h.publishNow()
	if p := h.compile(base1(), capable...).Policy; p != nil {
		t.Fatalf("sent %v", ruleIDs(p))
	}
}

// The capability is part of what a node's compile is cached by.
func TestSourceCountries_ACapabilityChangeRecompiles(t *testing.T) {
	h := newHarness(t)
	mixedSourceRules(h)
	h.publishNow()
	old := h.compile(fourInbounds(), older...)
	now := h.compile(fourInbounds(), capable...)
	if now.Digest == old.Digest {
		t.Fatal("the upgraded node was answered from the old node's cache")
	}
	if back := h.compile(fourInbounds(), older...); back.Digest != old.Digest {
		t.Fatal("the downgraded node was answered from the capable node's cache")
	}
}

// Rebuilding a policy (here: restricting it to the inbounds that can sniff)
// keeps the table the rules name.
func TestSourceCountries_ARebuiltPolicyKeepsItsTable(t *testing.T) {
	h := newHarness(t)
	h.mmdb(cnAndUS())
	h.sourceRule(domain.DestSourceRule{NodeID: 1, Countries: []string{"CN"}})
	l := h.list("l", "DOMAIN-SUFFIX,a.example.com")
	h.policy("A", domain.DestActionBlock, domain.DestStateOn, func(p *domain.DestPolicy) { p.ListIDs = []int64{l.ID} })
	h.publishNow()
	res := h.compile(fleet{panelID: 9, nodes: []*domain.Node{node(1, goodSniffing), node(2, "")}}, capable...)
	valid(t, res.Policy)
	if got := tableCodes(res.Policy); got != "CN" {
		t.Fatalf("table = %q, rules %v", got, ruleIDs(res.Policy))
	}
}

func TestSourceCountries_DroppedRulesTakeTheirCountriesWithThem(t *testing.T) {
	h := newHarness(t)
	mixedSourceRules(h)
	h.publishNow()
	p := enforcedOnly(h.compile(fourInbounds(), capable...).Policy)
	valid(t, p) // an unused table entry does not validate
	if got := tableCodes(p); got != "CN" {
		t.Fatalf("table = %s, want CN", got)
	}
}

// ---- limits are a node's own ----

type serverList []*domain.Node

func (l serverList) List(context.Context) ([]*domain.Node, error) { return l, nil }

type agentList []*domain.NodeAgent

func (l agentList) List(context.Context) ([]*domain.NodeAgent, error) { return l, nil }

// servers tells the service which inbounds are on which server and what each
// server's node declares. inbounds is node id -> panel id.
func (h *harness) servers(inbounds map[int64]int64, caps map[int64][]string) {
	var nodes serverList
	for id, panel := range inbounds {
		n := node(id, goodSniffing)
		n.PanelID = panel
		nodes = append(nodes, n)
	}
	slices.SortFunc(nodes, func(a, b *domain.Node) int { return int(a.ID - b.ID) })
	var agents agentList
	for panel, c := range caps {
		agents = append(agents, &domain.NodeAgent{PanelID: panel, ObservedCapabilities: c})
	}
	h.svc.nodes, h.svc.reports = nodes, agents
	panels := map[int64]*domain.XUIPanel{}
	for panel := range caps {
		panels[panel] = &domain.XUIPanel{ID: panel, Kind: domain.PanelKindPSP, Name: fmt.Sprintf("server-%d", panel)}
	}
	h.svc.panels = fakePanels{panels: panels}
}

// manyCountryNets gives CN n /24s, every other one, so that CN and everything
// but CN are both about n ranges.
func manyCountryNets(n int) map[string]string {
	nets := make(map[string]string, n)
	for i := 0; i < n; i++ {
		v := i * 2
		nets[fmt.Sprintf("%d.%d.%d.0/24", 1+v>>16, v>>8&255, v&255)] = "CN"
	}
	return nets
}

// The production set: deny CN on three inbounds of two servers, allow-only CN on
// a third. Together they are over the limit of one policy; no server's own is.
func productionRules(h *harness) {
	h.mmdb(manyCountryNets(35000))
	for _, n := range []int64{1, 2, 3} {
		h.sourceRule(domain.DestSourceRule{NodeID: n, Countries: []string{"CN"}})
	}
	h.sourceRule(allowCN(4))
}

var productionInbounds = map[int64]int64{1: 9, 2: 9, 3: 10, 4: 11}

func TestSourceLimits_AreJudgedPerServer(t *testing.T) {
	for name, caps := range map[string][]string{"older nodes": older, "capable nodes": capable} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			productionRules(h)
			h.servers(productionInbounds, map[int64][]string{9: caps, 10: caps, 11: caps})
			h.publishNow()
			res := h.compile(fleet{panelID: 9, nodes: []*domain.Node{node(1, goodSniffing), node(2, goodSniffing)}}, caps...)
			valid(t, res.Policy)
			if len(res.Issues) != 0 {
				t.Fatalf("issues = %+v", res.Issues)
			}
		})
	}
}

func TestSourceLimits_OneServerOverIsStillRefused(t *testing.T) {
	h := newHarness(t)
	productionRules(h)
	// Deny CN and allow-only CN on the same server.
	h.servers(map[int64]int64{1: 9, 2: 9, 3: 10, 4: 9}, map[int64][]string{9: older, 10: capable})
	_, err := h.svc.Publish(h.ctx)
	var refused *PublishRefusedError
	if !errors.As(err, &refused) || refused.Detail.Kind != "source_cidrs" || refused.Detail.Limit != protocol.MaxPolicySourceCIDRs {
		t.Fatalf("publish = %v", err)
	}
	if refused.Detail.Server != "server-9" || !strings.Contains(refused.Error(), "server-9") {
		t.Fatalf("the refusal does not name the server: %q in %v", refused.Detail.Server, err)
	}
	// The same server takes both once its node takes the table.
	h.servers(map[int64]int64{1: 9, 2: 9, 3: 10, 4: 9}, map[int64][]string{9: capable, 10: capable})
	h.publishNow()
}

// A landing's rule applies to its tunnel listeners, so it counts against the
// server they are on too.
func TestSourceLimits_ATunnelListenerCountsOnItsOwnServer(t *testing.T) {
	h := newHarness(t)
	productionRules(h)
	h.servers(productionInbounds, map[int64][]string{9: older, 10: older, 11: older})
	nodes := h.svc.nodes.(serverList)
	child := node(20, goodSniffing)
	child.PanelID, child.ParentNodeID = 9, 4 // allow-only CN joins deny CN on server 9
	h.svc.nodes = append(nodes, child)
	if _, err := h.svc.Publish(h.ctx); err == nil {
		t.Fatal("published although server 9 is over")
	}
}

func TestBudget_ShowsTheBusiestServer(t *testing.T) {
	ah := newAdminHarness(t)
	productionRules(ah.harness)
	ah.servers(productionInbounds, map[int64][]string{9: older, 10: older, 11: older})
	b, err := ah.admin.Budget(ah.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b.SourceCIDRs.Server != "" || b.SourceCIDRs.Used < 35000 || b.SourceCIDRs.Used > 36000 || b.CountryRanges.Used != 0 {
		t.Fatalf("older = %+v", b)
	}
	ah.servers(productionInbounds, map[int64][]string{9: capable, 10: capable, 11: capable})
	ah.clock.Advance(2 * budgetTTL)
	if b, err = ah.admin.Budget(ah.ctx, nil); err != nil {
		t.Fatal(err)
	}
	if b.SourceCIDRs.Used != 0 || b.CountryRanges.Used != 35000 || b.Countries.Used != 1 || b.CountryRanges.Limit != protocol.MaxPolicyCountryRanges {
		t.Fatalf("capable = %+v", b)
	}
}

func TestUsage_CountryLimitsAreNamed(t *testing.T) {
	for kind, u := range map[string]Usage{
		"countries":      {Countries: protocol.MaxPolicyCountries + 1},
		"country_ranges": {CountryRanges: protocol.MaxPolicyCountryRanges + 1},
	} {
		if o := u.over(); o == nil || o.Kind != kind {
			t.Errorf("%s: %+v", kind, o)
		}
	}
}

// ---- the last known good ----

// lkgOf publishes before, has a capable node apply it, then publishes after and
// has it refuse the result. It returns what was applied and what is sent instead
// to a node with sentCaps.
func lkgOf(t *testing.T, nets map[string]string, before, after []domain.DestSourceRule, sentCaps []string) (lkg, sent *protocol.DestinationPolicy) {
	t.Helper()
	h := newHarness(t)
	h.mmdb(nets)
	for _, r := range before {
		h.sourceRule(r)
	}
	h.publishNow()
	first := h.compile(base1(), capable...)
	h.observe(applied(first.Digest), capable...)
	for _, r := range after {
		h.sourceRule(r)
	}
	smtpPolicy(h, "new")
	h.publishNow()
	h.observe(rejected(h.compile(base1(), capable...).Digest), capable...)
	res := h.compile(base1(), sentCaps...)
	if !slices.Contains(sentCaps, countriesCap) {
		// A downgrade is a reason to offer the new policy again; refused once
		// more, the node is back on the last known good.
		h.observe(rejected(res.Digest), sentCaps...)
		res = h.compile(base1(), sentCaps...)
	}
	if m := h.meta(); m.FallbackReason != domain.DestFallbackRejected {
		t.Fatalf("setup: not a fallback: %+v", m)
	}
	if res.Policy != nil && !slices.Contains(sentCaps, countriesCap) {
		// What an older node must never see is a field it does not know.
		for _, r := range res.Policy.Rules {
			if len(r.SourceCountries) > 0 || len(r.SourceExtraCIDRs) > 0 || r.SourceNot {
				t.Fatalf("an older node was sent %s", describe(r))
			}
		}
		if len(res.Policy.Countries) > 0 {
			t.Fatal("an older node was sent a country table")
		}
	}
	return first.Policy, res.Policy
}

func TestFallback_AnUnchangedCountryRuleIsKeptWithItsTable(t *testing.T) {
	rules := []domain.DestSourceRule{allowCN(1), {NodeID: 2, Countries: []string{"US"}}}
	lkg, sent := lkgOf(t, cnAndUS(), rules, nil, capable)
	if protocol.PolicyDigest(sent) != protocol.PolicyDigest(lkg) {
		t.Fatalf("sent %+v, want the last known good %+v", sent, lkg)
	}
}

// A changed definition refuses only what both versions refuse, written as plain
// ranges, and the table loses the countries nothing names any more.
func TestFallback_AChangedCountryRuleBecomesTheRangesBothRefuse(t *testing.T) {
	both := []domain.DestSourceRule{allowCN(1), {NodeID: 2, Countries: []string{"US"}}}
	wider := allowCN(1)
	wider.Countries = []string{"CN", "US"}
	_, sent := lkgOf(t, cnAndUS(), both, []domain.DestSourceRule{wider}, capable)
	valid(t, sent)
	s1 := ruleOf(t, sent, "s1")
	if len(s1.SourceCountries) != 0 || s1.SourceNot || len(s1.SourceCIDRs) == 0 {
		t.Fatalf("s1 = %s", describe(s1))
	}
	wantVerdicts(t, sent, 1, map[string]string{"1.0.0.9": "default", "8.8.8.8": "default", "9.9.9.9": "block"})
	wantVerdicts(t, sent, 2, map[string]string{"8.8.8.8": "block"})
	if got := tableCodes(sent); got != "US" {
		t.Fatalf("table = %s, want US", got)
	}
}

// The exact rule let in an address its /56 is only partly of the country; the
// ranges it is turned into must not start refusing it.
func TestFallback_AChangedRuleNeverRefusesAnAddressOfTheNewSelection(t *testing.T) {
	nets := map[string]string{"1.0.0.0/24": "CN", "2a00:1::/64": "CN", "8.8.8.0/24": "US"}
	wider := allowCN(1)
	wider.Countries = []string{"CN", "US"}
	_, sent := lkgOf(t, nets, []domain.DestSourceRule{allowCN(1)}, []domain.DestSourceRule{wider}, capable)
	wantVerdicts(t, sent, 1, map[string]string{"1.0.0.9": "default", "9.9.9.9": "block", "2b00::1": "block"})
}

// A node that lost the capability since the policy applied is sent it expanded.
func TestFallback_ADowngradedNodeGetsTheCountryRulesExpanded(t *testing.T) {
	rules := []domain.DestSourceRule{allowCN(1), {NodeID: 2, Countries: []string{"US"}}}
	_, sent := lkgOf(t, cnAndUS(), rules, nil, older)
	valid(t, sent)
	wantVerdicts(t, sent, 1, map[string]string{"1.0.0.9": "default", "2400::9": "default", "8.8.8.8": "block"})
	wantVerdicts(t, sent, 2, map[string]string{"1.0.0.9": "default", "8.8.8.8": "block"})
}

// When the plain ranges do not fit, the rule is left out, which only loosens.
func TestFallback_ARuleTooLargeToExpandIsLeftOut(t *testing.T) {
	h := newHarness(t)
	h.mmdb(manyCountryNets(65000))
	h.sourceRule(domain.DestSourceRule{NodeID: 1, Countries: []string{"CN"}})
	smtpPolicy(h, "kept")
	h.servers(map[int64]int64{1: 9, 2: 9}, map[int64][]string{9: capable})
	h.publishNow()
	first := h.compile(base1(), capable...)
	h.observe(applied(first.Digest), capable...)
	// The node is downgraded: 65000 ranges do not fit one policy.
	res := h.compile(base1(), older...)
	if got := joinIDs(ruleIDs(res.Policy)); got != "p1" {
		t.Fatalf("rules = %s, want p1", got)
	}
	valid(t, res.Policy)
	if len(res.Policy.Countries) != 0 {
		t.Fatal("an older node was sent a country table")
	}
	if m := h.meta(); m.FallbackReason != domain.DestFallbackOverLimit || !strings.Contains(m.OverLimit, `"source_cidrs"`) {
		t.Fatalf("state = %+v", m)
	}
}

// Inbounds that shared a named rule and part ways split: the one whose
// definition stands keeps its names, the other gets ranges.
func TestFallback_ASharedCountryRuleSplitsIntoNamedAndPlain(t *testing.T) {
	wider := allowCN(2)
	wider.Countries = []string{"CN", "US"}
	_, sent := lkgOf(t, cnAndUS(), []domain.DestSourceRule{allowCN(1), allowCN(2)}, []domain.DestSourceRule{wider}, capable)
	valid(t, sent)
	if got := describe(ruleOf(t, sent, "s1")); got != "block countries=[CN] cidrs=[] not=true" {
		t.Fatalf("s1 = %s", got)
	}
	if s2 := ruleOf(t, sent, "s2"); len(s2.SourceCountries) != 0 || s2.SourceNot {
		t.Fatalf("s2 = %s", describe(s2))
	}
	if got := tableCodes(sent); got != "CN" {
		t.Fatalf("table = %s", got)
	}
	wantVerdicts(t, sent, 2, map[string]string{"1.0.0.9": "default", "8.8.8.8": "default", "9.9.9.9": "block"})
}

// The test tool judges the form the node is sent: exact addresses on a node
// that takes the table, the expanded ranges on one that does not.
func TestTest_JudgesTheFormTheNodeIsSent(t *testing.T) {
	ah := newAdminHarness(t)
	ah.mmdb(map[string]string{"1.0.0.0/24": "CN", "2a00:1::/64": "CN"})
	ah.sourceRule(allowCN(1))
	ah.publishNow()
	hit := func() (string, string) {
		t.Helper()
		res, err := ah.admin.Test(ah.ctx, TestInput{Target: "example.com", Port: 443, Network: "tcp", PanelID: 9, InboundNodeID: 1, SourceIP: "2a00:1::5"})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(res.Steps, func(s TestStep) bool { return s.Result == "hit" })
		if i < 0 {
			return res.Verdict, ""
		}
		return res.Verdict, res.Steps[i].Entry
	}
	if verdict, _ := hit(); verdict != "block" {
		t.Fatalf("older node: %s", verdict)
	}
	ah.admin.Agents = agentList{{PanelID: 9, ObservedCapabilities: capable}}
	if verdict, _ := hit(); verdict != "default" {
		t.Fatalf("capable node: %s", verdict)
	}
}

// A plain deny of ranges is source_cidrs for every node; everything that uses a
// new field writes its ranges in source_extra_cidrs, which an agent that does
// not know the fields reads as a rule with no source and refuses.
func TestSourceCountries_NewStyleRulesNeverCarrySourceCIDRs(t *testing.T) {
	h := newHarness(t)
	h.mmdb(cnAndUS())
	a := allowCN(1)
	a.CIDRs = []string{"203.0.113.0/24"}
	h.sourceRule(a)
	h.sourceRule(domain.DestSourceRule{NodeID: 2, Countries: []string{"US"}, CIDRs: []string{"198.51.100.0/24"}})
	h.publishNow()
	p := h.compile(base1(), capable...).Policy
	valid(t, p)
	for _, r := range p.Rules {
		if len(r.SourceCIDRs) != 0 || len(r.SourceExtraCIDRs) != 1 {
			t.Errorf("%s = %s", r.ID, describe(r))
		}
	}
	if u := usageOf(p); u.SourceCIDRs != 2 {
		t.Fatalf("source_cidrs = %d, want the two extra ranges", u.SourceCIDRs)
	}
	// A kept last known good keeps the spelling.
	h.observe(applied(protocol.PolicyDigest(p)), capable...)
	smtpPolicy(h, "new")
	h.publishNow()
	h.observe(rejected(h.compile(base1(), capable...).Digest), capable...)
	kept := h.compile(base1(), capable...).Policy
	if protocol.PolicyDigest(kept) != protocol.PolicyDigest(p) {
		t.Fatalf("kept %+v, want %+v", kept.Rules, p.Rules)
	}
}

// A node that lost the capability can leave its server over the limit of the
// expanded form. That server already keeps its last known good; the rest of the
// fleet must still be able to publish. What would make it worse is refused.
func TestSourceLimits_AServerAlreadyOverDoesNotBlockUnrelatedChanges(t *testing.T) {
	ah := newAdminHarness(t)
	h := ah.harness
	productionRules(h)
	both := map[int64]int64{1: 9, 2: 9, 3: 10, 4: 9}
	h.servers(both, map[int64][]string{9: capable, 10: capable})
	h.publishNow()
	h.servers(both, map[int64][]string{9: older, 10: capable})
	ah.clock.Advance(2 * budgetTTL)

	unrelated := &domain.DestPolicy{Name: "smtp", Action: domain.DestActionBlock, State: domain.DestStateOn, Scope: domain.DestScopeAll,
		Inline: domain.DestPolicyInline{Ports: "25"}}
	if err := ah.admin.CheckBudget(h.ctx, unrelated); err != nil {
		t.Fatalf("saving an unrelated policy: %v", err)
	}
	smtpPolicy(h, "new")
	h.publishNow()

	// A third distinct set on the server that is over makes it worse.
	worse := &domain.DestSourceRule{NodeID: 2, Countries: []string{"CN"}, CIDRs: []string{"203.0.113.0/24"}, State: domain.DestStateOn}
	var verr *ValidationError
	if err := ah.admin.CheckSourceRuleBudget(h.ctx, worse); !errors.As(err, &verr) || verr.Server != "server-9" || verr.Kind != "source_cidrs" {
		t.Fatalf("saving it = %v", err)
	}
	h.sourceRule(*worse)
	_, err := h.svc.Publish(h.ctx)
	var refused *PublishRefusedError
	if !errors.As(err, &refused) || refused.Detail.Server != "server-9" {
		t.Fatalf("publishing it = %v", err)
	}
	b, err := ah.admin.Budget(h.ctx, nil)
	if err != nil || b.SourceCIDRs.Server != "server-9" {
		t.Fatalf("budget = %+v, %v", b, err)
	}
}

// A tunnel listener takes its landing's rule onto the server it is on, which
// nothing publishes or saves: it is refused where the listener is made.
func TestCheckTunnelListeners_RefusesWhatPutsAServerOver(t *testing.T) {
	h := newHarness(t)
	productionRules(h)
	h.servers(productionInbounds, map[int64][]string{9: older, 10: older, 11: older})
	h.publishNow()

	err := h.svc.CheckTunnelListeners(h.ctx, 4, []int64{9})
	var coded *domain.CodedValidationError
	if !errors.As(err, &coded) || coded.Code != CodePolicyOverLimit || coded.Params["server"] != "server-9" || coded.Params["kind"] != "source_cidrs" {
		t.Fatalf("an allow-only landing's listener on a server that denies the same country = %v", err)
	}
	// The same landing's listener on its own server adds no set, and a landing
	// without a rule adds nothing anywhere.
	if err := h.svc.CheckTunnelListeners(h.ctx, 4, []int64{11}); err != nil {
		t.Fatalf("its own server: %v", err)
	}
	if err := h.svc.CheckTunnelListeners(h.ctx, 99, []int64{9, 11}); err != nil {
		t.Fatalf("no rule: %v", err)
	}
	// A node that takes the table has room for both.
	h.servers(productionInbounds, map[int64][]string{9: capable, 10: capable, 11: capable})
	if err := h.svc.CheckTunnelListeners(h.ctx, 4, []int64{9}); err != nil {
		t.Fatalf("capable: %v", err)
	}
}

// The last known good has no rule for a listener made since: while the node
// runs it, that listener accepts every source, and the status says so by name.
func TestFallback_OverLimitNamesTheInboundsLeftUnrestricted(t *testing.T) {
	h := newHarness(t)
	productionRules(h)
	h.servers(productionInbounds, map[int64][]string{9: older, 10: older, 11: older})
	h.publishNow()
	f := fleet{panelID: 9, nodes: []*domain.Node{node(1, goodSniffing)}, users: []int64{10}}
	h.observe(applied(h.compile(f, older...).Digest), older...)
	child := node(20, goodSniffing)
	child.PanelID, child.ParentNodeID, child.DisplayName = 9, 4, "landing via server 9"
	f.nodes = append(f.nodes, child)
	res := h.compile(f, older...)
	var over domain.DestPublishError
	if err := json.Unmarshal([]byte(h.meta().OverLimit), &over); err != nil {
		t.Fatalf("state = %+v: %v", h.meta(), err)
	}
	if !slices.Equal(over.Unrestricted, []string{"landing via server 9"}) {
		t.Fatalf("unrestricted = %v", over.Unrestricted)
	}
	i := slices.IndexFunc(res.Issues, func(i domain.NodeAgentIssue) bool { return i.Code == IssueOverLimit })
	if i < 0 || !strings.Contains(res.Issues[i].Detail, "unrestricted") || !strings.Contains(res.Issues[i].Detail, "landing via server 9") {
		t.Fatalf("issues = %+v", res.Issues)
	}
}

// A tunnel listener takes its landing's rule; the trace says so as the node does.
func TestTest_AListenerTakesItsLandingsSourceRule(t *testing.T) {
	ah := newAdminHarness(t)
	ah.sourceRule(domain.DestSourceRule{NodeID: 4, CIDRs: []string{"203.0.113.0/24"}})
	ah.publishNow()
	child := node(20, goodSniffing)
	child.PanelID, child.ParentNodeID = 9, 4
	ah.admin.Desired = fakeDesired{snap: fleet{nodes: []*domain.Node{child}, users: []int64{10}}.snapshot()}
	res, err := ah.admin.Test(ah.ctx, TestInput{Target: "example.com", Port: 443, Network: "tcp", PanelID: 9, InboundNodeID: 20, SourceIP: "203.0.113.5"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != "block" {
		t.Fatalf("verdict = %q: %+v", res.Verdict, res.Steps)
	}
}
