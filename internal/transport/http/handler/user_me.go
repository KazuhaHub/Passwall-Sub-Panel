package handler

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/paneltz"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/authpolicy"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/group"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/legal"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/passkey"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/render"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/traffic"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/twofa"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/user"
	"github.com/KazuhaHub/passwall-sub-panel/internal/transport/http/middleware"
)

// UserMeHandler exposes the end-user self-service endpoints under
// /api/user/me — view expiry / traffic, change password, reset sub_token.
type UserMeHandler struct {
	user     *user.Service
	traffic  *traffic.Service
	settings ports.ScopedSettings
	group    *group.Service
	render   *render.Service
	// previewer renders the personal-rules context and checks; nil in a
	// handler built without a render service (tests), where checks are skipped.
	previewer rulesPreviewer
	twofa     *twofa.Service
	passkey   *passkey.Service
	enroll    *authpolicy.Service
	// legal is optional: unset, nobody is ever pending.
	legal *legal.Service
}

// SetLegal wires the privacy and terms service (legal_pending, accept).
func (h *UserMeHandler) SetLegal(svc *legal.Service) { h.legal = svc }

// legalPending reports whether the account is to be asked to consent. A
// failed read is "not pending": the prompt is a courtesy, nothing is gated on
// it, and the profile must still load.
func (h *UserMeHandler) legalPending(ctx context.Context, u *domain.User) (bool, error) {
	if h.legal == nil {
		return false, nil
	}
	pending, err := h.legal.Pending(ctx, u)
	if err != nil {
		return false, err
	}
	return pending, nil
}

type acceptLegalRequest struct {
	ConsentVersion int `json:"consent_version"`
}

// AcceptLegal records that the signed-in account accepted the current consent
// version. 409 legal_consent_outdated when the version it saw is stale; 404
// while the feature is off.
func (h *UserMeHandler) AcceptLegal(c *gin.Context) {
	claims := middleware.ClaimsFrom(c)
	if claims == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "No auth"})
		return
	}
	var req acceptLegalRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.ConsentVersion < 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "consent_version is required"})
		return
	}
	if h.legal == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Not found"})
		return
	}
	err := h.legal.Accept(c.Request.Context(), claims.UserID, req.ConsentVersion, domain.LegalConsentPrompt)
	switch {
	case err == nil:
		c.Status(http.StatusNoContent)
	case errors.Is(err, domain.ErrLegalConsentOutdated):
		cur, _ := h.legal.Current(c.Request.Context())
		c.JSON(http.StatusConflict, gin.H{"error": "The terms changed; reload and accept again", "code": "legal_consent_outdated", "consent_version": cur.ConsentVersion})
	default:
		respondError(c, err)
	}
}

func NewUserMeHandler(userSvc *user.Service, trafficSvc *traffic.Service, settings ports.ScopedSettings, groupSvc *group.Service, twofaSvc *twofa.Service, passkeySvc *passkey.Service, enroll *authpolicy.Service, renderSvc *render.Service) *UserMeHandler {
	h := &UserMeHandler{user: userSvc, traffic: trafficSvc, settings: settings, group: groupSvc, twofa: twofaSvc, passkey: passkeySvc, enroll: enroll, render: renderSvc}
	if renderSvc != nil { // a nil *Service inside the interface would not be nil
		h.previewer = renderSvc
	}
	return h
}

// WithRulesPreviewer replaces the personal-rules previewer (tests).
func (h *UserMeHandler) WithRulesPreviewer(p rulesPreviewer) *UserMeHandler {
	h.previewer = p
	return h
}

// degradations is the render service as a degradationReader, or nil: a nil
// *Service inside the interface would not be nil.
func (h *UserMeHandler) degradations() degradationReader {
	if h.render == nil {
		return nil
	}
	return h.render
}

