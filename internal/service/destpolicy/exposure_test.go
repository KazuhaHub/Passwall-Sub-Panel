package destpolicy

import (
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"testing"

	"github.com/KazuhaHub/passwall-protocol/protocol"
	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// A server over a limit keeps its last known good, so an enforced source rule
// it did not have there is an inbound left open. Nothing that would do that is
// accepted, whether or not it grows a figure; everything else is.

var exposureInbounds = map[int64]int64{1: 9, 2: 9, 3: 10, 4: 9, 5: 9}

// overServer is server 9 denying CN on two inbounds and allowing only CN on a
// third, published while its node took the table and then downgraded. Inbound 5
// is on it too, with extra as its rule.
func overServer(t *testing.T, extra *domain.DestSourceRule) *adminHarness {
	t.Helper()
	ah := newAdminHarness(t)
	productionRules(ah.harness)
	if extra != nil {
		ah.sourceRule(*extra)
	}
	ah.servers(exposureInbounds, map[int64][]string{9: capable, 10: capable})
	ah.publishNow()
	ah.servers(exposureInbounds, map[int64][]string{9: older, 10: capable})
	ah.clock.Advance(2 * budgetTTL)
	return ah
}

// judged is what saving rule and then publishing it answer.
func judged(t *testing.T, ah *adminHarness, rule domain.DestSourceRule) (save, publish error) {
	t.Helper()
	save = ah.admin.CheckSourceRuleBudget(ah.ctx, &rule)
	ah.sourceRule(rule)
	_, publish = ah.svc.Publish(ah.ctx)
	return save, publish
}

func overRefusal(t *testing.T, what string, save, publish error) {
	t.Helper()
	var verr *ValidationError
	if !errors.As(save, &verr) || verr.Code != CodePolicyOverLimit || verr.Server != "server-9" {
		t.Errorf("%s: save = %v", what, save)
	}
	var refused *PublishRefusedError
	if !errors.As(publish, &refused) || refused.Detail.Server != "server-9" {
		t.Errorf("%s: publish = %v", what, publish)
	}
}

func on(node int64, countries ...string) domain.DestSourceRule {
	return domain.DestSourceRule{NodeID: node, Countries: countries, State: domain.DestStateOn}
}

func TestExposure_AnOverServerTakesNoNewEnforcedRule(t *testing.T) {
	report, enforced := allowCN(5), allowCN(5)
	report.State, enforced.State = domain.DestStateReport, domain.DestStateOn
	for name, c := range map[string]struct {
		before *domain.DestSourceRule
		change domain.DestSourceRule
	}{
		"the same set on another inbound": {nil, on(5, "CN")},
		"report to on":                    {&report, enforced},
		"a changed definition":            {nil, domain.DestSourceRule{NodeID: 1, CIDRs: []string{"203.0.113.0/24"}, State: domain.DestStateOn}},
	} {
		t.Run(name, func(t *testing.T) {
			save, publish := judged(t, overServer(t, c.before), c.change)
			overRefusal(t, name, save, publish)
		})
	}
}

func TestExposure_AnOverServerAllowsWhatOpensNothing(t *testing.T) {
	off, report := on(1, "CN"), on(2, "CN")
	off.State, report.State = domain.DestStateOff, domain.DestStateReport
	for name, change := range map[string]domain.DestSourceRule{
		"switched off":             off,
		"switched to report":       report,
		"a report rule added":      {NodeID: 5, CIDRs: []string{"203.0.113.0/24"}, State: domain.DestStateReport},
		"a rule on another server": on(3, "CN"),
		"saved as it is":           on(1, "CN"),
	} {
		t.Run(name, func(t *testing.T) {
			save, publish := judged(t, overServer(t, nil), change)
			if save != nil || publish != nil {
				t.Errorf("save = %v, publish = %v", save, publish)
			}
		})
	}
}

// A report rule is shed before the server is over, so it does not make the
// server "already over": enforcing it is what puts it over.
func TestExposure_AReportRuleDoesNotCountAsAlreadyOver(t *testing.T) {
	h := newHarness(t)
	h.mmdb(manyCountryNets(35000))
	h.sourceRule(on(1, "CN"))
	r := allowCN(4)
	r.State = domain.DestStateReport
	h.sourceRule(r)
	child := map[int64]int64{1: 9, 4: 11}
	h.servers(child, map[int64][]string{9: older, 11: older})
	listener := node(20, goodSniffing)
	listener.PanelID, listener.ParentNodeID = 9, 4
	h.svc.nodes = append(h.svc.nodes.(serverList), listener)
	h.publishNow()

	h.sourceRule(allowCN(4))
	_, err := h.svc.Publish(h.ctx)
	var refused *PublishRefusedError
	if !errors.As(err, &refused) || refused.Detail.Server != "server-9" {
		t.Fatalf("enforcing it = %v", err)
	}
}

// Whatever is accepted, every inbound an enforced rule covers is covered by the
// policy its node runs, or was not covered before.
func TestExposure_NothingAcceptedUncoversAnInbound(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	rules := func() domain.DestSourceRule {
		r := domain.DestSourceRule{NodeID: []int64{1, 2, 4, 5}[rng.Intn(4)]}
		r.State = []domain.DestState{domain.DestStateOn, domain.DestStateOn, domain.DestStateReport, domain.DestStateOff}[rng.Intn(4)]
		if rng.Intn(3) == 0 {
			r.Mode = domain.DestSourceAllow
		}
		if rng.Intn(3) > 0 {
			r.Countries = []string{"CN"}
		}
		if len(r.Countries) == 0 || rng.Intn(4) == 0 {
			r.CIDRs = []string{fmt.Sprintf("203.0.%d.0/24", rng.Intn(3))}
		}
		return r
	}
	f := fleet{panelID: 9, users: []int64{10}}
	for _, id := range []int64{1, 2, 4, 5} {
		f.nodes = append(f.nodes, node(id, goodSniffing))
	}
	blocked := func(p *protocol.DestinationPolicy) map[protocol.ListenerKey]bool {
		out := map[protocol.ListenerKey]bool{}
		if p != nil {
			for _, r := range p.Rules {
				if r.ID[0] == 's' && r.Action == protocol.RuleBlock {
					for _, k := range r.Inbounds {
						out[k] = true
					}
				}
			}
		}
		return out
	}
	accepted, refused := 0, 0
	for round := range 12 {
		ah := newAdminHarness(t)
		ah.mmdb(manyCountryNets(35000))
		// Two sets the older form cannot hold together, and one rule at random.
		enforcedCN := allowCN(4)
		enforcedCN.State = domain.DestStateOn
		ah.sourceRule(on(1, "CN"))
		ah.sourceRule(enforcedCN)
		ah.sourceRule(rules())
		ah.servers(exposureInbounds, map[int64][]string{9: capable, 10: capable})
		if _, err := ah.svc.Publish(ah.ctx); err != nil {
			continue
		}
		ah.observe(applied(ah.compile(f, capable...).Digest), capable...)
		ah.servers(exposureInbounds, map[int64][]string{9: older, 10: capable})
		run := ah.compile(f, older...)
		ah.observe(applied(run.Digest), older...)
		for step := range 6 {
			ah.clock.Advance(2 * budgetTTL)
			stored := ruled(ah)
			next := rules()
			ah.sourceRule(next)
			if _, err := ah.svc.Publish(ah.ctx); err != nil {
				var over *PublishRefusedError
				if !errors.As(err, &over) {
					t.Fatal(err)
				}
				refused++
				// The definition that was refused is put back.
				back := domain.DestSourceRule{NodeID: next.NodeID, CIDRs: next.CIDRs, State: domain.DestStateOff}
				if old, ok := stored[next.NodeID]; ok {
					back = *old
				}
				ah.sourceRule(back)
				continue
			}
			accepted++
			enforced := func(rows map[int64]*domain.DestSourceRule) map[protocol.ListenerKey]bool {
				out := map[protocol.ListenerKey]bool{}
				for id, r := range rows {
					if r.State == domain.DestStateOn && slices.Contains([]int64{1, 2, 4, 5}, id) {
						out[protocol.NewListenerKey(id)] = true
					}
				}
				return out
			}
			wanted, wantedBefore := enforced(ruled(ah)), enforced(stored)
			before := blocked(run.Policy)
			run = ah.compile(f, older...)
			ah.observe(applied(run.Digest), older...)
			now := blocked(run.Policy)
			for k := range wanted {
				if !now[k] && (before[k] || !wantedBefore[k]) {
					t.Errorf("round %d step %d: %s has a rule the node does not run; changed %+v", round, step, k, next)
				}
			}
		}
	}
	if accepted < 5 || refused < 5 {
		t.Fatalf("accepted %d, refused %d: the rules do not exercise both", accepted, refused)
	}
}

// ruled is the stored source rules, by node.
func ruled(ah *adminHarness) map[int64]*domain.DestSourceRule {
	ah.t.Helper()
	rows, err := ah.repos.SourceRules.List(ah.ctx)
	if err != nil {
		ah.t.Fatal(err)
	}
	out := map[int64]*domain.DestSourceRule{}
	for _, r := range rows {
		out[r.NodeID] = r
	}
	return out
}
