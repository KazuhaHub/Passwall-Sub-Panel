package render

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/log"
)

// Where the user's personal rules stand in the default Mihomo template.
const (
	PlacementBeforeCommon = "before_common"
	PlacementAfterCommon  = "after_common"
	PlacementAbsent       = "absent"
)

var (
	personalPlaceholderRE = regexp.MustCompile(`\{\{\s*rules_personal\s*\}\}`)
	commonPlaceholderRE   = regexp.MustCompile(`\{\{\s*rules_common\s*\}\}`)
)

// personalRulesBuiltins are the targets a rule may name without a proxy group.
var personalRulesBuiltins = []string{"DIRECT", "REJECT", "REJECT-DROP", "PASS"}

// PersonalRulesContext is what the rules editor needs to offer sensible targets
// and to warn about rules that cannot take effect.
type PersonalRulesContext struct {
	// Groups are the proxy groups of the user's subscription, in its order,
	// WITHOUT their own rules: a target they typed would otherwise vouch for itself.
	Groups   []string `json:"groups"`
	Builtins []string `json:"builtins"`
	// Lines are the user's visible line names. Only used to recognise a rule
	// whose target is a line (an old habit) and suggest a group instead.
	Lines     []string `json:"lines"`
	Placement string   `json:"placement"`
	// Degraded is what a subscription render leaves out of the STORED personal
	// rules right now (see personal_degrade.go); nil when nothing, and always nil
	// for a person with no personal rules, whose context costs no extra render.
	Degraded *PersonalDegradation `json:"degraded"`
}

// PersonalRuleIssue is one reason a draft would not render.
type PersonalRuleIssue struct {
	Client  string `json:"client"`
	Line    int    `json:"line"` // 1-based in the personal text, 0 when unknown
	Code    string `json:"code"`
	Message string `json:"message"`
}

// placementOf reads the default template text: personal rules ahead of the
// shared ones win on a conflict, behind them they only get what is left.
func placementOf(content string) string {
	p := personalPlaceholderRE.FindStringIndex(content)
	if p == nil {
		return PlacementAbsent
	}
	if c := commonPlaceholderRE.FindStringIndex(content); c != nil && c[0] < p[0] {
		return PlacementAfterCommon
	}
	return PlacementBeforeCommon
}

// withPersonal is a copy of the user whose personal rules are text.
func withPersonal(u *domain.User, text string) *domain.User {
	c := *u
	c.PersonalRules = text
	return &c
}

