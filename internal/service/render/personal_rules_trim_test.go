package render

import (
	"strings"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// A stray space before the first personal rule used to survive into the stored text. yaml.v3 reads " - a\n- b" as a ONE-item
// sequence without an error, so rule b vanished from the subscription. The server now stores what user.trimPersonalRules
// returns (its table in service/user pins " - a\n- b" -> "- a\n- b"); this pins that the stored form renders both rules and
// that the raw form is the hazard, through the same prepare-and-substitute steps /sub uses.
func TestPersonalRulesWithAStraySpaceRenderBothRulesOnceTrimmed(t *testing.T) {
	cat, _ := newLineNameCatalog(nil, false, []*domain.Node{})
	render := func(personal string) []string {
		t.Helper()
		prepared, err := cat.prepareRules(personal, map[string]bool{}, map[string]bool{})
		if err != nil {
			t.Fatal(err)
		}
		body := substituteBlockPlaceholders("rules:\n  {{ rules_personal }}\n", map[string]string{"rules_personal": strings.TrimRight(prepared, "\n")})
		doc, err := parseMihomoSubscription(body)
		if err != nil {
			t.Fatalf("%v\n%s", err, body)
		}
		var out struct{ Rules []string }
		if err := doc.Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out.Rules
	}
	if got := render("- DOMAIN,a.example,DIRECT\n- DOMAIN,b.example,DIRECT"); len(got) != 2 {
		t.Fatalf("trimmed text rendered %v, want both rules", got)
	}
	if got := render(" - DOMAIN,a.example,DIRECT\n- DOMAIN,b.example,DIRECT"); len(got) == 2 {
		t.Fatalf("the untrimmed text was expected to lose a rule (the reason for the trim), got %v", got)
	}
}
