package destpolicy

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/KazuhaHub/passwall-protocol/protocol"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/destlist"
)

// An allow-only source rule lets in the selected countries and ranges and
// refuses every other address. It travels as the deny rule of everything else,
// so the node needs to know nothing new.

func (h *harness) sourceRule(r domain.DestSourceRule) {
	h.t.Helper()
	if r.State == "" {
		r.State = domain.DestStateOn
	}
	if err := h.repos.SourceRules.Upsert(h.ctx, &r, nil); err != nil {
		h.t.Fatal(err)
	}
}

func allowCN(node int64) domain.DestSourceRule {
	return domain.DestSourceRule{NodeID: node, Mode: domain.DestSourceAllow, Countries: []string{"CN"}}
}

func cnAndUS() map[string]string {
	return map[string]string{"1.0.0.0/24": "CN", "2400::/32": "CN", "8.8.8.0/24": "US", "2a01::/64": "IS"}
}

// verdict is what the node does with a connection from ip to inbound node.
func verdict(p *protocol.DestinationPolicy, node int64, ip string) string {
	return string(protocol.MatchDestination(p, protocol.MatchInput{
		Target: "example.com", Port: 443, Network: "tcp", Source: ip, Inbound: protocol.NewListenerKey(node),
	}).Verdict)
}

func wantVerdicts(t *testing.T, p *protocol.DestinationPolicy, node int64, want map[string]string) {
	t.Helper()
	for ip, v := range want {
		if got := verdict(p, node, ip); got != v {
			t.Errorf("inbound %d from %s = %q, want %q", node, ip, got, v)
		}
	}
}

func TestSourceAllow_RefusesEveryAddressOutsideTheSelection(t *testing.T) {
	h := newHarness(t)
	h.mmdb(cnAndUS())
	r := allowCN(1)
	r.CIDRs = []string{"203.0.113.0/24"}
	h.sourceRule(r)
	h.publishNow()
	res := h.compile(base1())
	if err := protocol.ValidateDestinationPolicy(res.Policy); err != nil {
		t.Fatal(err)
	}
	wantVerdicts(t, res.Policy, 1, map[string]string{
		"1.0.0.9": "default", "2400::9": "default", "203.0.113.9": "default",
		"8.8.8.8":      "block", // another country
		"198.51.100.1": "block", // no country in the database
		"10.0.0.1":     "block",
		"2a00::1":      "block",
	})
	wantVerdicts(t, res.Policy, 2, map[string]string{"8.8.8.8": "default"})
}

func TestSourceAllow_InboundsShareARuleOnlyInTheSameMode(t *testing.T) {
	h := newHarness(t)
	h.mmdb(cnAndUS())
	h.sourceRule(domain.DestSourceRule{NodeID: 1, Countries: []string{"CN"}})
	h.sourceRule(allowCN(2))
	h.sourceRule(allowCN(3))
	h.publishNow()
	f := fleet{panelID: 9, nodes: []*domain.Node{node(1, goodSniffing), node(2, goodSniffing), node(3, goodSniffing)}}
	res := h.compile(f)
	if got := joinIDs(ruleIDs(res.Policy)); got != "s1,s2" {
		t.Fatalf("rules = %s, want s1,s2", got)
	}
	wantVerdicts(t, res.Policy, 1, map[string]string{"1.0.0.9": "block", "8.8.8.8": "default"})
	for _, n := range []int64{2, 3} {
		wantVerdicts(t, res.Policy, n, map[string]string{"1.0.0.9": "default", "8.8.8.8": "block"})
	}
}

func TestSourceAllow_ReportOnlyRecordsAndRefusesNothing(t *testing.T) {
	h := newHarness(t)
	h.mmdb(cnAndUS())
	r := allowCN(1)
	r.State = domain.DestStateReport
	h.sourceRule(r)
	h.publishNow()
	wantVerdicts(t, h.compile(base1()).Policy, 1, map[string]string{"1.0.0.9": "default", "8.8.8.8": "observe"})
}

