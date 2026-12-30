package render

import (
	"fmt"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// NewProxyGroupIssues returns the proxy group issues the rule set has after
// a change and did not have before it. Replacing the rules of a rule set
// keeps its members and options, and those can come to point at a group the
// new rules no longer have (the member is then skipped, and a group left
// without members falls back to DIRECT), or at one the new rules bring back
// (which can close a loop). The members are inspected as stored, not
// normalised: normalising drops exactly the entries this is looking for.
func NewProxyGroupIssues(before, after *domain.RuleSet, nodes []*domain.Node) []ProxyGroupIssue {
	inspect := func(rs *domain.RuleSet) []ProxyGroupIssue {
		advanced := MihomoRuleFeatures{SubRules: rs.MihomoSubRules, RematchOutbounds: rs.MihomoRematchOutbounds}
		return InspectProxyGroupsWithMihomo(rs.Content, rs.ProxyGroupMembers, rs.ProxyGroupOptions, nodes, advanced).Issues
	}
	key := func(i ProxyGroupIssue) string {
		if i.Code == "cycle" {
			// Which group of a loop is named depends on where the walk
			// entered it, so a loop is told apart only from no loop.
			return "cycle"
		}
		return fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s", i.Level, i.Section, i.Group, i.Code, i.Message)
	}
	// A set, not a count: the inspector may report one fault from each end
	// (a loop is found once per way into it).
	seen := map[string]bool{}
	for _, issue := range inspect(before) {
		seen[key(issue)] = true
	}
	var out []ProxyGroupIssue
	for _, issue := range inspect(after) {
		if !seen[key(issue)] {
			seen[key(issue)] = true
			out = append(out, issue)
		}
	}
	return out
}
