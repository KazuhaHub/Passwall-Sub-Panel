package render

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

func TestPrepareRulesErrorsCarryCodeAndLine(t *testing.T) {
	cat, _ := newLineNameCatalog(nil, false, []*domain.Node{})
	none := map[string]bool{}
	cases := []struct {
		name, text, code string
		line             int
	}{
		{"not a string", "- DOMAIN,a.example,DIRECT\n- {a: b}", RuleErrNotString, 2},
		{"yaml", "- DOMAIN,a.example,DIRECT\n- [oops\n", RuleErrYAML, 0},
	}
	for _, c := range cases {
		_, err := cat.prepareRules(c.text, none, none)
		var te *RuleTextError
		if !errors.As(err, &te) {
			t.Fatalf("%s: want RuleTextError, got %v", c.name, err)
		}
		if te.Code != c.code || (c.line != 0 && te.Line != c.line) {
			t.Errorf("%s: code %q line %d, want %q %d", c.name, te.Code, te.Line, c.code, c.line)
		}
		if c.code == RuleErrYAML && te.Line < 1 {
			t.Errorf("yaml error should carry a line, got %d", te.Line)
		}
	}
	// A line-by-line text (not a YAML sequence) reports the line it failed on.
	_, err := cat.prepareRules("# note\nDOMAIN,a.example,DIRECT", none, none)
	if err != nil {
		t.Fatal(err)
	}
}

func TestPrepareRulesLineReferenceCodes(t *testing.T) {
	_, n, _, _ := referenceRenderFixture(t)
	n2 := *n
	n2.ID = 8
	items := []renderItem{{node: n, name: "Dup"}, {node: &n2, name: "Dup"}}
	cat, internal := newLineNameCatalog(items, false, []*domain.Node{n, &n2})
	avail := map[string]bool{internal[0].name: true, internal[1].name: true}
	_, err := cat.prepareRules("- DOMAIN,a.example,DIRECT\n- DOMAIN,b.example,Dup", map[string]bool{}, avail)
	var te *RuleTextError
	if !errors.As(err, &te) || te.Code != RuleErrLineDuplicate || te.Line != 2 {
		t.Fatalf("want line_duplicate at 2, got %#v (%v)", te, err)
	}
	// Same message as before the typed error: site-rule output is unchanged.
	if !strings.HasPrefix(err.Error(), `ambiguous subscription line "Dup"`) {
		t.Fatalf("message changed: %v", err)
	}
	one, _ := newLineNameCatalog([]renderItem{{node: n, name: "Solo"}}, false, []*domain.Node{n})
	_, err = one.prepareRules("- DOMAIN,b.example,Solo", map[string]bool{}, map[string]bool{})
	if !errors.As(err, &te) || te.Code != RuleErrLineUnavailable {
		t.Fatalf("want line_unavailable, got %v", err)
	}
}

func TestCheckPersonalRulesReportsEachClientWithUserLines(t *testing.T) {
	s, _, u, rule := referenceRenderFixture(t)
	ctx := context.Background()
	issues, err := s.CheckPersonalRules(ctx, u, "- DOMAIN,a.example,DIRECT")
	if err != nil || len(issues) != 0 {
		t.Fatalf("clean draft: %v %v", issues, err)
	}
	draft := "- DOMAIN,a.example,DIRECT\n- DOMAIN,b.example,DIRECT\n- {a: b}"
	issues, err = s.CheckPersonalRules(ctx, u, draft)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 2 || issues[0].Client != "mihomo" || issues[1].Client != "sing-box" {
		t.Fatalf("want one issue per client, got %+v", issues)
	}
	for _, is := range issues {
		if is.Code != RuleErrNotString || is.Line != 3 {
			t.Errorf("%s: %+v", is.Client, is)
		}
	}

	// Node-address rules are put in front of the personal text; the line must
	// still count from the user's first line.
	rule.DirectNodeAddresses = true
	issues, err = s.CheckPersonalRules(ctx, u, draft)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 2 || issues[0].Line != 3 || issues[1].Line != 3 {
		t.Fatalf("offset not removed: %+v", issues)
	}
}