func (h *UserMeHandler) Profile(c *gin.Context) {
	claims := middleware.ClaimsFrom(c)
	if claims == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "No auth"})
		return
	}
	u, err := h.user.Get(c.Request.Context(), claims.UserID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
			return
		}
		respondError(c, err)
		return
	}
	// Server-side derived: hide the "change password" affordance for SSO
	// users (no password to begin with) and for non-admin local users when
	// the admin has flipped DisallowUserPasswordChange on. Admins always
	// keep the option as a break-glass path.
	// `settings` = global (sub / branding / traffic, read below); `suEff` =
	// per-user effective (global ⊕ this user's group overrides) for the
	// group-scoped categories: emergency-access caps, 2FA method availability,
	// and login policy (password-change / personal-rules locks).
	settings, _ := h.settings.Load(c.Request.Context(), ports.UISettings{})
	suEff, suErr := h.settings.LoadForUser(c.Request.Context(), u, ports.UISettings{})
	canChangePassword := u.HasLocalPassword()
	if canChangePassword && u.Role != domain.RoleAdmin {
		if suErr == nil && suEff.DisallowUserPasswordChange {
			canChangePassword = false
		}
	}
	var emergencyStatus user.EmergencyAccessStatus
	if suErr == nil {
		emergencyStatus = user.EmergencyAccessStatusForUserWithTrafficLimit(u, suEff, time.Now(), h.trafficLimitExceeded(c.Request.Context(), u))
	}
	// Passkeys (best-effort): the sanitized credential list for the management
	// dialog. Never expose the raw credential record — only id/name/timestamps.
	passkeyAvailable := u.HasLocalPassword() && suErr == nil && suEff.PasskeyEnabled
	passkeyList := h.passkeyList(c.Request.Context(), u.ID)
	now := time.Now()
	access := u.AccessSnapshot(now)
	legalPending, _ := h.legalPending(c.Request.Context(), u)
	c.JSON(http.StatusOK, gin.H{
		"id":           u.ID,
		"display_name": u.DisplayName,
		"upn":          u.UPN,
		"sub_url":      h.subURL(c.Request, u.SubToken),
		// profile_name is the server-resolved SubProfileNameTemplate.
		// Exposing it pre-rendered means the frontend's buildImportURL
		// can drop {{ profile_name_encoded }} into deep links exactly
		// matching the Content-Disposition / Profile-Title strings the
		// subscription response itself carries — no client-side template
		// engine, no risk of the two surfaces drifting. MUST use the per-user
		// effective settings (suEff): sub_profile_name_template is group-
		// overridable, and the /sub render resolves it via LoadForUser, so a
		// global read here would drift the deep-link name from the served
		// Profile-Title for any group that overrides the template.
		"profile_name": render.RenderProfileName(suEff, u),
		// sub_update_interval_hours surfaces the admin-configured value so
		// import-URL templates can embed it (CMfA reads `update-interval`
		// from the intent URI in minutes; the frontend converts on render).
		"sub_update_interval_hours": suEff.SubUpdateIntervalHours, // group-scoped (matches the rendered sub)
		"sub_import_clients":        enabledImportApps(settings.SubClients),
		"sub_import_tutorial_url":   settings.SubImportTutorialURL,
		"quick_links":               enabledQuickLinks(settings.QuickLinks),
		"global_announcement":       visibleGlobalAnnouncement(settings.GlobalAnnouncement),
		"expire_at":                 u.ExpireAt,
		"traffic_limit_bytes":       u.TrafficLimitBytes,
		"traffic_reset_period":      u.TrafficResetPeriod,
		// Exposed so the user portal's traffic chart can hide range options
		// that exceed retention (e.g. don't offer "last 1 year" when the
		// admin has set TrafficHistoryDays to 90). Mirrors the admin chart's
		// rangeOptions filter; 0 means "no retention cap" (chart treats it
		// as unlimited).
		"traffic_history_days":    settings.TrafficHistoryDays,
		"enabled":                 u.Enabled,
		"account_status":          string(access.AccountStatus),
		"service_status":          string(access.ServiceStatus),
		"access":                  userAccessDTOFromSnapshot(access),
		"service_disabled_reason": string(u.ServiceDisabledReason),
		"service_disable_detail":  u.ServiceDisableDetail,
		"service_disabled_at":     u.ServiceDisabledAt,
		"can_change_password":     canChangePassword,
		// legal_pending: the account (role user only) has not accepted the
		// current terms and privacy version, so the SPA asks. Nothing is gated
		// on it.
		"legal_pending": legalPending,
		// 2FA self-service: totp_available means the admin has turned on
		// panel-wide enrollment AND the account has a local password (SSO-only
		// accounts can't enroll). totp_enabled is this user's current state.
		"totp_available": u.HasLocalPassword() && suErr == nil && suEff.TOTPEnabled,
		"totp_enabled":   u.TOTPEnabled,
		// recovery_codes_remaining drives the user portal's "recovery codes" surface:
		// it's shown whenever the account has any second factor (TOTP or passkey),
		// since recovery codes are now decoupled from TOTP. 0 = none left / not set up.
		"recovery_codes_remaining": h.recoveryRemaining(c.Request.Context(), u.ID),
		// must_enroll_2fa drives the frontend enrollment gate: the account is
		// required to set up a second factor (per-user / group / staff-wide) but
		// hasn't (no TOTP, no passkey). The backend hard-gate enforces the same.
		"must_enroll_2fa": h.mustEnroll2FA(c.Request.Context(), u),
		// Passkeys: passkey_available gates the "add passkey" affordance;
		// passkey_credentials is the sanitized list; passkey_enabled is whether
		// any are registered.
		"passkey_available":   passkeyAvailable,
		"passkey_enabled":     len(passkeyList) > 0,
		"passkey_credentials": passkeyList,
		// can_edit_personal_rules drives the portal's rules dialog: when
		// false the textarea renders read-only and the Save button hides.
		// PutRules asks the same question, so what the dialog offers is what
		// the save accepts.
		"can_edit_personal_rules": canEditPersonalRules(u, suEff, suErr),
		// has_personal_rules lets the portal leave the rules button out when
		// there is nothing to edit or read: self-service is off and the list
		// is empty. Rules an admin wrote for the user keep it visible, read-
		// only, because they still shape this user's subscription.
		"has_personal_rules": hasPersonalRules(u),
		// personal_rules_degraded: what the last subscription renders left out of
		// those rules (a line taken offline since they were saved), read from
		// memory. null when nothing.
		"personal_rules_degraded": degradedFlag(h.degradations(), u.ID),
		// Address-family preference for the subscription (ADR 0045): the user's
		// own choice ("" = follow the default) and what that resolves to for
		// them (user > group > global), so the portal can say what "default" is.
		"sub_address_family":           u.SubAddressFamily,
		"sub_address_family_effective": effectiveSubAddressFamily(u.SubAddressFamily, suEff, suErr),
		"sub_address_family_default":   defaultSubAddressFamily(suEff, suErr),
		"emergency_access": gin.H{
			"enabled":         emergencyStatus.Enabled,
			"available":       emergencyStatus.Available,
			"status":          emergencyStatus.Status,
			"reason":          emergencyStatus.Reason,
			"duration_hours":  emergencyStatus.DurationHours,
			"max_count":       emergencyStatus.MaxCount,
			"used_count":      emergencyStatus.UsedCount,
			"remaining":       emergencyStatus.Remaining,
			"emergency_until": emergencyStatus.Until,
			"quota_bytes":     emergencyStatus.QuotaBytes,
			"used_bytes":      emergencyStatus.UsedBytes,
		},
	})
}