func TestSourceAllow_FollowsTheGeoIPDatabase(t *testing.T) {
	h := newHarness(t)
	h.mmdb(cnAndUS())
	h.sourceRule(allowCN(1))
	h.publishNow()
	wantVerdicts(t, h.compile(base1()).Policy, 1, map[string]string{"9.9.9.9": "block"})
	h.mmdb(map[string]string{"1.0.0.0/24": "CN", "9.9.9.0/24": "CN"})
	sum, err := h.lists.Countries.DatabaseSHA256(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.repos.State.ReconcileGeoIP(h.ctx, sum, true); err != nil {
		t.Fatal(err)
	}
	h.publishNow()
	wantVerdicts(t, h.compile(base1()).Policy, 1, map[string]string{"9.9.9.9": "default", "8.8.8.8": "block"})
}

func TestSourceAllow_ALandingsRuleCoversItsTunnelListener(t *testing.T) {
	h := newHarness(t)
	h.mmdb(cnAndUS())
	h.sourceRule(allowCN(1)) // the landing, on another server
	h.publishNow()
	child := node(5, goodSniffing)
	child.ParentNodeID = 1
	if !child.IsTunnelChild() {
		t.Fatal("setup: not a tunnel listener")
	}
	res := h.compile(fleet{panelID: 9, nodes: []*domain.Node{child, node(6, goodSniffing)}})
	wantVerdicts(t, res.Policy, 5, map[string]string{"1.0.0.9": "default", "8.8.8.8": "block"})
	wantVerdicts(t, res.Policy, 6, map[string]string{"8.8.8.8": "default"})
}

// What cannot be expanded is not guessed at. Compiling only the ranges that are
// left would lock out the very countries that were allowed, so the whole rule is
// left out, and says why.
func TestSourceAllow_ASelectionThatCannotBeResolvedIsSkippedWholeAndSaysSo(t *testing.T) {
	everything := domain.DestSourceRule{NodeID: 1, Mode: domain.DestSourceAllow, CIDRs: []string{"0.0.0.0/0", "::/0"}}
	withRange := allowCN(1)
	withRange.CIDRs = []string{"203.0.113.0/24"}
	unknownCountry := withRange
	unknownCountry.Countries = []string{"AQ"}
	for _, c := range []struct {
		name string
		geo  bool
		rule domain.DestSourceRule
		note string
	}{
		{"no database", false, allowCN(1), "geoip_unavailable"},
		{"no database, with a range", false, withRange, "geoip_unavailable"},
		{"nothing selected", true, domain.DestSourceRule{NodeID: 1, Mode: domain.DestSourceAllow}, "empty"},
		{"a country the database does not hold", true, unknownCountry, "empty"},
		{"a country with only fragments of IPv6 subnets", true, domain.DestSourceRule{NodeID: 1, Mode: domain.DestSourceAllow, Countries: []string{"IS"}}, "empty"},
		{"every address selected", true, everything, "allows_all"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			if c.geo {
				h.mmdb(cnAndUS())
			}
			h.sourceRule(c.rule)
			h.publishNow()
			if res := h.compile(base1()); res.Policy != nil {
				t.Fatalf("compiled to %+v", ruleIDs(res.Policy))
			}
			info, err := h.svc.Info(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if info.SourceNotes[1] != c.note || info.GeoIPUnavailable != (c.note == "geoip_unavailable") {
				t.Fatalf("note = %q (geoip unavailable %v), want %q", info.SourceNotes[1], info.GeoIPUnavailable, c.note)
			}
		})
	}
}

// A snapshot published before the mode existed says nothing about it: it is a
// deny. A deny is still written the way it always was.
func TestSourceAllow_ASnapshotWithoutAModeDenies(t *testing.T) {
	h := newHarness(t)
	h.mmdb(cnAndUS())
	doc, err := parseSnapshotDoc([]byte(fmt.Sprintf(`{"v":%d,"generation":1,"lists":[],"policies":[],"exempt":[],"sources":[{"node":1,"countries":["CN"]}]}`, snapshotFormatVersion)))
	if err != nil {
		t.Fatal(err)
	}
	b, err := h.svc.buildBase(h.ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.sources) != 1 || !slices.Equal(b.sources[0].cidrs, []string{"1.0.0.0/24", "2400::/32"}) {
		t.Fatalf("sources = %+v", b.sources)
	}
	written := newSnapshotDoc(&domain.DestDefinitions{SourceRules: []*domain.DestSourceRule{
		{NodeID: 1, Mode: domain.DestSourceDeny, Countries: []string{"CN"}, State: domain.DestStateOn},
		{NodeID: 2, Mode: domain.DestSourceAllow, Countries: []string{"CN"}, State: domain.DestStateOn},
	}}, nil, h.clock.Now())
	body, err := json.Marshal(written.Sources)
	if err != nil {
		t.Fatal(err)
	}
	if want := `[{"node":1,"countries":["CN"]},{"node":2,"mode":"allow","countries":["CN"]}]`; string(body) != want {
		t.Fatalf("sources = %s, want %s", body, want)
	}
}

// ---- saving ----

func TestPrepareSourceRule_AllowRefusesASelectionThatWouldNotWork(t *testing.T) {
	ah := newAdminHarness(t)
	allow := func(state domain.DestState, countries, cidrs []string) (*domain.DestSourceRule, error) {
		return ah.admin.PrepareSourceRule(ah.ctx, 1, SourceRuleInput{Mode: domain.DestSourceAllow, Countries: countries, CIDRs: cidrs, State: state})
	}
	for _, st := range []domain.DestState{domain.DestStateOn, domain.DestStateReport} {
		if _, err := allow(st, []string{"CN"}, []string{"203.0.113.0/24"}); !errors.Is(err, destlist.ErrGeoIPUnavailable) {
			t.Fatalf("%s without a database: %v", st, err)
		}
		if _, err := allow(st, nil, nil); validationCode(t, err).Field != "countries" {
			t.Fatalf("%s with nothing selected: %v", st, err)
		}
	}
	if _, err := allow(domain.DestStateOn, nil, []string{"203.0.113.0/24"}); err != nil {
		t.Fatalf("ranges alone need no database: %v", err)
	}
	// Off deploys nothing, so a draft may be kept.
	if r, err := allow(domain.DestStateOff, []string{"CN"}, nil); err != nil || r.Mode != domain.DestSourceAllow {
		t.Fatalf("off = (%+v, %v)", r, err)
	}

	ah.mmdb(cnAndUS())
	if r, err := allow(domain.DestStateOn, []string{"cn"}, nil); err != nil || r.Mode != domain.DestSourceAllow {
		t.Fatalf("with a database = (%+v, %v)", r, err)
	}
	if v := validationCode(t, func() error {
		_, err := allow(domain.DestStateOn, []string{"AQ"}, []string{"203.0.113.0/24"})
		return err
	}()); v.Code != CodeSourceRuleInvalid || v.Field != "countries" {
		t.Fatalf("a country without addresses: %+v", v)
	}
	if v := validationCode(t, func() error {
		_, err := ah.admin.PrepareSourceRule(ah.ctx, 1, SourceRuleInput{Mode: "only", State: domain.DestStateOff})
		return err
	}()); v.Code != CodeSourceRuleInvalid || v.Field != "mode" {
		t.Fatalf("an unknown mode: %+v", v)
	}
	if r, err := ah.admin.PrepareSourceRule(ah.ctx, 1, SourceRuleInput{State: domain.DestStateOff}); err != nil || r.Mode != domain.DestSourceDeny {
		t.Fatalf("no mode = (%+v, %v), want deny", r, err)
	}
}

// Every address of a /8 seen as single hosts, one in two: many ranges.
func manyRanges(n int) []string {
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, fmt.Sprintf("10.%d.%d.%d/32", i>>15&255, i>>7&255, i<<1&255))
	}
	slices.Sort(out)
	return out
}

