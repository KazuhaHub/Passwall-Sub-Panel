package handler

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/officialrules"
	"github.com/gin-gonic/gin"
)

// officialRulesService is what the handler needs of officialrules.Service.
type officialRulesService interface {
	Status() officialrules.Status
	Check(ctx context.Context, passive bool) (officialrules.Status, error)
	Update(ctx context.Context, dryRun bool) (officialrules.UpdateResult, error)
	Replace(ctx context.Context, dryRun bool, expect string) (officialrules.UpdateResult, error)
}

// AdminOfficialRulesHandler serves the online update of the official rule
// set: which release is installed, which is the latest, and taking it.
type AdminOfficialRulesHandler struct {
	svc officialRulesService
	// settings holds ruleset_update_mode. A save writes the WHOLE record, so
	// it is loaded with the system settings page's defaults and written under
	// the same lock as every other settings save.
	settings ports.SettingsRepo
	defaults func() ports.UISettings
}

func NewAdminOfficialRulesHandler(svc officialRulesService, settings ports.SettingsRepo) *AdminOfficialRulesHandler {
	return &AdminOfficialRulesHandler{svc: svc, settings: settings, defaults: (&AdminSettingsHandler{}).defaults}
}

// mode is the stored ruleset_update_mode; anything but "auto" is manual.
func (h *AdminOfficialRulesHandler) mode(ctx context.Context) string {
	if h.settings != nil {
		if s, err := h.settings.Load(ctx, h.defaults()); err == nil && s.RuleSetUpdateMode == officialrules.ModeAuto {
			return officialrules.ModeAuto
		}
	}
	return officialrules.ModeManual
}