// mustEnroll2FA reports whether the account is required to set up a second factor
// but hasn't. Best-effort: a checker/DB blip returns false so the profile still
// loads (the backend hard-gate is the real enforcement).
func (h *UserMeHandler) mustEnroll2FA(ctx context.Context, u *domain.User) bool {
	if h.enroll == nil {
		return false
	}
	must, err := h.enroll.MustEnroll(ctx, u)
	return err == nil && must
}

type userRelayStatus struct {
	Name         string     `json:"name"`
	OnlyLineName bool       `json:"only_line_name"`
	Status       string     `json:"status"` // "ok" | "down" | "unknown"
	CheckedAt    *time.Time `json:"checked_at,omitempty"`
	// TrafficFactorMilli is this relay line's multiplier (1000 = one-for-one).
	TrafficFactorMilli int `json:"traffic_factor_milli"`
	// NodeName is the node's display name as this line's subscription entry
	// carries it: "{{ factor }}" resolved with this line's factor, not the
	// direct line's.
	NodeName string `json:"node_name"`
	// Quality is the line's coarse link quality from the entry server's probes
	// ("ok", "degraded" or "down"; absent when it is not probed or unknown) and
	// RTTMS its median round trip. Nothing else about the probes crosses.
	Quality string `json:"quality,omitempty"`
	RTTMS   int    `json:"rtt_ms,omitempty"`
}