func TestCheckSourceRuleBudget(t *testing.T) {
	ah := newAdminHarness(t)
	big := &domain.DestSourceRule{NodeID: 1, CIDRs: manyRanges(40000), State: domain.DestStateOn}
	if err := ah.admin.CheckSourceRuleBudget(ah.ctx, big); err != nil {
		t.Fatalf("40000 ranges: %v", err)
	}
	ah.sourceRule(*big)
	// Replacing the inbound's own rule does not count it twice.
	if err := ah.admin.CheckSourceRuleBudget(ah.ctx, big); err != nil {
		t.Fatalf("the same rule again: %v", err)
	}
	other := &domain.DestSourceRule{NodeID: 2, Mode: domain.DestSourceAllow, CIDRs: manyRanges(30000), State: domain.DestStateOn}
	if v := validationCode(t, ah.admin.CheckSourceRuleBudget(ah.ctx, other)); v.Code != CodePolicyOverLimit || v.Kind != "source_cidrs" || v.Limit != protocol.MaxPolicySourceCIDRs {
		t.Fatalf("over the limit = %+v", v)
	}
	// Turning a rule off is always possible.
	off := *other
	off.State = domain.DestStateOff
	if err := ah.admin.CheckSourceRuleBudget(ah.ctx, &off); err != nil {
		t.Fatalf("off: %v", err)
	}
}

