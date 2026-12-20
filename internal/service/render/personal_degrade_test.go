package render

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// subRules reads the rules a rendered subscription carries: Mihomo's `rules`,
// or the sing-box route rules as JSON text (enough to look for a domain).
func subRulesText(t *testing.T, out *Output, ct domain.ClientType) string {
	t.Helper()
	if ct == domain.ClientMihomo {
		var doc struct {
			Rules []string `yaml:"rules"`
		}
		if err := yaml.Unmarshal(out.Body, &doc); err != nil {
			t.Fatal(err)
		}
		return strings.Join(doc.Rules, "\n")
	}
	var doc struct {
		Route struct {
			Rules []map[string]any `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(out.Body, &doc); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(doc.Route.Rules)
	return string(raw)
}

// A personal rule that names a line which is no longer there (here the direct
// line was hidden after the rule was saved) must not take the subscription down:
// that one line is left out, as if it had never been written, and every other
// personal rule stays.
func TestSubscriptionDropsOnlyThePersonalLineThatBroke(t *testing.T) {
	for _, ct := range []domain.ClientType{domain.ClientMihomo, domain.ClientSingBox} {
		s, node, u, _ := referenceRenderFixture(t)
		node.HideDirect = true
		u.PersonalRules = "- DOMAIN,a.example,DIRECT\n- DOMAIN,gone.example,A [直连]\n# kept\n- DOMAIN,b.example,DIRECT"
		out, err := s.RenderForUser(context.Background(), u, ct)
		if err != nil {
			t.Fatalf("%s: a broken personal line took the subscription down: %v", ct, err)
		}
		rules := subRulesText(t, out, ct)
		for _, want := range []string{"a.example", "b.example"} {
			if !strings.Contains(rules, want) {
				t.Errorf("%s: %s is gone: %s", ct, want, rules)
			}
		}
		if strings.Contains(rules, "gone.example") {
			t.Errorf("%s: the broken line is still there: %s", ct, rules)
		}
	}
}

// With node-address rules in front and an indented list, the line that breaks
// is still the one dropped.
func TestDroppingALineWorksThroughNodeRulesAndIndent(t *testing.T) {
	s, node, u, rule := referenceRenderFixture(t)
	node.HideDirect = true
	rule.DirectNodeAddresses = true
	u.PersonalRules = "  - DOMAIN,a.example,DIRECT\n  - DOMAIN,gone.example,A [直连]\n  - DOMAIN,b.example,DIRECT"
	out, err := s.RenderForUser(context.Background(), u, domain.ClientMihomo)
	if err != nil {
		t.Fatal(err)
	}
	rules := subRulesText(t, out, domain.ClientMihomo)
	if !strings.Contains(rules, "a.example") || !strings.Contains(rules, "b.example") || strings.Contains(rules, "gone.example") {
		t.Fatalf("%s", rules)
	}
}

// Personal text that is not YAML at all has no line to blame: the subscription
// renders without any personal rules, and the site rules are intact.
func TestSubscriptionWithoutPersonalRulesWhenTheirYAMLIsBroken(t *testing.T) {
	for _, ct := range []domain.ClientType{domain.ClientMihomo, domain.ClientSingBox} {
		s, _, u, _ := referenceRenderFixture(t)
		u.PersonalRules = "- DOMAIN,a.example,DIRECT\n- [oops"
		out, err := s.RenderForUser(context.Background(), u, ct)
		if err != nil {
			t.Fatalf("%s: %v", ct, err)
		}
		if rules := subRulesText(t, out, ct); strings.Contains(rules, "a.example") {
			t.Errorf("%s: personal rules were kept: %s", ct, rules)
		}
	}
}

// Site rules keep today's behaviour: an error in them still fails the render.
func TestSiteRuleErrorStillFailsTheRender(t *testing.T) {
	s, node, u, rule := referenceRenderFixture(t)
	node.HideDirect = true
	rule.Content = "- DOMAIN,x.example,A [直连]\n- MATCH,国外媒体"
	u.PersonalRules = "- DOMAIN,a.example,DIRECT"
	if _, err := s.RenderForUser(context.Background(), u, domain.ClientMihomo); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("a site-rule error was swallowed: %v", err)
	}
}

// The check a person runs before saving still reports the error: degradation
// is for what broke after saving, not for what is being typed.
func TestSaveTimeCheckStillReportsWhatDegradationWouldHide(t *testing.T) {
	s, node, u, _ := referenceRenderFixture(t)
	node.HideDirect = true
	issues, err := s.CheckPersonalRules(context.Background(), u, "- DOMAIN,gone.example,A [直连]")
	if err != nil || len(issues) == 0 || issues[0].Code != RuleErrLineUnavailable {
		t.Fatalf("%v %v", issues, err)
	}
}

// What was dropped is remembered per user for the portal (a flag set by the
// /sub render, read without rendering) and logged once, not once per cache miss.
func TestDegradationIsRecordedAndLoggedOncePerWindow(t *testing.T) {
	s, node, u, _ := referenceRenderFixture(t)
	node.HideDirect = true
	u.PersonalRules = "- DOMAIN,a.example,DIRECT\n- DOMAIN,gone.example,A [直连]"
	var logged []string
	s.degradeLog = func(msg string, args ...any) { logged = append(logged, msg) }
	now := time.Unix(1_000_000, 0)
	s.now = func() time.Time { return now }

	for i := 0; i < 3; i++ {
		if _, err := s.RenderForUser(context.Background(), u, domain.ClientMihomo); err != nil {
			t.Fatal(err)
		}
	}
	if len(logged) != 1 {
		t.Fatalf("a repeated render logged %d times", len(logged))
	}
	got := s.PersonalDegradationOf(u.ID)
	if got == nil || got.All || len(got.Lines) != 1 || got.Lines[0].Line != 2 || got.Lines[0].Code != RuleErrLineUnavailable || got.Lines[0].Client != "mihomo" {
		t.Fatalf("flag: %+v", got)
	}
	// Later the window has passed: it is said again. Saving new rules clears the flag.
	now = now.Add(degradeLogWindow + time.Second)
	_, _ = s.RenderForUser(context.Background(), u, domain.ClientMihomo)
	if len(logged) != 2 {
		t.Fatalf("after the window: %d", len(logged))
	}
	s.InvalidateUser(u.ID)
	if s.PersonalDegradationOf(u.ID) != nil {
		t.Fatal("the flag outlived the user's saved rules")
	}
	// A render that dropped nothing clears it too.
	u.PersonalRules = "- DOMAIN,a.example,DIRECT"
	_, _ = s.RenderForUser(context.Background(), u, domain.ClientMihomo)
	if s.PersonalDegradationOf(u.ID) != nil {
		t.Fatal("a clean render left the flag")
	}
}

// The portal's context says what the stored rules would lose, per client, from
// renders that drop rather than fail. Someone with no personal rules costs no
// extra render.
func TestPersonalRulesContextReportsWhatTheStoredRulesWouldLose(t *testing.T) {
	s, node, u, _ := referenceRenderFixture(t)
	got, err := s.PersonalRulesContext(context.Background(), u)
	if err != nil || got.Degraded != nil {
		t.Fatalf("no personal rules: %+v %v", got, err)
	}
	node.HideDirect = true
	u.PersonalRules = "- DOMAIN,a.example,DIRECT\n- DOMAIN,gone.example,A [直连]"
	got, err = s.PersonalRulesContext(context.Background(), u)
	if err != nil || got.Degraded == nil || got.Degraded.All || len(got.Degraded.Lines) != 2 {
		t.Fatalf("%+v %v", got.Degraded, err)
	}
	for i, client := range []string{"mihomo", "sing-box"} {
		if l := got.Degraded.Lines[i]; l.Line != 2 || l.Code != RuleErrLineUnavailable || l.Client != client {
			t.Errorf("%d: %+v", i, l)
		}
	}
	// The groups still come from the render WITHOUT personal rules.
	if len(got.Groups) != 1 {
		t.Errorf("groups %v", got.Groups)
	}
	u.PersonalRules = "- [oops"
	got, _ = s.PersonalRulesContext(context.Background(), u)
	if got.Degraded == nil || !got.Degraded.All || got.Degraded.AllCode != RuleErrYAML {
		t.Fatalf("yaml: %+v", got.Degraded)
	}
}

// stageCounts hooks the render's two stages: what is loaded from the database
// (once per render) and the body built from it (once, or twice when the
// personal rules have to be left out).
func stageCounts(s *Service) (load, body *int) {
	l, b := 0, 0
	s.stageHook = func(stage string) {
		if stage == "load" {
			l++
		} else {
			b++
		}
	}
	return &l, &b
}

// A failure with no line to blame retries only the body, without the personal
// rules: nothing is loaded a second time.
func TestRetryWithoutPersonalRulesReloadsNothing(t *testing.T) {
	s, _, u, _ := referenceRenderFixture(t)
	u.PersonalRules = "- DOMAIN,a.example,DIRECT"
	load, body := stageCounts(s)
	s.bodyFault = func(u *domain.User) error {
		if strings.TrimSpace(u.PersonalRules) != "" {
			return fmt.Errorf("something odd about the personal rules")
		}
		return nil
	}
	out, err := s.RenderForUser(context.Background(), u, domain.ClientMihomo)
	if err != nil || out == nil {
		t.Fatal(err)
	}
	if *load != 1 || *body != 2 {
		t.Fatalf("load %d, body %d", *load, *body)
	}
	if d := s.PersonalDegradationOf(u.ID); d == nil || !d.All || d.AllCode != RuleErrOther {
		t.Fatalf("%+v", d)
	}
}

type failingGroupResolver struct{}

func (failingGroupResolver) SubscriptionNodesFor(context.Context, *domain.Group) ([]*domain.Node, error) {
	return nil, fmt.Errorf("database is down")
}

// A failure while loading is nobody's personal rules: returned as it is, no
// retry, nothing flagged.
func TestLoadFailureIsNotRetriedOrBlamedOnPersonalRules(t *testing.T) {
	s, _, u, _ := referenceRenderFixture(t)
	u.PersonalRules = "- DOMAIN,a.example,DIRECT"
	s.groupSvc = failingGroupResolver{}
	load, body := stageCounts(s)
	if _, err := s.RenderForUser(context.Background(), u, domain.ClientMihomo); err == nil {
		t.Fatal("expected the load error")
	}
	if *load != 1 || *body != 0 || s.PersonalDegradationOf(u.ID) != nil {
		t.Fatalf("load %d, body %d", *load, *body)
	}
}

// A site-rule error costs one render, not two.
func TestSiteRuleErrorIsNotRetried(t *testing.T) {
	s, node, u, rule := referenceRenderFixture(t)
	node.HideDirect = true
	rule.Content = "- DOMAIN,x.example,A [直连]\n- MATCH,国外媒体"
	u.PersonalRules = "- DOMAIN,a.example,DIRECT"
	_, body := stageCounts(s)
	if _, err := s.RenderForUser(context.Background(), u, domain.ClientMihomo); err == nil {
		t.Fatal("expected an error")
	}
	if *body != 1 || s.PersonalDegradationOf(u.ID) != nil {
		t.Fatalf("body ran %d times", *body)
	}
}

// A render that started before the user's rules changed must not write its
// result back after the change cleared it.
func TestStaleRenderCannotRestoreTheFlagAfterInvalidation(t *testing.T) {
	s, node, u, _ := referenceRenderFixture(t)
	node.HideDirect = true
	u.PersonalRules = "- DOMAIN,gone.example,A [直连]"
	s.stageHook = func(stage string) {
		if stage == "load" {
			s.InvalidateUser(u.ID) // the user saved new rules while this render was running
		}
	}
	if _, err := s.RenderForUser(context.Background(), u, domain.ClientMihomo); err != nil {
		t.Fatal(err)
	}
	if d := s.PersonalDegradationOf(u.ID); d != nil {
		t.Fatalf("stale flag restored: %+v", d)
	}
}

// The log line says what happened, and a long list is cut.
func TestDegradationLogTextAndCap(t *testing.T) {
	s, _, u, _ := referenceRenderFixture(t)
	var msgs []string
	var args [][]any
	s.degradeLog = func(msg string, a ...any) { msgs = append(msgs, msg); args = append(args, a) }
	lines := make([]DroppedLine, 30)
	for i := range lines {
		lines[i] = DroppedLine{Line: i + 1, Code: RuleErrLineUnavailable, Client: "mihomo"}
	}
	s.noteDegradation(u.ID, "mihomo", &PersonalDegradation{Lines: lines}, s.cacheVersion())
	s.noteDegradation(u.ID+1, "mihomo", &PersonalDegradation{All: true, AllCode: RuleErrYAML, Lines: []DroppedLine{}}, s.cacheVersion())
	if len(msgs) != 2 || strings.Contains(msgs[0], "without them") || !strings.Contains(msgs[1], "without them") {
		t.Fatalf("%q", msgs)
	}
	dropped := fmt.Sprint(args[0])
	if strings.Contains(dropped, "mihomo:21:") || !strings.Contains(dropped, "mihomo:20:") || !strings.Contains(dropped, "+10 more") {
		t.Fatalf("%s", dropped)
	}
}