// userFamilyStatus is the coarse, per-address-family status of a node's direct
// line (ADR 0045 §5). Deliberately just family + bucket + time: the literal
// address and the probe detail never cross to a subscriber.
type userFamilyStatus struct {
	Family    string     `json:"family"` // "v4" | "v6"
	Status    string     `json:"status"` // "ok" | "down" | "unknown" | "not_probed"
	CheckedAt *time.Time `json:"checked_at,omitempty"`
}

type userNodeStatus struct {
	Name          string            `json:"name"`
	Region        string            `json:"region"`
	Status        string            `json:"status"` // landing status; retained for API compatibility
	CheckedAt     *time.Time        `json:"checked_at,omitempty"`
	ShowDirect    bool              `json:"show_direct"`
	RelayStatuses []userRelayStatus `json:"relay_statuses,omitempty"`
	// Families is the direct line's per-IP-family status; absent when the node
	// has no family addresses or its direct line is hidden from the user.
	Families []userFamilyStatus `json:"families,omitempty"`
	// TrafficFactorMilli is the multiplier of the node's direct line, in
	// thousandths (1000 = one-for-one): the portal shows a badge otherwise.
	// Each relay line carries its own.
	TrafficFactorMilli int `json:"traffic_factor_milli"`
}

// userStatusForNode produces the sanitized presentation model. Relay endpoint
// addresses/ports and failure details intentionally never cross this boundary.
func userStatusForNode(n *domain.Node) userNodeStatus {
	direct := n.EffectiveTrafficFactor()
	out := userNodeStatus{
		// Names resolve the opt-in "{{ factor }}" placeholder, so the portal
		// lists the names the subscription carries.
		Name: render.ReplaceFactorPlaceholder(n.DisplayName, direct), Region: n.Region,
		Status: coarseNodeStatus(n.HealthState), CheckedAt: n.HealthCheckedAt,
		ShowDirect:         !n.EffectiveHideDirect(),
		TrafficFactorMilli: direct,
	}
	if out.ShowDirect {
		for _, fh := range n.CurrentFamilyHealth() {
			out.Families = append(out.Families, userFamilyStatus{
				Family: fh.Family, Status: coarseNodeStatus(fh.State), CheckedAt: fh.CheckedAt,
			})
		}
	}
	for relayIndex, relay := range n.Relays {
		if !relay.Publishable() {
			continue
		}
		status := relayStatusForNode(n, relayIndex)
		out.RelayStatuses = append(out.RelayStatuses, status)
	}
	return out
}

func relayStatusForNode(n *domain.Node, index int) userRelayStatus {
	relay := n.Relays[index]
	port := relay.Port
	if port <= 0 {
		port = n.DesiredPort
	}
	factor := relay.EffectiveTrafficFactor()
	status := userRelayStatus{Name: render.ReplaceFactorPlaceholder(strings.TrimSpace(relay.Name), factor),
		OnlyLineName: relay.OnlyLineName, Status: "unknown", TrafficFactorMilli: factor,
		NodeName: render.ReplaceFactorPlaceholder(n.DisplayName, factor)}
	status.Quality, status.RTTMS = coarseProbeQuality(relay.Probe)
	for _, health := range n.RelayHealth {
		if health.Index == index && health.Address == relay.Address && health.Port == port {
			status.Status, status.CheckedAt = coarseNodeStatus(health.State), health.CheckedAt
			break
		}
	}
	return status
}