func TestTest_AnAllowOnlyRuleIsNamedAsOne(t *testing.T) {
	ah := newAdminHarness(t)
	ah.mmdb(cnAndUS())
	ah.sourceRule(allowCN(1))
	ah.sourceRule(domain.DestSourceRule{NodeID: 2, Countries: []string{"US"}})
	ah.publishNow()
	source := func(inbound int64) TestStep {
		t.Helper()
		res, err := ah.admin.Test(ah.ctx, TestInput{Target: "example.com", Port: 443, Network: "tcp", PanelID: 9, InboundNodeID: inbound, SourceIP: "8.8.8.8"})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(res.Steps, func(s TestStep) bool { return s.Result == "hit" })
		if res.Verdict != "block" || i < 0 || res.Steps[i].Kind != "source" {
			t.Fatalf("inbound %d = %+v", inbound, res)
		}
		return res.Steps[i]
	}
	if s := source(1); s.SourceMode != domain.DestSourceAllow || s.NodeID != 1 {
		t.Fatalf("allow-only step = %+v", s)
	}
	if s := source(2); s.SourceMode != domain.DestSourceDeny || s.NodeID != 2 {
		t.Fatalf("deny step = %+v", s)
	}
}

// ---- the last-known-good fallback ----

// fallBack changes the definitions, has the node refuse the result, and returns
// what it is sent instead.
func fallBack(t *testing.T, before []domain.DestSourceRule, after []domain.DestSourceRule) (lkg, sent *protocol.DestinationPolicy) {
	t.Helper()
	h := newHarness(t)
	h.mmdb(cnAndUS())
	for _, r := range before {
		h.sourceRule(r)
	}
	h.publishNow()
	first := h.compile(base1())
	h.observe(applied(first.Digest))
	for _, r := range after {
		h.sourceRule(r)
	}
	smtpPolicy(h, "new")
	h.publishNow()
	h.observe(rejected(h.compile(base1()).Digest))
	return first.Policy, h.compile(base1()).Policy
}

// The last known good may only refuse what the definitions refuse now: a rule
// that changed mode would otherwise keep out exactly the sources it was changed
// to let in.
func TestFallback_AChangedModeNeverKeepsOutWhoIsAllowedNow(t *testing.T) {
	denyCN := domain.DestSourceRule{NodeID: 1, Countries: []string{"CN"}}
	for name, c := range map[string][2]domain.DestSourceRule{
		"deny to allow": {denyCN, allowCN(1)},
		"allow to deny": {allowCN(1), denyCN},
	} {
		t.Run(name, func(t *testing.T) {
			if _, sent := fallBack(t, []domain.DestSourceRule{c[0]}, []domain.DestSourceRule{c[1]}); sent != nil {
				t.Fatalf("still sent %+v", sent.Rules)
			}
		})
	}
}

