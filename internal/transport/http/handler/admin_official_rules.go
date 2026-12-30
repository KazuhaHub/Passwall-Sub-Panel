package handler

import (
	"context"
	"net/http"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/service/officialrules"
	"github.com/gin-gonic/gin"
)

// officialRulesService is what the handler needs of officialrules.Service.
type officialRulesService interface {
	Status() officialrules.Status
	Check(ctx context.Context, passive bool) (officialrules.Status, error)
	Update(ctx context.Context, dryRun bool) (officialrules.UpdateResult, error)
}

// AdminOfficialRulesHandler serves the online update of the official rule
// set: which release is installed, which is the latest, and taking it.
type AdminOfficialRulesHandler struct {
	svc officialRulesService
}

func NewAdminOfficialRulesHandler(svc officialRulesService) *AdminOfficialRulesHandler {
	return &AdminOfficialRulesHandler{svc: svc}
}

type officialRulesStatusDTO struct {
	Installed struct {
		Official bool `json:"official"`
		Serial   int  `json:"serial"`
	} `json:"installed"`
	EmbeddedSerial  int                      `json:"embedded_serial"`
	Latest          *officialRulesReleaseDTO `json:"latest"`
	CheckedAt       *time.Time               `json:"checked_at"`
	UpdateAvailable bool                     `json:"update_available"`
	LastError       string                   `json:"last_error"`
}

type officialRulesReleaseDTO struct {
	Serial     int    `json:"serial"`
	ReleasedAt string `json:"released_at"`
	Rules      int    `json:"rules"`
}

func officialRulesStatus(s officialrules.Status) officialRulesStatusDTO {
	var out officialRulesStatusDTO
	out.Installed.Official, out.Installed.Serial = s.Installed.Official, s.Installed.Serial
	out.EmbeddedSerial = s.EmbeddedSerial
	if s.Latest != nil {
		out.Latest = &officialRulesReleaseDTO{Serial: s.Latest.Serial, ReleasedAt: s.Latest.ReleasedAt, Rules: s.Latest.Rules}
	}
	out.CheckedAt, out.UpdateAvailable, out.LastError = s.CheckedAt, s.UpdateAvailable, s.LastError
	return out
}

type officialRulesUpdateDTO struct {
	Outcome       string                 `json:"outcome"`
	Written       bool                   `json:"written"`
	Detail        string                 `json:"detail"`
	From          int                    `json:"from"`
	To            int                    `json:"to"`
	AddedRules    int                    `json:"added_rules"`
	RemovedRules  int                    `json:"removed_rules"`
	AddedGroups   []string               `json:"added_groups"`
	RemovedGroups []string               `json:"removed_groups"`
	Status        officialRulesStatusDTO `json:"status"`
}

// Status answers from what is installed and what was last seen. With
// ?check=1 it first checks passively: at most once per
// officialrules.PassiveCheckInterval, and a check that fails is only a line on
// the status, since the page is there to show what is installed.
func (h *AdminOfficialRulesHandler) Status(c *gin.Context) {
	if c.Query("check") == "" {
		c.JSON(http.StatusOK, officialRulesStatus(h.svc.Status()))
		return
	}
	status, _ := h.svc.Check(c.Request.Context(), true)
	c.JSON(http.StatusOK, officialRulesStatus(status))
}

// Check asks the index now.
func (h *AdminOfficialRulesHandler) Check(c *gin.Context) {
	status, err := h.svc.Check(c.Request.Context(), false)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error(), "status": officialRulesStatus(status)})
		return
	}
	c.JSON(http.StatusOK, officialRulesStatus(status))
}

// Preview reports what taking the latest release would change. It writes
// nothing to the rule set.
func (h *AdminOfficialRulesHandler) Preview(c *gin.Context) { h.update(c, true) }

// Update takes the latest release into the installed rule set.
func (h *AdminOfficialRulesHandler) Update(c *gin.Context) { h.update(c, false) }

func (h *AdminOfficialRulesHandler) update(c *gin.Context, dryRun bool) {
	result, err := h.svc.Update(c.Request.Context(), dryRun)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error(), "status": officialRulesStatus(result.Status)})
		return
	}
	c.JSON(http.StatusOK, officialRulesUpdateDTO{
		Outcome: string(result.Outcome), Written: result.Written, Detail: result.Detail,
		From: result.From, To: result.To,
		AddedRules: result.AddedRules, RemovedRules: result.RemovedRules,
		AddedGroups: emptyIfNil(result.AddedGroups), RemovedGroups: emptyIfNil(result.RemovedGroups),
		Status: officialRulesStatus(result.Status),
	})
}

func emptyIfNil(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
