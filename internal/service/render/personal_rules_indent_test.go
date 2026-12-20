package render

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/rulematch"
)

// The editor keeps a list that is indented as a whole exactly as typed. yaml.v3
// reads "- node\n  - a\n  - b" as ONE item, so the render must take the common
// indent off before the text is joined to the generated node rules or placed
// under `rules:`, and must not change the stored text.
func TestIndentedPersonalListRendersEveryRule(t *testing.T) {
	const typed = "  - DOMAIN,a.example,DIRECT\n  # a note\n  - DOMAIN,b.example,DIRECT"
	for _, enabled := range []bool{true, false} {
		rs := ruleSet("common", "- MATCH,G", direct("G"))
		rs.DirectNodeAddresses = enabled
		s, u := explainFixture(t, rs)
		u.PersonalRules = typed

		out, err := s.RenderForUser(context.Background(), u, domain.ClientMihomo)
		if err != nil {
			t.Fatalf("enabled=%v: %v", enabled, err)
		}
		want := []string{"DOMAIN,a.example,DIRECT", "DOMAIN,b.example,DIRECT", "MATCH,G"}
		if enabled {
			want = append([]string{"DOMAIN,node.example.com,DIRECT", "DOMAIN,relay.example,DIRECT"}, want...)
		}
		if got := mihomoRules(t, out); !reflect.DeepEqual(got, want) {
			t.Fatalf("enabled=%v mihomo rules = %q, want %q", enabled, got, want)
		}
		if u.PersonalRules != typed {
			t.Fatalf("the user's text was changed: %q", u.PersonalRules)
		}

		out, err = s.RenderForUser(context.Background(), u, domain.ClientSingBox)
		if err != nil {
			t.Fatalf("enabled=%v sing-box: %v", enabled, err)
		}
		var cfg struct {
			Route struct {
				Rules []map[string]any `json:"rules"`
			} `json:"route"`
		}
		if err := json.Unmarshal(out.Body, &cfg); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(cfg.Route.Rules)
		if !strings.Contains(string(raw), "a.example") || !strings.Contains(string(raw), "b.example") {
			t.Fatalf("enabled=%v sing-box lost personal rules: %s", enabled, raw)
		}
	}
}

func TestDedentPersonalRules(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"- a\n- b", "- a\n- b"},
		{"  - a\n  - b", "- a\n- b"},
		{"  - a\n\n  # n\n    - nested", "- a\n\n# n\n  - nested"},
		{"# top\n  - a\n  - b", "# top\n- a\n- b"},
		// Not a list in the sequence form: left alone, the line-by-line reader owns it.
		{"  DOMAIN,a,DIRECT\n  DOMAIN,b,DIRECT", "  DOMAIN,a,DIRECT\n  DOMAIN,b,DIRECT"},
		// Uneven indent has no common run to take off.
		{"  - a\n - b", "  - a\n - b"},
		{"\t- a", "\t- a"},
		{"", ""},
	} {
		if got := dedentPersonalRules(c.in); got != c.want {
			t.Errorf("%q -> %q, want %q", c.in, got, c.want)
		}
		if strings.Count(dedentPersonalRules(c.in), "\n") != strings.Count(c.in, "\n") {
			t.Errorf("%q: a line was added or removed", c.in)
		}
	}
}

func strp(s string) *string { return &s }

// A draft replaces the stored personal rules for the walk, and the lines it
// reports are the draft's own, indent or not.
func TestExplainPersonalDraftReplacesStoredRules(t *testing.T) {
	rs := ruleSet("common", "- MATCH,G", direct("G"))
	s, u := explainFixture(t, rs)
	u.PersonalRules = "- DOMAIN,old.example,REJECT"
	draft := "  - DOMAIN,skip.example,DIRECT\n  - DOMAIN,new.example,DIRECT"

	got := explain(t, s, ExplainRequest{UserID: u.ID, PersonalDraft: strp(draft), Probe: rulematch.ProbeInput{Host: "new.example", Port: 443}})
	if r := got.Result; r.Source != "personal" || r.Line != 2 || r.Target != "DIRECT" || r.Rule != "DOMAIN,new.example,DIRECT" {
		t.Fatalf("draft not walked: %+v", r)
	}
	got = explain(t, s, ExplainRequest{UserID: u.ID, PersonalDraft: strp(draft), Probe: rulematch.ProbeInput{Host: "old.example", Port: 443}})
	if r := got.Result; r.Source == "personal" {
		t.Fatalf("the stored text was still walked: %+v", r)
	}
	// Without a draft the stored text is what is walked, as before.
	got = explain(t, s, ExplainRequest{UserID: u.ID, Probe: rulematch.ProbeInput{Host: "old.example", Port: 443}})
	if r := got.Result; r.Source != "personal" || r.Target != "REJECT" {
		t.Fatalf("stored text: %+v", r)
	}
}