// ServerStatus returns a sanitized, per-node availability list for the nodes
// the caller can access through their group selector. Deliberately user-safe:
// only display name + region + a coarse status
// + last-checked time. It never leaks HealthDetail (internal panel/inbound
// error strings), the panel host's CPU/mem (that's the admin /server/status),
// panel URLs, inbound IDs, or any other group's nodes.
func (h *UserMeHandler) ServerStatus(c *gin.Context) {
	claims := middleware.ClaimsFrom(c)
	if claims == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "No auth"})
		return
	}
	// Resolve the user's visible nodes the SAME way RenderForUser does — via the
	// group selector — NOT via the ownership table. Post-migration the ownership
	// table is empty/dropped, so the old ownership-driven lookup returned zero nodes
	// and this panel rendered blank for every migrated user. NodesFor already returns
	// the enabled, tag-matched, de-duplicated node set, so no extra enabled/seen
	// filtering or per-inbound index is needed.
	u, err := h.user.Get(c.Request.Context(), claims.UserID)
	if err != nil {
		respondError(c, err)
		return
	}
	g, err := h.group.Get(c.Request.Context(), u.GroupID)
	if err != nil {
		respondError(c, err)
		return
	}
	// The same narrowed set the subscription renders: lines this group may not
	// see are never listed here either (ADR 0041).
	nodes, err := h.group.SubscriptionNodesFor(c.Request.Context(), g)
	if err != nil {
		respondError(c, err)
		return
	}
	out := make([]userNodeStatus, 0, len(nodes))
	for _, n := range nodes {
		if n == nil || n.Kind == domain.NodeKindSeparator || !n.Enabled {
			continue
		}
		status := userStatusForNode(n)
		if status.ShowDirect || len(status.RelayStatuses) > 0 {
			out = append(out, status)
		}
	}
	// Stable order: region, then name — matches how the subscription groups them.
	sort.Slice(out, func(i, j int) bool {
		if out[i].Region != out[j].Region {
			return out[i].Region < out[j].Region
		}
		return out[i].Name < out[j].Name
	})
	c.JSON(http.StatusOK, gin.H{"nodes": out})
}

// coarseNodeStatus collapses the internal NodeHealthState into the user-facing
// user-facing buckets, so the response doesn't reveal WHERE a failure is
// (panel vs inbound) — only that the node is up, down, or not yet probed.
func coarseNodeStatus(s domain.NodeHealthState) string {
	switch s {
	case domain.NodeHealthOK:
		return "ok"
	case domain.NodeHealthPanelUnreachable, domain.NodeHealthInboundMissing, domain.NodeHealthInboundDisabled, domain.NodeHealthUnreachable:
		return "down"
	case domain.NodeHealthNotProbed:
		// The probe deliberately did not run (the PSP host lacks IPv6 egress).
		// Its own bucket, so the portal can say "not checked" instead of
		// implying either health or failure.
		return "not_probed"
	case domain.NodeHealthInconclusive:
		// Explicit rather than left to default: a subscriber must not be told
		// a working node is down because our probe cannot see it, and must not
		// be told it is up either. Same bucket as "not yet probed", which is
		// what it honestly is from the portal's point of view.
		return "unknown"
	default:
		return "unknown"
	}
}

