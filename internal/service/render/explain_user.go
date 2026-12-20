package render

import (
	"context"
	"errors"
	"fmt"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/rulematch"
)

// UserExplainRef is one rule of the person's own subscription as they may see
// it: the rule text and where it came from, never an internal id. A rule set is
// named by its display name; a line number is given only for their own
// personal rules (the others are somebody else's text, and the rule itself is
// all the person needs).
type UserExplainRef struct {
	Source  string `json:"source"`
	RuleSet string `json:"rule_set,omitempty"`
	Line    int    `json:"line,omitempty"`
	Rule    string `json:"rule"`
	Target  string `json:"target"`
	Reason  string `json:"reason,omitempty"`
	Status  string `json:"status,omitempty"`
}

// UserExplainResult mirrors ExplainResult over UserExplainRef.
type UserExplainResult struct {
	State string `json:"state"`
	*UserExplainRef
	Certain      bool     `json:"certain"`
	GroupType    string   `json:"group_type,omitempty"`
	GroupDefault string   `json:"group_default,omitempty"`
	GroupMembers []string `json:"group_members,omitempty"`
	ContinuesVia string   `json:"continues_via,omitempty"`
}

// UserExplainResponse is ExplainResponse without the group and template the
// answer was computed for, and without the user id: the person asked about
// their own subscription and those are not theirs to know.
type UserExplainResponse struct {
	ClientType      string            `json:"client_type"`
	PersonalRules   string            `json:"personal_rules"`
	Warnings        []string          `json:"warnings,omitempty"`
	Probe           ExplainProbe      `json:"probe"`
	TotalRules      int               `json:"total_rules"`
	DefaultOutbound string            `json:"default_outbound"`
	Result          UserExplainResult `json:"result"`
	Branches        []UserExplainRef  `json:"branches"`
	BranchesTotal   int               `json:"branches_total"`
	AlsoMatching    []UserExplainRef  `json:"also_matching"`
	AlsoTotal       int               `json:"also_matching_total"`
	PassSkipped     []UserExplainRef  `json:"pass_skipped,omitempty"`
}

func userRef(r ExplainRuleRef) UserExplainRef {
	out := UserExplainRef{Source: r.Source, Rule: r.Rule, Target: r.Target, Reason: r.Reason, Status: r.Status}
	if r.Source == ruleSourcePersonal {
		out.Line = r.Line
	}
	if r.Source == ruleSourceRuleSet {
		out.RuleSet = r.RuleSetName
		if out.RuleSet == "" {
			out.RuleSet = r.RuleSet
		}
	}
	return out
}

func userRefs(in []ExplainRuleRef) []UserExplainRef {
	if in == nil {
		return nil
	}
	out := make([]UserExplainRef, len(in))
	for i, r := range in {
		out[i] = userRef(r)
	}
	return out
}

// ExplainOwnRoute is ExplainRoute for the signed-in person: always their own
// account and the default Mihomo template (the caller cannot name another),
// optionally with an unsaved draft of their personal rules. The draft must be
// trimmed and size-checked by the caller, as a save would. It takes a preview
// slot like the other previews; the caller spends the per-user token.
func (s *Service) ExplainOwnRoute(ctx context.Context, u *domain.User, draft *string, probe rulematch.ProbeInput) (*UserExplainResponse, error) {
	tpl, err := s.repos.Template.GetDefault(ctx, domain.ClientMihomo)
	if err != nil || tpl == nil {
		if err == nil || errors.Is(err, domain.ErrNotFound) {
			return nil, fmt.Errorf("%w: no default Mihomo template", ErrExplainUnsupportedClient)
		}
		return nil, err
	}
	ctx, release, err := s.acquirePreview(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	full, err := s.ExplainRoute(ctx, ExplainRequest{TemplateSlug: tpl.Slug, UserID: u.ID, PersonalDraft: draft, Probe: probe})
	if err != nil {
		return nil, err
	}
	out := &UserExplainResponse{
		ClientType: full.ClientType, PersonalRules: full.PersonalRules, Warnings: full.Warnings, Probe: full.Probe,
		TotalRules: full.TotalRules, DefaultOutbound: full.DefaultOutbound,
		Result: UserExplainResult{State: full.Result.State, Certain: full.Result.Certain, GroupType: full.Result.GroupType,
			GroupDefault: full.Result.GroupDefault, GroupMembers: full.Result.GroupMembers, ContinuesVia: full.Result.ContinuesVia},
		Branches: userRefs(full.Branches), BranchesTotal: full.BranchesTotal,
		AlsoMatching: userRefs(full.AlsoMatching), AlsoTotal: full.AlsoTotal, PassSkipped: userRefs(full.PassSkipped),
	}
	if full.Result.ExplainRuleRef != nil {
		r := userRef(*full.Result.ExplainRuleRef)
		out.Result.UserExplainRef = &r
	}
	return out, nil
}
