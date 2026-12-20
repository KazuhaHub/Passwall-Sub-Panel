package handler

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/rulematch"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/render"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/user"
	"github.com/KazuhaHub/passwall-sub-panel/internal/transport/http/middleware"
)

// rulesPreviewer is the render service's personal-rules side: the context the
// editor needs, the render check, and the per-user preview budget.
type rulesPreviewer interface {
	PersonalRulesContext(ctx context.Context, u *domain.User) (*render.PersonalRulesContext, error)
	ExplainOwnRoute(ctx context.Context, u *domain.User, draft *string, probe rulematch.ProbeInput) (*render.UserExplainResponse, error)
	CheckPersonalRules(ctx context.Context, u *domain.User, draft string) ([]render.PersonalRuleIssue, error)
	AllowPreview(userID int64) (time.Duration, bool)
}

// personalRulesInvalidCode is the machine code of a 400 whose body carries
// `errors`, one per client that failed to render the draft.
const personalRulesInvalidCode = "personal_rules_invalid"

// previewBusyRetrySeconds is the Retry-After of a 429 for busy preview slots
// (the queue wait is 3 s, so by then the slots have had a chance to turn over).
const previewBusyRetrySeconds = 3

func respondRulesThrottled(c *gin.Context, retry time.Duration) {
	secs := max(int64((retry+time.Second-1)/time.Second), 1)
	c.Header("Retry-After", strconv.FormatInt(secs, 10))
	c.JSON(http.StatusTooManyRequests, gin.H{"error": "Too many rule checks, retry later", "code": "preview_rate_limited", "retry_after": secs})
}

// respondPreviewError maps a preview failure; busy slots are a 429 too.
func respondPreviewError(c *gin.Context, err error) {
	if errors.Is(err, render.ErrPreviewBusy) {
		respondRulesThrottled(c, previewBusyRetrySeconds*time.Second)
		return
	}
	respondError(c, err)
}

// checkPersonalRulesBeforeSave renders text (already trimmed the way the save
// trims it) and answers the request itself when it must not be saved: 429 when
// the caller is over budget, 400 with the per-client errors when it does not
// render. It returns true when the save may go on. perUser spends the caller's
// token; the admin path (rare, staff) leaves that to the slot cap.
func checkPersonalRulesBeforeSave(c *gin.Context, p rulesPreviewer, u *domain.User, text string, perUser bool) bool {
	if err := user.CheckPersonalRulesSize(text); err != nil {
		respondError(c, err)
		return false
	}
	if p == nil {
		return true
	}
	if perUser {
		if retry, ok := p.AllowPreview(u.ID); !ok {
			respondRulesThrottled(c, retry)
			return false
		}
	}
	issues, err := p.CheckPersonalRules(c.Request.Context(), u, text)
	if err != nil {
		respondPreviewError(c, err)
		return false
	}
	if len(issues) > 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Personal rules do not render", "code": personalRulesInvalidCode, "errors": issues})
		return false
	}
	return true
}

// loadRulesCaller is the signed-in account and whether it may edit its rules.
// It answers the request itself and returns nil on failure.
func (h *UserMeHandler) loadRulesCaller(c *gin.Context) (*domain.User, bool) {
	claims := middleware.ClaimsFrom(c)
	if claims == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "No auth"})
		return nil, false
	}
	u, err := h.user.Get(c.Request.Context(), claims.UserID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
			return nil, false
		}
		respondError(c, err)
		return nil, false
	}
	settings, sErr := h.settings.LoadForUser(c.Request.Context(), u, ports.UISettings{})
	return u, canEditPersonalRules(u, settings, sErr)
}

// RulesContext is GET /api/user/me/rules/context: the rules text, whether it
// may be edited, and what the editor needs from the subscription (groups to
// offer as targets, built-in targets, line names, where the template puts
// personal rules). One preview render, so it spends a token and a slot.
func (h *UserMeHandler) RulesContext(c *gin.Context) {
	u, canEdit := h.loadRulesCaller(c)
	if u == nil {
		return
	}
	if h.previewer == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Rule preview unavailable"})
		return
	}
	if retry, ok := h.previewer.AllowPreview(u.ID); !ok {
		respondRulesThrottled(c, retry)
		return
	}
	pc, err := h.previewer.PersonalRulesContext(c.Request.Context(), u)
	if err != nil {
		respondPreviewError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"personal_rules": u.PersonalRules,
		"can_edit":       canEdit,
		"groups":         pc.Groups,
		"builtins":       pc.Builtins,
		"lines":          pc.Lines,
		"placement":      pc.Placement,
		"degraded":       pc.Degraded,
	})
}