// enabledImportApps flattens the unified client registry into the flat list
// the portal expects: every app whose family AND itself are enabled, ordered
// by Sort. Deriving visibility from the family's Enabled flag is what
// guarantees a blocked client is never advertised for one-click import.
func enabledImportApps(families []ports.SubClientFamily) []ports.SubClientApp {
	out := make([]ports.SubClientApp, 0)
	for _, fam := range families {
		if !fam.Enabled {
			continue
		}
		for _, app := range fam.Apps {
			if app.Enabled {
				out = append(out, app)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Sort < out[j].Sort })
	return out
}

func enabledQuickLinks(links []ports.QuickLink) []ports.QuickLink {
	out := make([]ports.QuickLink, 0, len(links))
	for _, link := range links {
		if link.Enabled {
			out = append(out, link)
		}
	}
	return out
}

func visibleGlobalAnnouncement(a ports.GlobalAnnouncement) *ports.GlobalAnnouncement {
	if !a.Enabled || (strings.TrimSpace(a.Title) == "" && strings.TrimSpace(a.Content) == "") {
		return nil
	}
	return &a
}

func (h *UserMeHandler) EmergencyAccess(c *gin.Context) {
	claims := middleware.ClaimsFrom(c)
	if claims == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "No auth"})
		return
	}
	u, err := h.user.Get(c.Request.Context(), claims.UserID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
			return
		}
		respondError(c, err)
		return
	}
	res, err := h.user.UseEmergencyAccess(c.Request.Context(), claims.UserID, h.trafficLimitExceeded(c.Request.Context(), u))
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		case errors.Is(err, domain.ErrForbidden):
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
		case errors.Is(err, domain.ErrValidation):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		default:
			respondError(c, err)
		}
		return
	}
	// Single HasPendingSync query reused for both the header and the JSON field —
	// nothing writes sync_tasks between them.
	pendingSync := h.user.HasPendingSync(c.Request.Context(), claims.UserID)
	if pendingSync {
		c.Header("X-Sync-Pending", "1")
	}
	// Per-user effective: the emergency quota is group-scoped, so the grant
	// result must report this user's effective cap, not the global one.
	settings, _ := h.settings.LoadForUser(c.Request.Context(), res.User, ports.UISettings{})
	c.JSON(http.StatusOK, gin.H{
		"expire_at":       res.User.ExpireAt,
		"emergency_until": res.User.EmergencyUntil,
		"extended_from":   res.ExtendedFrom,
		"extended_until":  res.ExtendedUntil,
		"used_count":      res.UsedCount,
		"max_count":       res.MaxCount,
		"remaining":       res.Remaining,
		"quota_bytes":     int64(settings.EmergencyAccessQuotaGB * 1024 * 1024 * 1024),
		"used_bytes":      int64(0), // window just opened — UsedBytes is always 0 right after grant
		"sync_pending":    pendingSync,
	})
}

func (h *UserMeHandler) trafficLimitExceeded(ctx context.Context, u *domain.User) bool {
	if h == nil || h.traffic == nil || u == nil || u.TrafficLimitBytes <= 0 {
		return false
	}
	report, err := h.traffic.ReportFor(ctx, u.ID)
	return err == nil && report != nil && report.PeriodUsedBytes >= u.TrafficLimitBytes
}

func (h *UserMeHandler) Traffic(c *gin.Context) {
	claims := middleware.ClaimsFrom(c)
	if claims == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "No auth"})
		return
	}
	report, err := h.traffic.ReportFor(c.Request.Context(), claims.UserID)
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"user_id":               report.UserID,
		"permanent_total_bytes": report.PermanentTotalBytes,
		"period_used_bytes":     report.PeriodUsedBytes,
		"today_used_bytes":      report.TodayUsedBytes,
	})
}

func (h *UserMeHandler) TrafficHistory(c *gin.Context) {
	claims := middleware.ClaimsFrom(c)
	if claims == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "No auth"})
		return
	}
	period, since, until, err := parseTrafficHistoryQuery(c, paneltz.Location(c.Request.Context(), h.settings))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	report, err := h.traffic.HistoryFor(c.Request.Context(), claims.UserID, period, since, until)
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrValidation):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		default:
			respondError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"scope":   "user",
		"user_id": report.UserID,
		"period":  report.Period,
		"since":   report.Since,
		"until":   report.Until,
		"items":   historyItems(report.Items),
	})
}

func (h *UserMeHandler) GetRules(c *gin.Context) {
	claims := middleware.ClaimsFrom(c)
	if claims == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "No auth"})
		return
	}
	u, err := h.user.Get(c.Request.Context(), claims.UserID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
			return
		}
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"personal_rules": u.PersonalRules})
}

// canEditPersonalRules is the one answer to "may this account save its own
// personal rules", used by the profile flag and by PutRules alike. Admins
// always may, as with the password-change lock. For everyone else it is the
// per-user effective flag (group override over global), and when the settings
// cannot be read the answer is no: the dialog then shows the rules read-only,
// and the save must not go through behind it.
func canEditPersonalRules(u *domain.User, effective ports.UISettings, loadErr error) bool {
	if u.Role == domain.RoleAdmin {
		return true
	}
	return loadErr == nil && effective.AllowUserPersonalRules
}

// hasPersonalRules says whether the account has any personal rules to read.
// SetPersonalRules trims what it stores, but a row written before it did may
// hold only whitespace, and that is nothing to show either.
func hasPersonalRules(u *domain.User) bool {
	return strings.TrimSpace(u.PersonalRules) != ""
}

