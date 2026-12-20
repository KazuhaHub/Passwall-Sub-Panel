package render

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/rulematch"
)

func keysOf(t *testing.T, raw []byte) []string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sameKeys(t *testing.T, what string, got, want []string) {
	t.Helper()
	sort.Strings(want)
	if len(got) != len(want) {
		t.Fatalf("%s keys = %v, want %v", what, got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("%s keys = %v, want %v", what, got, want)
		}
	}
}

// The person's own answer carries nothing the subscription does not already
// say: no group or template id, no user id, a rule set by its name, a line
// number only for their own rules.
func TestExplainOwnRouteIsTrimmedForTheUser(t *testing.T) {
	rs := ruleSet("streaming-slug", "- DOMAIN,stream.example,G\n- MATCH,G", direct("G"))
	rs.Name = "Streaming"
	s, u := explainFixture(t, rs)
	u.PersonalRules = "- DOMAIN,mine.example,DIRECT"

	site, err := s.ExplainOwnRoute(context.Background(), u, nil, rulematch.ProbeInput{Host: "stream.example", Port: 443})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(site)
	sameKeys(t, "response", keysOf(t, raw), []string{"client_type", "personal_rules", "probe", "total_rules", "default_outbound", "result", "branches", "branches_total", "also_matching", "also_matching_total"})
	var parts map[string]json.RawMessage
	_ = json.Unmarshal(raw, &parts)
	sameKeys(t, "result", keysOf(t, parts["result"]), []string{"state", "certain", "source", "rule_set", "rule", "target", "group_type", "group_default", "group_members"})
	if site.Result.Source != "rule_set" || site.Result.RuleSet != "Streaming" || site.Result.Line != 0 {
		t.Fatalf("site hit: %+v", site.Result.UserExplainRef)
	}

	mine, err := s.ExplainOwnRoute(context.Background(), u, nil, rulematch.ProbeInput{Host: "mine.example", Port: 443})
	if err != nil {
		t.Fatal(err)
	}
	if r := mine.Result; r.Source != "personal" || r.Line != 1 || r.Target != "DIRECT" {
		t.Fatalf("personal hit: %+v", r.UserExplainRef)
	}
}

// A non-Mihomo (or missing) default template is the unsupported error, which
// the handler maps; an invalid probe is a validation error.
func TestExplainOwnRouteErrors(t *testing.T) {
	s, u := explainFixture(t, ruleSet("common", "- MATCH,G", direct("G")))
	if _, err := s.ExplainOwnRoute(context.Background(), u, nil, rulematch.ProbeInput{Port: 443}); !errors.Is(err, domain.ErrValidation) {
		var coded *domain.CodedValidationError
		if !errors.As(err, &coded) {
			t.Fatalf("empty probe: %v", err)
		}
	}
}