// SetMode stores whether newer releases are taken without anybody asking.
func (h *AdminOfficialRulesHandler) SetMode(c *gin.Context) {
	var req struct {
		Mode string `json:"mode"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Mode != officialrules.ModeManual && req.Mode != officialrules.ModeAuto) {
		c.JSON(http.StatusBadRequest, gin.H{"error": `mode must be "manual" or "auto"`})
		return
	}
	if err := h.storeMode(c.Request.Context(), req.Mode); err != nil {
		respondError(c, err)
		return
	}
	// Outside the settings lock: every other settings save shares it.
	c.JSON(http.StatusOK, h.status(c.Request.Context(), h.svc.Status()))
}

func (h *AdminOfficialRulesHandler) storeMode(ctx context.Context, mode string) error {
	uiSettingsWriteMu.Lock()
	defer uiSettingsWriteMu.Unlock()
	s, err := h.settings.Load(ctx, h.defaults())
	if err != nil {
		return err
	}
	s.RuleSetUpdateMode = mode
	return h.settings.Save(ctx, s)
}

type officialRulesStatusDTO struct {
	Installed struct {
		Official bool `json:"official"`
		Serial   int  `json:"serial"`
		// OwnRules counts the administrator's rule lines kept above the
		// official rules.
		OwnRules int `json:"own_rules"`
	} `json:"installed"`
	EmbeddedSerial  int                      `json:"embedded_serial"`
	Latest          *officialRulesReleaseDTO `json:"latest"`
	CheckedAt       *time.Time               `json:"checked_at"`
	UpdateAvailable bool                     `json:"update_available"`
	LastError       string                   `json:"last_error"`
	// Mode is "manual" or "auto".
	Mode string `json:"mode"`
	// AutoSkipped is the latest release when the automatic update tried it
	// and could not take it, with the reason.
	AutoSkipped *officialrules.Skipped `json:"auto_skipped"`
}

type officialRulesReleaseDTO struct {
	Serial     int    `json:"serial"`
	ReleasedAt string `json:"released_at"`
	Rules      int    `json:"rules"`
}

func (h *AdminOfficialRulesHandler) status(ctx context.Context, s officialrules.Status) officialRulesStatusDTO {
	var out officialRulesStatusDTO
	out.Mode, out.AutoSkipped = h.mode(ctx), s.AutoSkipped
	out.Installed.Official, out.Installed.Serial, out.Installed.OwnRules = s.Installed.Official, s.Installed.Serial, s.Installed.OwnRules
	out.EmbeddedSerial = s.EmbeddedSerial
	if s.Latest != nil {
		out.Latest = &officialRulesReleaseDTO{Serial: s.Latest.Serial, ReleasedAt: s.Latest.ReleasedAt, Rules: s.Latest.Rules}
	}
	out.CheckedAt, out.UpdateAvailable, out.LastError = s.CheckedAt, s.UpdateAvailable, s.LastError
	return out
}

type officialRulesUpdateDTO struct {
	Outcome       string   `json:"outcome"`
	Written       bool     `json:"written"`
	Detail        string   `json:"detail"`
	From          int      `json:"from"`
	To            int      `json:"to"`
	AddedRules    int      `json:"added_rules"`
	RemovedRules  int      `json:"removed_rules"`
	AddedGroups   []string `json:"added_groups"`
	RemovedGroups []string `json:"removed_groups"`
	// ReplacesEdited: the installed rules were edited and are replaced on
	// request. KeptRules of the administrator's own lines move into the block
	// above the official rules (KeptRuleLines are the first of them);
	// RemovedRuleLines are the catch-alls among them, which cannot.
	ReplacesEdited   bool     `json:"replaces_edited"`
	KeptRules        int      `json:"kept_rules"`
	KeptRuleLines    []string `json:"kept_rule_lines"`
	RemovedRuleLines []string `json:"removed_rule_lines"`
	// InstalledSHA256 names the rule set file this answer is about; the
	// replacement that follows a preview sends it back as `expect`.
	InstalledSHA256 string                 `json:"installed_sha256"`
	Status          officialRulesStatusDTO `json:"status"`
}

// Status answers from what is installed and what was last seen. With
// ?check=1 it first checks passively: at most once per
// officialrules.PassiveCheckInterval, and a check that fails is only a line on
// the status, since the page is there to show what is installed.
func (h *AdminOfficialRulesHandler) Status(c *gin.Context) {
	if c.Query("check") == "" {
		c.JSON(http.StatusOK, h.status(c.Request.Context(), h.svc.Status()))
		return
	}
	status, _ := h.svc.Check(c.Request.Context(), true)
	c.JSON(http.StatusOK, h.status(c.Request.Context(), status))
}

// Check asks the index now.
func (h *AdminOfficialRulesHandler) Check(c *gin.Context) {
	status, err := h.svc.Check(c.Request.Context(), false)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error(), "status": h.status(c.Request.Context(), status)})
		return
	}
	c.JSON(http.StatusOK, h.status(c.Request.Context(), status))
}

// Preview reports what taking the latest release would change. It writes
// nothing to the rule set.
func (h *AdminOfficialRulesHandler) Preview(c *gin.Context) { h.update(c, true) }

// Update takes the latest release into the installed rule set.
func (h *AdminOfficialRulesHandler) Update(c *gin.Context) { h.update(c, false) }

// ReplacePreview reports what putting edited rules back to the official ones
// would do, and writes nothing.
func (h *AdminOfficialRulesHandler) ReplacePreview(c *gin.Context) {
	h.answer(c, func() (officialrules.UpdateResult, error) { return h.svc.Replace(c.Request.Context(), true, "") })
}

// Replace puts edited rules back to the official ones. The request names the
// file its preview was about (installed_sha256): what is replaced is what the
// administrator was shown.
func (h *AdminOfficialRulesHandler) Replace(c *gin.Context) {
	var req struct {
		Expect string `json:"expect"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Expect == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "expect must be the installed_sha256 of the preview"})
		return
	}
	h.answer(c, func() (officialrules.UpdateResult, error) {
		return h.svc.Replace(c.Request.Context(), false, req.Expect)
	})
}

func (h *AdminOfficialRulesHandler) update(c *gin.Context, dryRun bool) {
	h.answer(c, func() (officialrules.UpdateResult, error) { return h.svc.Update(c.Request.Context(), dryRun) })
}

func (h *AdminOfficialRulesHandler) answer(c *gin.Context, do func() (officialrules.UpdateResult, error)) {
	result, err := do()
	if errors.Is(err, officialrules.ErrBusy) {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "status": h.status(c.Request.Context(), result.Status)})
		return
	}
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error(), "status": h.status(c.Request.Context(), result.Status)})
		return
	}
	c.JSON(http.StatusOK, officialRulesUpdateDTO{
		Outcome: string(result.Outcome), Written: result.Written, Detail: result.Detail,
		From: result.From, To: result.To,
		AddedRules: result.AddedRules, RemovedRules: result.RemovedRules,
		AddedGroups: emptyIfNil(result.AddedGroups), RemovedGroups: emptyIfNil(result.RemovedGroups),
		ReplacesEdited: result.ReplacesEdited, KeptRules: result.KeptRules,
		KeptRuleLines: emptyIfNil(result.KeptRuleLines), RemovedRuleLines: emptyIfNil(result.RemovedRuleLines),
		InstalledSHA256: result.InstalledSHA256,
		Status:          h.status(c.Request.Context(), result.Status),
	})
}

func emptyIfNil(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