type updatePersonalRulesRequest struct {
	PersonalRules string `json:"personal_rules"`
}

func (h *UserMeHandler) PutRules(c *gin.Context) {
	claims := middleware.ClaimsFrom(c)
	if claims == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "No auth"})
		return
	}
	// Per-group lock: when the personal-rules editor is off (globally or for
	// this user's group) the user can still GET (read) but PUT is rejected.
	// The decision is canEditPersonalRules, the same one the profile hands the
	// dialog: admins are exempt, and a settings load error refuses.
	u, err := h.user.Get(c.Request.Context(), claims.UserID)
	if err != nil {
		respondError(c, err)
		return
	}
	settings, sErr := h.settings.LoadForUser(c.Request.Context(), u, ports.UISettings{})
	if !canEditPersonalRules(u, settings, sErr) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Personal rules editing is disabled by admin"})
		return
	}
	var req updatePersonalRulesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// Check what would be stored, before anything is: a text that cannot render
	// would break the user's own subscription. A clear (empty text) and a save
	// that changes nothing cannot newly break anything, so they skip the
	// render. The user's token is spent here, the admin path has none.
	if text := user.TrimPersonalRules(req.PersonalRules); text != "" && text != u.PersonalRules {
		if !checkPersonalRulesBeforeSave(c, h.previewer, u, text, true) {
			return
		}
	}
	if err := h.user.SetPersonalRules(c.Request.Context(), claims.UserID, req.PersonalRules); err != nil {
		switch {
		case errors.Is(err, domain.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		case errors.Is(err, domain.ErrValidation):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		default:
			respondError(c, err)
		}
		return
	}
	c.Status(http.StatusNoContent)
}

type updateSubAddressFamilyRequest struct {
	// A pointer so an absent field is a bad request rather than a silent reset
	// to "follow the default".
	SubAddressFamily *string `json:"sub_address_family"`
}

// PutSubAddressFamily sets the caller's own subscription address-family
// preference (ADR 0045): auto, v4, v6, both, or "" to follow the group / global
// default. It only ever writes the caller's own row.
func (h *UserMeHandler) PutSubAddressFamily(c *gin.Context) {
	claims := middleware.ClaimsFrom(c)
	if claims == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "No auth"})
		return
	}
	var req updateSubAddressFamilyRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.SubAddressFamily == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "sub_address_family is required"})
		return
	}
	if err := h.user.SetSubAddressFamily(c.Request.Context(), claims.UserID, *req.SubAddressFamily); err != nil {
		switch {
		case errors.Is(err, domain.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
		case errors.Is(err, domain.ErrValidation):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		default:
			respondError(c, err)
		}
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *UserMeHandler) ResetCredentials(c *gin.Context) {
	claims := middleware.ClaimsFrom(c)
	if claims == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "No auth"})
		return
	}
	res, err := h.user.ResetCredentialsAndSync(c.Request.Context(), claims.UserID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "User not found"})
			return
		}
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"sub_token": res.SubToken,
		"sub_url":   h.subURL(c.Request, res.SubToken),
		"uuid":      res.UUID,
	})
}

type changePasswordRequest struct {
	OldPassword string `json:"old_password" binding:"required"`
	NewPassword string `json:"new_password" binding:"required"`
}

func (h *UserMeHandler) ChangePassword(c *gin.Context) {
	claims := middleware.ClaimsFrom(c)
	if claims == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "No auth"})
		return
	}
	var req changePasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	u, err := h.user.Get(c.Request.Context(), claims.UserID)
	if err != nil {
		respondError(c, err)
		return
	}
	if !u.HasLocalPassword() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Account has no local password"})
		return
	}
	// Optional admin-controlled lock that prevents non-admin local users
	// from rotating their password through the panel UI. Admins always retain
	// the ability (used by the break-glass account when SSO is broken).
	if u.Role != domain.RoleAdmin {
		s, sErr := h.settings.LoadForUser(c.Request.Context(), u, ports.UISettings{})
		if sErr == nil && s.DisallowUserPasswordChange {
			c.JSON(http.StatusForbidden, gin.H{"error": "Password change is disabled for non-administrators"})
			return
		}
	}
	if _, err := h.user.VerifyLocalPassword(c.Request.Context(), u.UPN, req.OldPassword); err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Old password incorrect"})
		return
	}
	if err := h.user.SetPassword(c.Request.Context(), claims.UserID, req.NewPassword); err != nil {
		respondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *UserMeHandler) subURL(r *http.Request, token string) string {
	base := strings.TrimRight(resolveSubBaseForRequest(r.Context(), h.settings, r), "/")
	path := resolveSubPath(r.Context(), h.settings, token)
	if base == "" {
		return path
	}
	return base + path
}