// PersonalRulesContext renders the user's Mihomo subscription without personal
// rules and reads the group and line names off it. It takes a preview slot.
func (s *Service) PersonalRulesContext(ctx context.Context, u *domain.User) (*PersonalRulesContext, error) {
	out := &PersonalRulesContext{Groups: []string{}, Builtins: personalRulesBuiltins, Lines: []string{}, Placement: PlacementAbsent}
	tpl, err := s.repos.Template.GetDefault(ctx, domain.ClientMihomo)
	if errors.Is(err, domain.ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	out.Placement = placementOf(tpl.Content)
	ctx, release, err := s.acquirePreview(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	rendered, err := s.renderForContext(ctx, withPersonal(u, ""), domain.ClientMihomo, &previewContext{template: tpl})
	if err != nil {
		return nil, err
	}
	var doc struct {
		Groups []struct {
			Name string `yaml:"name"`
		} `yaml:"proxy-groups"`
		Proxies []struct {
			Name string `yaml:"name"`
		} `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(rendered.Body, &doc); err != nil {
		return nil, err
	}
	for _, g := range doc.Groups {
		out.Groups = append(out.Groups, g.Name)
	}
	for _, p := range doc.Proxies {
		out.Lines = append(out.Lines, p.Name)
	}
	if strings.TrimSpace(u.PersonalRules) != "" {
		out.Degraded = s.previewDegradation(ctx, u)
	}
	return out, nil
}

// CheckPersonalRules renders the draft for Mihomo and sing-box exactly as a
// subscription would and returns what stops it rendering; empty means it would
// render. Failures that are not the draft's (a template broken on its own) are
// not blamed on it. It takes a preview slot, so callers also spend the user's
// AllowPreview token.
func (s *Service) CheckPersonalRules(ctx context.Context, u *domain.User, draft string) ([]PersonalRuleIssue, error) {
	ctx, release, err := s.acquirePreview(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	issues := []PersonalRuleIssue{}
	// A syntax error in the text is the person's own, whatever the templates
	// are: found on the text itself, with its own line numbers, and the same
	// for both clients. Left to the render it surfaces from the template probe
	// (or not at all for a client without a template) with a template's line.
	if te := personalYAMLError(draft); te != nil {
		for _, ct := range []domain.ClientType{domain.ClientMihomo, domain.ClientSingBox} {
			issues = append(issues, PersonalRuleIssue{Client: string(ct), Line: te.Line, Code: te.Code, Message: te.Error()})
		}
		return issues, nil
	}
	for _, ct := range []domain.ClientType{domain.ClientMihomo, domain.ClientSingBox} {
		tpl, err := s.repos.Template.GetDefault(ctx, ct)
		if errors.Is(err, domain.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		pc := &previewContext{template: tpl}
		_, err = s.renderForContext(ctx, withPersonal(u, draft), ct, pc)
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var te *RuleTextError
		if errors.As(err, &te) && te.Personal {
			line := te.Line
			if line > 0 {
				line -= pc.personalOffset
			}
			issues = append(issues, PersonalRuleIssue{Client: string(ct), Line: max(line, 0), Code: te.Code, Message: te.Error()})
			continue
		}
		// Some other render failure. If the same render fails without the
		// draft, the site is broken on its own and the draft is not to blame.
		if _, base := s.renderForContext(ctx, withPersonal(u, ""), ct, &previewContext{template: tpl}); base != nil {
			log.Warn("personal rules check: render fails without the draft too", "client", ct, "error", base)
			continue
		}
		issues = append(issues, PersonalRuleIssue{Client: string(ct), Code: RuleErrOther, Message: err.Error()})
	}
	return issues, nil
}

// personalYAMLError reads the text the way prepareRules does (after the same
// dedent the render applies) and returns its syntax error, if any, with the
// line in the text itself.
func personalYAMLError(text string) *RuleTextError {
	var document yaml.Node
	err := yaml.Unmarshal([]byte(dedentPersonalRules(text)), &document)
	if err == nil {
		return nil
	}
	line := 0
	if m := yamlLineRE.FindStringSubmatch(err.Error()); m != nil {
		line, _ = strconv.Atoi(m[1])
	}
	return ruleTextError(RuleErrYAML, line, fmt.Errorf("parse subscription rule fragment: %w", err))
}

// previewDegradation renders the user's stored personal rules for both clients
// the way /sub does (dropping what cannot be prepared) and returns what was
// dropped, or nil. A client whose render fails for another reason, or has no
// template, says nothing. Both renders run inside the caller's preview slot:
// this is the cost of the portal asking: two renders (one per client), each
// loading from the database once and building its body once, or twice when
// nothing says which personal rule broke it (the retry rebuilds only the body).
// Only someone who has personal rules pays it.
func (s *Service) previewDegradation(ctx context.Context, u *domain.User) *PersonalDegradation {
	total := &PersonalDegradation{Lines: []DroppedLine{}}
	for _, ct := range []domain.ClientType{domain.ClientMihomo, domain.ClientSingBox} {
		tpl, err := s.repos.Template.GetDefault(ctx, ct)
		if err != nil || tpl == nil {
			continue
		}
		pc := &previewContext{template: tpl, degrade: true}
		if _, err := s.renderForContext(ctx, u, ct, pc); err != nil || pc.degradation == nil {
			continue
		}
		if pc.degradation.All {
			total.All, total.AllCode = true, pc.degradation.AllCode
		}
		total.Lines = append(total.Lines, pc.degradation.Lines...)
	}
	if !total.any() {
		return nil
	}
	return total
}