func TestFallback_AnUnchangedAllowRuleIsKeptAsItWas(t *testing.T) {
	lkg, sent := fallBack(t, []domain.DestSourceRule{allowCN(1), allowCN(2)}, nil)
	if protocol.PolicyDigest(sent) != protocol.PolicyDigest(lkg) {
		t.Fatalf("sent %v, want the last known good %v", ruleIDs(sent), ruleIDs(lkg))
	}
}

// Inbounds that shared a rule when it applied can have different ones now: each
// keeps only what its own rule still refuses.
func TestFallback_ASharedRuleSplitsWhenItsInboundsPartWays(t *testing.T) {
	wider := allowCN(2)
	wider.Countries = []string{"CN", "US"}
	_, sent := fallBack(t, []domain.DestSourceRule{allowCN(1), allowCN(2)}, []domain.DestSourceRule{wider})
	if got := strings.Join(ruleIDs(sent), ","); got != "s1,s2" {
		t.Fatalf("rules = %s, want s1,s2", got)
	}
	if err := protocol.ValidateDestinationPolicy(sent); err != nil {
		t.Fatal(err)
	}
	wantVerdicts(t, sent, 1, map[string]string{"1.0.0.9": "default", "8.8.8.8": "block"})
	wantVerdicts(t, sent, 2, map[string]string{"1.0.0.9": "default", "8.8.8.8": "default", "9.9.9.9": "block"})
}

// Splitting a rule repeats its ranges. When that no longer fits the limit, the
// inbounds keep one rule with what all of them refuse: sending no policy at all
// would take every unrelated rule with it.
func TestFallback_ASplitThatWouldPassTheLimitKeepsTheSharedRule(t *testing.T) {
	big := manyRanges(35000)
	allow := func(node int64, cidrs ...string) domain.DestSourceRule {
		return domain.DestSourceRule{NodeID: node, Mode: domain.DestSourceAllow, CIDRs: cidrs}
	}
	lkg, sent := fallBack(t, []domain.DestSourceRule{allow(1, big...), allow(2, big...)}, []domain.DestSourceRule{allow(2, "203.0.113.0/24")})
	if n := len(lkg.Rules[0].SourceCIDRs); 2*n <= protocol.MaxPolicySourceCIDRs {
		t.Fatalf("setup: %d ranges fit twice", n)
	}
	if got := strings.Join(ruleIDs(sent), ","); got != "s1" {
		t.Fatalf("rules = %q, want s1", got)
	}
	wantVerdicts(t, sent, 1, map[string]string{"10.0.0.0": "default", "8.8.8.8": "block"})
	wantVerdicts(t, sent, 2, map[string]string{"10.0.0.0": "default", "203.0.113.9": "default", "8.8.8.8": "block"})
}

func TestTrimSourceRule_StaysWithinItsRoom(t *testing.T) {
	r := protocol.DestinationRule{ID: "s1", Action: protocol.RuleBlock, Inbounds: listenerKeys(1, 2), SourceCIDRs: []string{"1.0.0.0/24", "2.0.0.0/24", "3.0.0.0/24"}}
	b := &base{sources: []baseSource{
		{nodes: []int64{1}, cidrs: []string{"1.0.0.0/25", "1.0.0.128/26", "1.0.0.192/27"}},
		{nodes: []int64{2}, cidrs: r.SourceCIDRs},
	}}
	v := nodeView{nodeIDs: map[int64]bool{1: true, 2: true}}
	names := newRuleNames([]protocol.DestinationRule{r})
	// Room for the split.
	spare := 3
	if got := b.trimSourceRule(v, r, nil, 1, names, &spare); len(got) != 2 || spare != 0 {
		t.Fatalf("with room = %+v, spare %d", got, spare)
	}
	// No room, and nothing both refuse.
	b.sources[1].cidrs = []string{"2.0.0.0/25", "2.0.0.128/26"}
	spare = 0
	got := b.trimSourceRule(v, r, nil, 1, newRuleNames([]protocol.DestinationRule{r}), &spare)
	if len(got) != 1 || !slices.Equal(got[0].Inbounds, listenerKeys(1)) || len(got[0].SourceCIDRs) != 3 || spare != 0 {
		t.Fatalf("without room = %+v, spare %d", got, spare)
	}
}

