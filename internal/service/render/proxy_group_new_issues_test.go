package render

import (
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

func groupMember(value string) domain.ProxyGroupMember {
	return domain.ProxyGroupMember{Kind: "proxy_group", Value: value}
}

// Replacing the rules can take a group away from under a member that names
// it, or bring one back and close a loop. Both show as issues the rule set
// did not have before.
func TestNewProxyGroupIssues(t *testing.T) {
	members := map[string][]domain.ProxyGroupMember{"🎥 Video": {groupMember("🧩 Mine")}}
	before := &domain.RuleSet{Content: "- DOMAIN,x.example,🧩 Mine\n- DOMAIN,v.example,🎥 Video\n- MATCH,🚀 Proxy\n", ProxyGroupMembers: members}
	after := &domain.RuleSet{Content: "- DOMAIN,v.example,🎥 Video\n- MATCH,🚀 Proxy\n", ProxyGroupMembers: members}
	got := NewProxyGroupIssues(before, after, nil)
	if len(got) != 1 || got[0].Code != "missing_group" || got[0].Group != "🎥 Video" {
		t.Fatalf("a member left pointing at a removed group: %+v", got)
	}

	loop := map[string][]domain.ProxyGroupMember{"🚀 Proxy": {groupMember("📹 Tube")}, "📹 Tube": {groupMember("🚀 Proxy")}}
	before = &domain.RuleSet{Content: "- MATCH,🚀 Proxy\n", ProxyGroupMembers: map[string][]domain.ProxyGroupMember{"🚀 Proxy": {groupMember("📹 Tube")}}}
	after = &domain.RuleSet{Content: "- DOMAIN,t.example,📹 Tube\n- MATCH,🚀 Proxy\n", ProxyGroupMembers: loop}
	found := false
	for _, issue := range NewProxyGroupIssues(before, after, nil) {
		found = found || issue.Code == "cycle"
	}
	if !found {
		t.Fatalf("a revived group that closes a loop: %+v", NewProxyGroupIssues(before, after, nil))
	}

	// What was already wrong is not the update's doing.
	if got := NewProxyGroupIssues(after, after, nil); len(got) != 0 {
		t.Fatalf("unchanged rule set: %+v", got)
	}
}