// CheckRules is POST /api/user/me/rules/check: renders the draft for both
// clients without saving it. Same trim, same check as PUT /rules.
func (h *UserMeHandler) CheckRules(c *gin.Context) {
	u, canEdit := h.loadRulesCaller(c)
	if u == nil {
		return
	}
	if !canEdit {
		c.JSON(http.StatusForbidden, gin.H{"error": "Personal rules editing is disabled by admin"})
		return
	}
	var req updatePersonalRulesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	text := user.TrimPersonalRules(req.PersonalRules)
	if err := user.CheckPersonalRulesSize(text); err != nil {
		respondError(c, err)
		return
	}
	issues := []render.PersonalRuleIssue{}
	if h.previewer != nil && text != "" {
		if retry, ok := h.previewer.AllowPreview(u.ID); !ok {
			respondRulesThrottled(c, retry)
			return
		}
		var err error
		if issues, err = h.previewer.CheckPersonalRules(c.Request.Context(), u, text); err != nil {
			respondPreviewError(c, err)
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": len(issues) == 0, "errors": issues})
}

// ExplainRules is POST /api/user/me/rules/explain: where would this connection
// go in MY subscription, optionally with the rules I have typed but not saved.
// The account is the session's and the template is the default Mihomo one; a
// user_id, group_id or template_slug in the body is not read (the struct does
// not have them). A read-only account may test: it changes nothing. One preview
// render, so it spends a token and a slot, and the draft is trimmed and
// size-checked exactly as a save would.
func (h *UserMeHandler) ExplainRules(c *gin.Context) {
	u, _ := h.loadRulesCaller(c)
	if u == nil {
		return
	}
	var req struct {
		PersonalRules *string         `json:"personal_rules"`
		Probe         explainProbeDTO `json:"probe"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		if middleware.AbortBodyTooLarge(c, err) {
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var draft *string
	if req.PersonalRules != nil {
		text := user.TrimPersonalRules(*req.PersonalRules)
		if err := user.CheckPersonalRulesSize(text); err != nil {
			respondError(c, err)
			return
		}
		draft = &text
	}
	if h.previewer == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Rule preview unavailable"})
		return
	}
	if retry, ok := h.previewer.AllowPreview(u.ID); !ok {
		respondRulesThrottled(c, retry)
		return
	}
	out, err := h.previewer.ExplainOwnRoute(c.Request.Context(), u, draft, rulematch.ProbeInput(req.Probe))
	if err != nil {
		if errors.Is(err, render.ErrExplainUnsupportedClient) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error(), "code": "explain_unsupported_client"})
			return
		}
		respondPreviewError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// degradationReader is what the last subscription renders dropped from a
// user's personal rules, held in memory by the render service.
type degradationReader interface {
	PersonalDegradationOf(userID int64) *render.PersonalDegradation
}

// DegradedFlag is the profile's short form of a degradation: whether all
// personal rules were left out, or which lines of the user's text were (each
// once, however many clients dropped it).
type DegradedFlag struct {
	All bool `json:"all"`
	// Code says why when All: yaml (the text cannot be read) or anything else (the
	// subscription could not be built with the rules).
	Code  string `json:"code,omitempty"`
	Lines []int  `json:"lines"`
}

// degradedFlag reads the flag for the profile. It never renders: the portal
// asks on every visit, and a render per visit is not worth a notice.
func degradedFlag(r degradationReader, userID int64) *DegradedFlag {
	if r == nil {
		return nil
	}
	d := r.PersonalDegradationOf(userID)
	if d == nil || (!d.All && len(d.Lines) == 0) {
		return nil
	}
	out := &DegradedFlag{All: d.All, Code: d.AllCode, Lines: []int{}}
	seen := map[int]bool{}
	for _, l := range d.Lines {
		if !seen[l.Line] {
			seen[l.Line] = true
			out.Lines = append(out.Lines, l.Line)
		}
	}
	sort.Ints(out.Lines)
	return out
}