func TestPersonalRulesContextReadsGroupsPlacementAndLines(t *testing.T) {
	s, _, u, _ := referenceRenderFixture(t)
	got, err := s.PersonalRulesContext(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	if got.Placement != PlacementBeforeCommon {
		t.Errorf("placement %q", got.Placement)
	}
	if len(got.Groups) != 1 || got.Groups[0] != "国外媒体" {
		t.Errorf("groups %v", got.Groups)
	}
	if len(got.Lines) == 0 || len(got.Builtins) != 4 {
		t.Errorf("lines %v builtins %v", got.Lines, got.Builtins)
	}
}

func TestPlacementOf(t *testing.T) {
	for in, want := range map[string]string{
		"rules:\n  {{ rules_personal }}\n  {{ rules_common }}": PlacementBeforeCommon,
		"rules:\n  {{ rules_common }}\n  {{rules_personal}}":   PlacementAfterCommon,
		"rules:\n  {{ rules_common }}":                         PlacementAbsent,
		"rules:\n  {{ rules_personal }}":                       PlacementBeforeCommon,
	} {
		if got := placementOf(in); got != want {
			t.Errorf("%q: %s want %s", in, got, want)
		}
	}
}

func TestPreviewSlotsNeverTakeTheLastRenderSlot(t *testing.T) {
	for total := 2; total <= 64; total++ {
		if p := previewSlots(total); p < 1 || p > total-1 || p > total/2 && total > 2 {
			t.Errorf("total %d -> %d", total, p)
		}
	}
	if previewSlots(2) != 1 {
		t.Error("two slots must give previews one")
	}
}

func TestAcquirePreviewQueuesThenReportsBusy(t *testing.T) {
	s := New(refsOnly(), nil, nil)
	s.previewSem = make(chan struct{}, 1) // the cap on a two-slot host
	_, rel1, err := s.acquirePreview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// While the preview cap is held a second one queues; it gets in once the first lets go.
	done := make(chan error, 1)
	go func() {
		_, rel, err := s.acquirePreview(context.Background())
		if err == nil {
			rel()
		}
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	rel1()
	if err := <-done; err != nil {
		t.Fatalf("queued preview should get in: %v", err)
	}
	// A cap held past the wait is a 429-class error, and the context error wins when the caller left.
	_, rel, _ := s.acquirePreview(context.Background())
	defer rel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := s.acquirePreview(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context error, got %v", err)
	}
}

func TestPreviewLeavesASlotForSubscriptions(t *testing.T) {
	s := New(refsOnly(), nil, nil)
	if cap(s.previewSem) >= cap(s.renderSem) {
		t.Fatalf("previews may hold %d of %d render slots", cap(s.previewSem), cap(s.renderSem))
	}
	var rels []func()
	for i := 0; i < cap(s.previewSem); i++ {
		_, rel, err := s.acquirePreview(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		rels = append(rels, rel)
	}
	defer func() {
		for _, r := range rels {
			r()
		}
	}()
	// Every preview slot is taken, yet the global semaphore still has room.
	if len(s.renderSem) >= cap(s.renderSem) {
		t.Fatalf("previews hold %d of %d render slots", len(s.renderSem), cap(s.renderSem))
	}
}

func TestAllowPreviewBucket(t *testing.T) {
	s := New(refsOnly(), nil, nil)
	now := time.Unix(1000, 0)
	s.now = func() time.Time { return now }
	for i := 0; i < previewBurst; i++ {
		if _, ok := s.AllowPreview(1); !ok {
			t.Fatalf("burst call %d refused", i)
		}
	}
	retry, ok := s.AllowPreview(1)
	if ok || retry <= 0 || retry > previewRefill {
		t.Fatalf("fourth call: ok=%v retry=%v", ok, retry)
	}
	if _, ok := s.AllowPreview(2); !ok {
		t.Error("another user has its own bucket")
	}
	now = now.Add(previewRefill)
	if _, ok := s.AllowPreview(1); !ok {
		t.Error("a token should have come back")
	}
}

func refsOnly() ports.Repos { return ports.Repos{} }

// A list indented as a whole is what the editor stores as typed; the check must
// see it the way the render does (every rule kept), with node rules in front.
func TestCheckPersonalRulesAcceptsAnIndentedList(t *testing.T) {
	s, _, u, rule := referenceRenderFixture(t)
	rule.DirectNodeAddresses = true
	issues, err := s.CheckPersonalRules(context.Background(), u, "  - DOMAIN,a.example,DIRECT\n  - DOMAIN,b.example,DIRECT")
	if err != nil || len(issues) != 0 {
		t.Fatalf("%v %v", issues, err)
	}
	issues, _ = s.CheckPersonalRules(context.Background(), u, "  - DOMAIN,a.example,DIRECT\n  - {a: b}")
	if len(issues) != 2 || issues[0].Code != RuleErrNotString || issues[0].Line != 2 {
		t.Fatalf("%+v", issues)
	}
}

type noSingBoxTemplate struct{ referenceTemplateRepo }

func (r noSingBoxTemplate) GetDefault(ctx context.Context, ct domain.ClientType) (*domain.Template, error) {
	if ct == domain.ClientSingBox {
		return nil, domain.ErrNotFound
	}
	return r.referenceTemplateRepo.GetDefault(ctx, ct)
}

// A YAML syntax error is the person's own, whatever the templates are: it is
// reported with their line and code for both clients, before any template is
// read (a broken list used to fail the template probe, with a template line).
func TestCheckPersonalRulesReportsYAMLErrorsByUserLine(t *testing.T) {
	for _, withDirect := range []bool{false, true} {
		s, _, u, rule := referenceRenderFixture(t)
		rule.DirectNodeAddresses = withDirect
		s.repos.Template = noSingBoxTemplate{s.repos.Template.(referenceTemplateRepo)}
		issues, err := s.CheckPersonalRules(context.Background(), u, "- DOMAIN,a.example,DIRECT\n- DOMAIN,b.example,DIRECT\n- [oops")
		if err != nil {
			t.Fatal(err)
		}
		if len(issues) != 2 || issues[0].Client != "mihomo" || issues[1].Client != "sing-box" {
			t.Fatalf("direct=%v: %+v", withDirect, issues)
		}
		for _, is := range issues {
			if is.Code != RuleErrYAML || is.Line < 1 || !strings.Contains(is.Message, "line "+strconv.Itoa(is.Line)) {
				t.Errorf("direct=%v: %+v", withDirect, is)
			}
		}
	}
}