// A tunnel listener that moved to another landing takes a rule named after that
// landing, which may already have one in the policy.
func TestTrimSourceRules_NamesStayUniqueWhenAListenerChangesItsLanding(t *testing.T) {
	cidrs := []string{"1.0.0.0/24"}
	lkg := []protocol.DestinationRule{
		{ID: "s1", Action: protocol.RuleBlock, Inbounds: listenerKeys(5, 6), SourceCIDRs: cidrs},
		{ID: "s2", Action: protocol.RuleBlock, Inbounds: listenerKeys(7), SourceCIDRs: []string{"1.0.0.0/16"}},
	}
	b := &base{sources: []baseSource{{nodes: []int64{1}, cidrs: cidrs}, {nodes: []int64{2}, cidrs: []string{"1.0.0.0/16"}}}}
	v := nodeView{
		nodeIDs: map[int64]bool{5: true, 6: true, 7: true},
		parents: map[int64]int64{5: 1, 6: 2, 7: 2}, // 6 was a listener of landing 1
	}
	names, spare := newRuleNames(lkg), 100
	seen := map[string]bool{}
	var inbounds int
	for i, r := range lkg {
		for _, x := range b.trimSourceRule(v, r, nil, int64(i+1), names, &spare) {
			if seen[x.ID] {
				t.Errorf("two rules are called %s", x.ID)
			}
			seen[x.ID] = true
			inbounds += len(x.Inbounds)
		}
	}
	if inbounds != 3 || !seen["s1"] || !seen["s2"] {
		t.Fatalf("rules = %v over %d inbounds", seen, inbounds)
	}
}

func listenerKeys(ids ...int64) []protocol.ListenerKey {
	var out []protocol.ListenerKey
	for _, id := range ids {
		out = append(out, protocol.NewListenerKey(id))
	}
	return out
}

func TestStatus_SaysWhenASourceRuleComesToNoAddress(t *testing.T) {
	ah := newAdminHarness(t)
	ah.mmdb(cnAndUS())
	gone := allowCN(1)
	gone.Countries = []string{"AQ"}
	ah.sourceRule(gone)
	ah.publishNow()
	st, err := ah.admin.Status(ah.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n := nodeOf(t, st, 9); !n.SourceRulesEmpty || n.GeoIPUnavailable {
		t.Fatalf("node = %+v", n)
	}
	if n := nodeOf(t, st, 10); n.SourceRulesEmpty {
		t.Fatalf("another server = %+v", n)
	}
}

// A small part has room of its own: merging it in would leave the inbounds that
// share the large ranges with next to nothing.
func TestTrimSourceRule_ASmallPartDoesNotLoosenTheLargeOnes(t *testing.T) {
	r := protocol.DestinationRule{ID: "s1", Action: protocol.RuleBlock, Inbounds: listenerKeys(1, 2, 3), SourceCIDRs: []string{"1.0.0.0/24", "3.0.0.0/24", "5.0.0.0/24", "7.0.0.0/24"}}
	b := &base{sources: []baseSource{
		{nodes: []int64{1}, cidrs: r.SourceCIDRs},
		{nodes: []int64{2}, cidrs: r.SourceCIDRs[:3]},
		{nodes: []int64{3}, cidrs: r.SourceCIDRs[3:]},
	}}
	v := nodeView{nodeIDs: map[int64]bool{1: true, 2: true, 3: true}}
	spare := 0
	got := b.trimSourceRule(v, r, nil, 1, newRuleNames([]protocol.DestinationRule{r}), &spare)
	if len(got) != 2 || spare != 0 ||
		got[0].ID != "s1" || !slices.Equal(got[0].Inbounds, listenerKeys(1, 2)) || !slices.Equal(got[0].SourceCIDRs, r.SourceCIDRs[:3]) ||
		got[1].ID != "s3" || !slices.Equal(got[1].Inbounds, listenerKeys(3)) || !slices.Equal(got[1].SourceCIDRs, r.SourceCIDRs[3:]) {
		t.Fatalf("rules = %+v, spare %d", got, spare)
	}
}