// resolveSubBase returns the panel's public base URL from the DB settings.
// Empty means the caller may fall back to the current request's origin.
func resolveSubBase(ctx context.Context, s ports.SettingsReader) string {
	if s == nil {
		return ""
	}
	st, err := s.Load(ctx, ports.UISettings{})
	if err != nil {
		return ""
	}
	return st.SubBaseURL
}

func resolveSubBaseForRequest(ctx context.Context, s ports.SettingsReader, r *http.Request) string {
	if base := strings.TrimSpace(resolveSubBase(ctx, s)); base != "" {
		return base
	}
	return inferRequestBaseURL(r)
}

func inferRequestBaseURL(r *http.Request) string {
	if r == nil {
		return ""
	}
	// Only honour X-Forwarded-* when a trusted proxy set them (ProxyTrust
	// middleware). Otherwise an attacker could inject X-Forwarded-Host to poison
	// the sub URL handed to any user, and the SAML SP EntityID/ACSURL written on
	// an admin save in auto mode — fall back to the actual request host/scheme.
	trusted := middleware.ProxyHeadersTrusted(r.Context())
	var scheme string
	if trusted {
		scheme = firstForwardedValue(r.Header.Get("X-Forwarded-Proto"))
	}
	if scheme != "http" && scheme != "https" {
		if r.TLS != nil {
			scheme = "https"
		} else {
			scheme = "http"
		}
	}
	var host string
	if trusted {
		host = firstForwardedValue(r.Header.Get("X-Forwarded-Host"))
	}
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}

func firstForwardedValue(v string) string {
	if i := strings.IndexByte(v, ','); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}

func resolveSubPath(ctx context.Context, s ports.SettingsReader, token string) string {
	subPath := "sub"
	if s != nil {
		st, err := s.Load(ctx, ports.UISettings{SubPath: "sub"})
		if err == nil && strings.TrimSpace(st.SubPath) != "" {
			subPath = strings.Trim(strings.TrimSpace(st.SubPath), "/")
		}
	}
	if subPath == "" {
		subPath = "sub"
	}
	return "/" + subPath + "/" + token
}

// resolveSubPathFromSettings is the pre-loaded variant of resolveSubPath
// for callers that already hold a UISettings value — list handlers loop
// over rows and shouldn't re-load per row just to build the same /sub
// path prefix.
func resolveSubPathFromSettings(st ports.UISettings, token string) string {
	subPath := strings.Trim(strings.TrimSpace(st.SubPath), "/")
	if subPath == "" {
		subPath = "sub"
	}
	return "/" + subPath + "/" + token
}

// effectiveSubAddressFamily is the preference /sub renders for this user
// (user > group > global, ADR 0045). The user's own value is known without the
// scoped settings; the inherited one is not, so a settings load failure yields
// "" (unknown) rather than a confident but possibly wrong "auto".
func effectiveSubAddressFamily(own string, eff ports.UISettings, err error) string {
	if own = domain.NormalizeUserAddressFamily(own); own != "" {
		return own
	}
	if err != nil {
		return ""
	}
	return domain.ResolveAddressFamily("", eff.SubAddressFamily)
}

// defaultSubAddressFamily is what the user gets when they follow the default:
// the group's value over the global one, never their own choice. The portal
// names it next to "follow default". "" when the scoped settings could not be
// loaded.
func defaultSubAddressFamily(eff ports.UISettings, err error) string {
	if err != nil {
		return ""
	}
	return domain.ResolveAddressFamily("", eff.SubAddressFamily)
}
