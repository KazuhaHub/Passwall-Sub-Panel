package domain

import (
	"fmt"
	"strings"
	"time"
)

// EmailRules captures the runtime-configurable email domain used when
// constructing a 3X-UI client.email. A single suffix is shared by every
// user regardless of how they sign in — local password, SAML, OIDC. Loaded
// from UISettings.
type EmailRules struct {
	Domain string // e.g. "passwall.kazuhahub.com"
}

// SSO connection identifiers. Format is "<protocol>:<connection_name>" so
// the panel can grow into multiple SAML / OIDC tenants without a schema
// change — when that happens, connection_name comes from the saml/oidc
// config row and these constants stay only as defaults / local marker.
const (
	SSOProviderLocal      = "local"
	SSOProviderSAMLPrefix = "saml:"
	SSOProviderOIDCPrefix = "oidc:"
	SSOConnectionDefault  = "default"
)

// SSOProviderSAML / SSOProviderOIDC are the current well-known values for
// the single-connection deployment we ship today. EnsureSSO callers should
// build the string through these so changing the format later (e.g. swapping
// "default" for an admin-named connection) only touches the producer side.
const (
	SSOProviderSAML = SSOProviderSAMLPrefix + SSOConnectionDefault
	SSOProviderOIDC = SSOProviderOIDCPrefix + SSOConnectionDefault
)

// User is the panel-side logical user. One User maps to multiple 3X-UI clients
// (one per authorized inbound) via the ownership table.
type User struct {
	ID           int64
	UPN          string // display + local-login username; not used as SSO lookup key anymore
	Email        string // notification recipient; SSO uses the Email claim, not UPN
	PasswordHash string // bcrypt; present when the account has local-password login
	// SSOProvider is the SSO connection this account is bound to. "local"
	// for local-password accounts; "saml:<name>" / "oidc:<name>" once a
	// first-time SSO login has linked the row to an external identity.
	// Paired with SSOSubject as a composite uniqueness key so a UPN
	// rename in the IdP never re-maps a user to a different panel row.
	SSOProvider string
	// SSOSubject is the IdP-side stable identifier: SAML <NameID> for
	// SAML, the `sub` claim for OIDC. For local accounts we store the
	// UPN here so the (provider, subject) composite remains unique
	// across local rows too — no NULL handling needed.
	SSOSubject      string
	Role            Role
	SubToken        string // 32-byte base64url, subscription URL credential
	UUID            string // v4, used as the derivation seed for proxy passwords
	GroupID         int64
	EnabledRuleSets []string
	PersonalRules   string
	// SubAddressFamily is the user's own address-family preference for the
	// subscription (ADR 0045): "auto" | "v4" | "v6" | "both", or "" to follow
	// the group / global default.
	SubAddressFamily string
	ExpireAt         *time.Time
	// TrafficLimitBytes / IPLimit / DeviceLimit are the RESOLVED entitlements:
	// the user's own override if they have one, else their group's, else
	// unlimited. 0 = unlimited throughout, matching the panel-side encoding.
	//
	// Read these when you want the number. Do NOT write them expecting it to
	// persist — the stored value is Limits below, and a resolved value written
	// back would convert an inheriting user into an explicitly-pinned one.
	// The admin write path is a sparse pointer DTO (UpdateProfileInput) for
	// exactly this reason: a request that does not mention a limit does not
	// touch it. See domain/limits.go.
	TrafficLimitBytes int64
	IPLimit           int
	DeviceLimit       int
	// Limits is what is actually stored on the row: per-field overrides where
	// nil means "inherit from the group". This is the field the admin API and
	// the UI edit; the three above are derived from it on load.
	Limits             LimitOverrides
	TrafficResetPeriod ResetPeriod
	TrafficPeriodStart *time.Time
	// LifetimeUpBytes / LifetimeDownBytes / LifetimeTotalBytes accumulate
	// monotonically across 3X-UI restarts. The poll worker computes per-cycle
	// deltas against the previous snapshot and treats negative deltas (counter
	// reset on Xray restart) as "delta = current value", so these counters
	// never go backwards.
	//
	// They are CHARGED bytes: each server's delta is weighted by its traffic
	// factor before it is added, so every quota reader agrees on one figure.
	// At the default factor charged and raw are the same.
	LifetimeUpBytes    int64
	LifetimeDownBytes  int64
	LifetimeTotalBytes int64
	// RawLifetimeXxx accumulate the same deltas unweighted, for display only.
	// Nothing enforces against them.
	RawLifetimeUpBytes    int64
	RawLifetimeDownBytes  int64
	RawLifetimeTotalBytes int64
	// PeriodBaselineBytes is LifetimeTotalBytes at the moment TrafficPeriodStart
	// last advanced. Subtracting it from current LifetimeTotalBytes gives the
	// bytes used this period — O(1) memory math, no DB lookup. Pre-v3 this
	// was computed via LastBefore(period_start) on traffic_snapshots on every
	// query AND every poll cycle (one random-point read per user), and was
	// duplicated in both traffic.Service and mailer.Service. Now lifetime
	// counters + this baseline are the single source of truth.
	PeriodBaselineBytes int64
	// LifetimeBaselineAt marks when the poll worker last updated the lifetime
	// counters. It's the cutoff the bootstrap-delta logic uses: ownerships
	// created AFTER this point are genuinely new traffic (count their first
	// cumulative read); ownerships created BEFORE were already accounted for
	// in lifetime (skip their bootstrap to avoid double-counting). Decoupled
	// from UpdatedAt because that field gets touched by many unrelated edits.
	LifetimeBaselineAt *time.Time
	// DisplayName is the friendly name shown in panel UI (avatar label,
	// header, lists). Independent of UPN, which is the stable identifier.
	// SSO users get it from the SAML displayname claim on every login; for
	// local accounts the admin enters it on create/edit. UI falls back to UPN
	// when empty.
	DisplayName        string
	Remark             string
	Enabled            bool
	AutoDisabledReason AutoDisabledReason
	// DisableDetail stores additional context for an account-level disable reason
	// (e.g., an admin note). Proxy/subscription suspensions live in the
	// ServiceDisabled* fields below so they do not lock users out of the panel.
	DisableDetail string
	// ServiceDisabledReason gates subscription rendering and 3X-UI client enable
	// state without affecting panel login. It is used for states such as traffic
	// exhausted, blocked client, and admin-paused service.
	ServiceDisabledReason AutoDisabledReason
	ServiceDisableDetail  string
	ServiceDisabledAt     *time.Time
	// SelfRegistered marks an account created through the public self-service
	// signup flow (UPN = a user-chosen email). Because that UPN is
	// attacker-registerable, such a row must NOT be a silent first-time SSO
	// link target (see EnsureSSO) — otherwise pre-registering a victim's email
	// could shadow / hijack their incoming SSO identity. Admin- and
	// SSO-provisioned rows leave this false.
	SelfRegistered bool
	// BlockViolationCount tracks how many times the user attempted to use a blocked subscription client.
	BlockViolationCount int
	// LastBlockViolationAt is when BlockViolationCount was last incremented.
	// A polling client re-fetches every few minutes; without this, passive
	// polling alone would rack up violations and auto-disable a user who never
	// acted. The sub handler counts at most one violation per dedup window.
	LastBlockViolationAt *time.Time
	EmergencyUsedCount   int
	EmergencyUntil       *time.Time
	// EmergencyBaselineBytes snapshots LifetimeTotalBytes at the moment an
	// emergency-access window was granted. The traffic poll uses it to compute
	// "bytes consumed during this emergency window" and ends the window early
	// when the admin-configured EmergencyAccessQuotaGB is exhausted. Reset to
	// zero implicitly when EmergencyUntil is cleared (rollover, admin reset,
	// natural expiry).
	EmergencyBaselineBytes int64
	// TokenVersion is a monotonic counter the JWT issuer embeds in every
	// access/refresh token. Increment it to revoke every JWT issued
	// before "now" — used when admin disables the account, demotes the
	// role, or the user changes password. Middleware.RequireAuth compares
	// the claim against the live row and 401s on mismatch.
	TokenVersion int
	// TOTPEnabled reports whether the account has an activated authenticator
	// (TOTP) second factor. The secret + recovery codes themselves are NOT on
	// this struct — they're sensitive and only ever read/written through the
	// dedicated TOTP repo methods (encrypted/hashed at the persistence boundary).
	TOTPEnabled bool
	// LastOnlineAt is the most recent moment the user was seen using the
	// proxy, refreshed each traffic-poll cycle as the latest across the
	// user's clients of: the instant a panel reports for the client
	// (clientStats.lastOnline — 3X-UI 3.1.0+ and S-UI), or, where the panel
	// reports none (Passwall Node), the time of the poll that found the
	// client's counter advanced since its previous reading. The second is an
	// estimate: normally within a poll interval of the truth, but after a
	// panel or PSP outage it is the first poll back, whenever in the gap the
	// bytes really moved. Nil = never seen. Pointer so "never seen" is
	// distinguishable from "seen at unix epoch 0".
	LastOnlineAt *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// IsExpired reports whether ExpireAt is non-nil and earlier than t.
// PeriodUsed returns bytes consumed since the start of u's current traffic
// period. Pure O(1) memory math — derived from the monotonic lifetime
// counter and the baseline snapshotted at the last period rollover. Both
// fields are maintained by the traffic poll, so anyone holding a fresh
// User from the repo can call this without touching the DB. Pre-v3 this
// was duplicated between traffic.Service and mailer.Service, each running
// its own LastBefore(period_start) random-point query per user per call.
func (u *User) PeriodUsed() int64 {
	used := u.LifetimeTotalBytes - u.PeriodBaselineBytes
	if used < 0 {
		// Baseline > lifetime should be impossible in normal operation —
		// guard anyway so a single bad row can't make the dashboard show a
		// nonsense negative number.
		return 0
	}
	return used
}

func (u *User) IsExpired(t time.Time) bool {
	return u.ExpireAt != nil && t.After(*u.ExpireAt)
}

// EmergencyQuotaExhausted reports whether the user is inside an ACTIVE
// emergency-access window (granted after a traffic-exceeded auto-disable) yet
// has already spent the per-window quota. quotaBytes <= 0 means "no per-window
// cap" → never exhausted. The time-expired case (t >= EmergencyUntil) returns
// false here — that's handled separately as window-expiry. This mirrors the
// traffic-poll teardown / emergencyFloor math (used = LifetimeTotalBytes -
// EmergencyBaselineBytes, exhausted when used >= quotaBytes) so the /sub gate
// and the poll can't drift.
func (u *User) EmergencyQuotaExhausted(quotaBytes int64, t time.Time) bool {
	if quotaBytes <= 0 || u.EmergencyUntil == nil || !t.Before(*u.EmergencyUntil) {
		return false
	}
	if u.ServiceDisabledReason != DisabledTrafficExceeded && u.AutoDisabledReason != DisabledTrafficExceeded {
		return false
	}
	return u.LifetimeTotalBytes-u.EmergencyBaselineBytes >= quotaBytes
}

func (u *User) EmergencyActive(t time.Time) bool {
	return u != nil && u.EmergencyUntil != nil && u.EmergencyUntil.After(t)
}

func (u *User) TrafficExceeded() bool {
	return u != nil && u.TrafficLimitBytes > 0 && u.PeriodUsed() >= u.TrafficLimitBytes
}

func (u *User) AccountStatus() AccountStatus {
	return u.AccessSnapshot(time.Now()).AccountStatus
}

func (u *User) ServiceStatus(t time.Time) ServiceStatus {
	return u.AccessSnapshot(t).ServiceStatus
}

func (u *User) ProxyAccessEnabled(t time.Time) bool {
	return u.AccessSnapshot(t).ProxyEnabled
}

// EffectiveEnabled is the value the panel should publish to 3X-UI for the
// `enable` field. Distinct from the raw u.Enabled toggle because service-level
// suspensions and expiry gate proxy access independently of panel login:
//
//   - admin disabled                    → false (admin overrides everything)
//   - permanent user (no ExpireAt)      → u.Enabled
//   - ExpireAt in future                → u.Enabled
//   - ExpireAt in past, no emergency    → false (expired + no extension)
//   - ExpireAt in past, emergency live  → u.Enabled (emergency extends)
//   - service suspended                 → false (user can still log in)
//
// Without this gate, an expired-but-Enabled user would push enable=true,
// 3X-UI's own cron would re-disable on the past expiry timestamp, and the
// reconcile loop would keep "fixing" the same enable_mismatch every cycle
// (see the bug log on the v3.0.0-beta.20 release notes).
func (u *User) EffectiveEnabled(t time.Time) bool {
	return u.ProxyAccessEnabled(t)
}

// HasLocalPassword reports whether the user can authenticate through the
// panel's local UPN/password flow. SSO-linked pre-created accounts keep
// their password hash, so this deliberately does not mean "not SSO".
func (u *User) HasLocalPassword() bool {
	return u != nil && u.PasswordHash != ""
}

// ClientEmail builds the 3X-UI client.email for one (user, node) pair.
// Format: "u<userID>-n<nodeID>@<domain>", e.g. "u42-n5@psp.local".
//
// The node ID disambiguates per inbound. Although 3X-UI's own unique
// index is (inbound, email), several forks enforce email uniqueness
// across the whole panel — so the same user on two different inbounds
// of the same server would otherwise collide. Including the node ID
// guarantees collision-free emails regardless of fork.
//
// Using the panel-side user ID for the user part guarantees:
//   - uniqueness across local and SSO accounts regardless of the UPN value;
//   - stability — renaming a user does NOT change their 3X-UI emails,
//     so reconciliation never has to re-create the client;
//   - that Entra ID's opaque persistent NameID, however garbled, never
//     leaks into the 3X-UI client list.
//
// Cross-reference "u42-n5" with the admin user/node lists to find the
// human-readable names. Historically-imported clients keep their original
// email in the ownership table and do NOT go through this helper.
func (u *User) ClientEmail(nodeID int64, r EmailRules) string {
	suffix := r.Domain
	if suffix == "" {
		suffix = "psp.local"
	}
	return fmt.Sprintf("u%d-n%d@%s", u.ID, nodeID, suffix)
}

// Group is a user grouping that defines accessible nodes and render layout.
type Group struct {
	ID        int64
	Slug      string
	Name      string
	TagFilter TagFilter
	Layout    Layout
	Remark    string
	// Require2FA forces every local-password member of this group to enroll a
	// second factor (TOTP or passkey) before using the panel.
	Require2FA bool
	// Limits is the group's entitlement policy — the traffic quota and the two
	// connection caps every member inherits unless they override it. A nil
	// field states nothing and resolves to unlimited.
	//
	// This is the group carrying policy, which it already did (Require2FA
	// above, and the sparse setting overrides in OverridableScopeKeys). The
	// older claim that groups only carry node selection and layout was never
	// quite true and is no longer true at all.
	Limits GroupLimits
	// DestAllowlist is the group's destination allowlist: off (the zero value,
	// and what a group that never had one reads as), report or on. See
	// DestAllowlist.
	DestAllowlist DestAllowlist
	CreatedAt     time.Time
}

// TagFilter expresses a node selection rule.
//   - All=true matches every node (Mode + Tags ignored)
//   - no Tags at all matches nothing, whatever the Mode (Empty, ADR 0046)
//   - otherwise Tags is a list of conditions like "region:TW", "tag:reality",
//     "server:tw-hinet" combined under Mode semantics:
//     Mode == "" or "all" → AND (every condition must match)
//     Mode == "any"       → OR  (at least one condition must match)
type TagFilter struct {
	All  bool
	Tags []string
	// Mode is the conjunction over Tags. Empty defaults to "all" for
	// backwards compatibility with rows persisted before OR was added.
	Mode string
}

// Empty reports a filter that states no condition: it selects nothing.
func (f TagFilter) Empty() bool { return !f.All && len(f.Tags) == 0 }

// Layout is the group-level render layout that controls node ordering and
// visual separator placement.
type Layout struct {
	Separators          []Separator
	Sort                []SortEntry
	DefaultSortStrategy string // e.g. "by_region_then_id"
}

// Separator is a visual separator row (rendered as a 127.0.0.1:1 dummy proxy)
// inserted at a specific position in the node list.
type Separator struct {
	Position int    // 0-indexed; inserted before this position
	Name     string // display text, e.g. "🇹🇼 Premium" or "----- TW -----"
}

// SortEntry assigns an explicit weight to one node. Nodes not listed here
// follow the group's DefaultSortStrategy.
type SortEntry struct {
	NodeID int64
	Weight int
}

// Node is the panel-side metadata for a 3X-UI inbound (1:1 mapping).
// Protocol parameters (addr/port/TLS/Reality) are NOT stored here —
// those live in 3X-UI and are fetched on demand. Flow is the exception:
// the panel owns it so managed VLESS clients can be kept consistent.
//
// ServerAddress is the public hostname that clients dial. 3X-UI inbounds
// don't carry this on their own (their `listen` is a bind interface), so
// the panel records it explicitly here. Required for subscription rendering.
// NodeKind discriminates "real" 3X-UI-backed nodes from "separator"
// decoration entries the admin adds to visually group the subscription
// list (e.g. an entry titled "---- Taiwan HiNet ----"). Separators
// render as DIRECT proxies in client configs and never participate in
// traffic accounting or health probing — they exist purely for layout.
// Empty value is treated as NodeKindReal so existing rows in the DB
// stay valid without a backfill.
// SetConfigSyncState is the ONLY way this pair of fields should be written.
//
// The rule it enforces — stamp on the way in, clear on the way out, never
// re-stamp while still un-converged — is one line of logic that was going to
// be repeated at six call sites across five packages, which is how the state
// column itself ended up as six bare literals nobody could enumerate.
func (n *Node) SetConfigSyncState(state string, now time.Time) {
	n.ConfigSyncState = state
	switch state {
	case ConfigSyncSynced, ConfigSyncNeverCaptured:
		n.ConfigPendingSince = nil
	default:
		// Already un-converged: keep the original stamp so the age keeps
		// growing. A node that has been stuck for three days must not look
		// fifteen minutes old just because reconcile touched it again.
		if n.ConfigPendingSince == nil {
			t := now
			n.ConfigPendingSince = &t
		}
	}
}

// ConfigSyncLag reports how long this node has been un-converged, and whether
// that question has an answer at all. Converged nodes and rows written before
// the column existed both answer false rather than zero — a zero-length lag
// and an unknown one read identically on a dashboard, and only one of them is
// reassuring.
func (n *Node) ConfigSyncLag(now time.Time) (time.Duration, bool) {
	if n == nil || n.ConfigPendingSince == nil {
		return 0, false
	}
	return now.Sub(*n.ConfigPendingSince), true
}

// ConfigSyncState values. The whole set, because the admin UI colours a dot
// per state and falls back to the "never captured" wording for anything it
// does not recognise — so a state added here without matching frontend copy
// renders as a DIFFERENT, wrong label rather than as an obvious gap.
// TestConfigSyncStatesAreExhaustive and the frontend's own guard pin the two
// lists to each other.
const (
	// ConfigSyncNeverCaptured is the empty value: PSP holds no local snapshot,
	// so render live-fetches this node. Ordinary for a freshly imported node.
	ConfigSyncNeverCaptured = ""
	// ConfigSyncSynced means the last write PSP attempted succeeded. It does
	// NOT mean PSP and the panel agree right now — an operator's panel-side
	// edit between reconcile cycles leaves this untouched.
	ConfigSyncSynced = "synced"
	// ConfigSyncPending means a push failed and a retry is queued. The admin
	// tooltip says exactly that, so it must not outlive the queued task.
	ConfigSyncPending = "pending"
	// ConfigSyncFailed means the retries ran out and the task was cancelled:
	// nothing is pending and nothing will fix it without the operator.
	//
	// Split from Pending because the two demand different things from whoever
	// is reading the dot. Before this existed, a node whose push permanently
	// failed kept the Pending label — "配置下发待重试" / "Config push pending
	// retry" — describing a retry that had already been cancelled, forever.
	// The row was honest about the push having failed and dishonest about what
	// would happen next, which is this project's recurring defect wearing a
	// different hat.
	ConfigSyncFailed = "failed"
	// ConfigSyncDrift is DECLARED BUT NEVER WRITTEN today, and the admin UI
	// renders an orange dot for it that therefore cannot light up. Reconcile
	// detects a drift and repairs it inside the same call, so a node cannot
	// rest here — see docs/adr/0024 for why that changes once convergence
	// becomes asynchronous. Kept so the constant list matches what the UI can
	// draw, and so the day a writer appears it has a name to use.
	ConfigSyncDrift = "drift"
)

type NodeKind string

const (
	NodeKindReal      NodeKind = "real"
	NodeKindSeparator NodeKind = "separator"
)

// IsSeparator reports whether the Node is the decoration variant. Calls
// that need to skip layout-only rows (traffic poll, health probe,
// 3X-UI client sync) should gate on this rather than string-compare
// Kind directly.
func (n *Node) IsSeparator() bool {
	return n != nil && n.Kind == NodeKindSeparator
}

// PushExpireTime returns the 3X-UI expire_time (ms since epoch) that
// should be transmitted for u — i.e. MAX(ExpireAt, EmergencyUntil) so
// an active emergency-access window can extend the wall-clock expiry
// without panel having to mutate u.ExpireAt itself. Returns 0 ("no
// expiry") only when BOTH ExpireAt and EmergencyUntil are nil, which
// preserves the "permanent user" contract that 3X-UI uses for clients
// that never expire.
//
// Defined on *User in the domain package so every push path
// (user.pushClientConfigToAll, reconcile.checkOne, sync recovery
// flows) shares one source of truth — the v2.2.4 / v2.2.5 history
// taught that splitting this calculation across packages drifts and
// causes reconcile to fight traffic poll over the same field.
func (u *User) PushExpireTime() int64 {
	if u == nil {
		return 0
	}
	var effective time.Time
	has := false
	if u.ExpireAt != nil {
		effective = *u.ExpireAt
		has = true
	}
	if u.EmergencyUntil != nil && u.EmergencyUntil.After(effective) {
		effective = *u.EmergencyUntil
		has = true
	}
	if !has {
		return 0
	}
	return effective.UnixMilli()
}

type Node struct {
	ID            int64
	PanelID       int64
	InboundID     int
	DisplayName   string
	ServerAddress string
	Flow          string
	// DesiredProtocol / DesiredPort are PSP's authoritative endpoint intent.
	// Render, health and reverse-push read these fields; observation paths must
	// never write them. Empty/zero means no desired endpoint has been minted.
	DesiredProtocol string
	DesiredPort     int
	// ObservedProtocol / ObservedPort are the most recently confirmed values on
	// the serving node/panel. They may legitimately differ from desired while a
	// rollout is pending or rejected. NodeObservedEndpoint is the deliberately
	// narrow write shape used by report/probe paths. Native applied receipts
	// additionally compare a PSP-owned ConfigIntent guard; that guard is never
	// written back as desired state.
	ObservedProtocol string
	ObservedPort     int
	Region           string
	Tags             []string
	SortOrder        int
	Enabled          bool
	Kind             NodeKind
	CreatedAt        time.Time
	// LifetimeUpBytes / LifetimeDownBytes / LifetimeTotalBytes accumulate
	// monotonically across 3X-UI counter resets, mirroring the user-level
	// fields. Updated by the traffic poll worker.
	LifetimeUpBytes    int64
	LifetimeDownBytes  int64
	LifetimeTotalBytes int64
	// LastTraffic*Bytes is the LEGACY (≤v3.8) raw baseline: it held the sum of
	// the owned clients' cumulative counters. v3.9.0 sources node traffic from
	// the inbound's own up/down counter instead (LastInbound*Bytes below), so
	// these are frozen at their last client-sum value and no longer read/written
	// by the poll. Retained (not dropped) to avoid a column-drop migration.
	LastTrafficUpBytes    int64
	LastTrafficDownBytes  int64
	LastTrafficTotalBytes int64
	// LastInbound*Bytes is the v3.9.0 raw baseline for the node-delta math: the
	// most recently observed cumulative up/down of the node's 3X-UI INBOUND
	// (ports.Inbound.Up/Down), not a sum of clients.
	LastInboundUpBytes    int64
	LastInboundDownBytes  int64
	LastInboundTotalBytes int64
	// LastInboundCounterEpoch is non-zero for native agents. It makes an
	// explicit runtime reset seed a new baseline instead of relying on the
	// legacy panel's counter-decrease heuristic.
	LastInboundCounterEpoch uint64
	// LastInboundSeeded gates the FIRST observation of this node's inbound
	// counter. While false (a fresh row, an imported inbound, or a row upgraded
	// from ≤v3.8 where the source was client-sum), recordNodeStats seeds the
	// baseline with a ZERO delta — it never folds the inbound's pre-existing
	// cumulative counter into lifetime. PSP only counts traffic that flows while
	// it is managing the node, which is what makes the v3.8→v3.9 source switch
	// spike-free for EVERY row (including Lifetime==0 nodes), with no data
	// migration. Set true on the first poll; thereafter deltas accrue normally.
	LastInboundSeeded bool
	// Health is updated by the periodic health-check worker. Empty (zero
	// value) until the first probe runs. Lets the admin Nodes view show a
	// green/red dot without polling each 3X-UI live.
	HealthState     NodeHealthState
	HealthCheckedAt *time.Time
	// HealthDetail carries the panel/inbound error string for the most
	// recent failed probe; empty when healthy.
	HealthDetail string
	// ---- Inbound config snapshot (v3.5: PSP is the source of truth) ----
	//
	// PSP stores a faithful copy of the 3X-UI inbound's connection config so
	// subscription rendering reads purely from the local DB (zero live fetch)
	// and reconcile can push PSP's version back over server-side drift. The
	// stored set mirrors ports.InboundSpec field-for-field; clients[] is NOT
	// stored (it's materialised from the ownership table at push time and
	// merged with whatever live clients exist, so manually-created clients
	// are preserved). See docs/inbound-ownership.md.
	//
	// InboundSettings holds the protocol settings JSON with clients[] stripped
	// (SS/SS-2022 method + server PSK, VLESS/VMess decryption/fallbacks, etc.
	// all live alongside clients[] and survive the strip).
	InboundListen     string
	InboundRemark     string
	InboundSettings   string
	StreamSettings    string
	Sniffing          string
	Allocate          string
	InboundExpiryTime int64
	// ConfigSyncedAt is the last time the local snapshot was captured from or
	// pushed to 3X-UI. nil means "never captured" — render falls back to a
	// one-shot live fetch for such a node until the next poll backfills it.
	ConfigSyncedAt *time.Time
	// ConfigPendingSince is when this node FIRST stopped being converged —
	// nil whenever ConfigSyncState is synced or never-captured.
	//
	// Set once and not refreshed while the node stays un-converged, which is
	// the whole point: reconcile re-marks a stuck node pending on every cycle,
	// so a stamp rewritten on each write would reset the clock every fifteen
	// minutes and the age could never grow past one cycle. An operator needs
	// to tell ten seconds from three days, and that difference is the only
	// thing that says whether to wait or to go look.
	//
	// Deliberately NOT ConfigSyncedAt, which is already doing two jobs: it is
	// the "last captured" timestamp the admin UI renders, and it is the
	// optimistic-concurrency token sameSyncStamp compares to detect a
	// concurrent write. Overloading it a third time would break both.
	ConfigPendingSince *time.Time
	// ConfigSyncState is one of the ConfigSync* constants below. It was six
	// bare string literals across five packages until they drifted into
	// something a reader could not enumerate; the constants exist so the set
	// is closed and the frontend guard has something to compare against.
	ConfigSyncState string
	// ---- Managed certificate binding (v3.6.4) ----
	// CertSource discriminates how this inbound's TLS certificate is
	// provisioned; CertID points to the tls_certificates row when CertSource is
	// psp_managed. Empty/0 = unmanaged (manual / historical). The renewal worker
	// reverse-looks-up nodes by CertID to re-deploy a renewed certificate.
	CertSource CertSource
	CertID     int64
	// ---- Relay / transit lines (v3.8.0: 中转借点) ----
	//
	// A node's subscription normally renders one entry that dials ServerAddress
	// directly. Relays let the SAME landing be offered additionally through one
	// or more transit fronts (a 中转机 doing plain L4 forwarding, an encrypted
	// tunnel, or a CDN/优选IP edge — all indistinguishable to the client). Each
	// enabled line expands into its own subscription entry that reuses the
	// landing's protocol/credentials/TLS verbatim and only swaps the dialed
	// server/port (and optionally the TLS SNI / WS Host for CDN fronting). The
	// relay machine's actual forwarding is configured outside the panel.
	Relays []RelayLine
	// TrafficFactorMilli is the multiplier of this node's DIRECT line, in
	// thousandths; each relay line carries its own. nil is one-for-one.
	TrafficFactorMilli *int
	// HideDirect suppresses only the standalone direct subscription entry.
	HideDirect bool
	// AddressV4 / AddressV6 are the node's literal public address per IP family
	// (ADR 0045), "" when unset. ServerAddress stays what the original entry
	// dials; these only matter once a subscriber prefers a family. Validated by
	// NormalizeFamilyAddress.
	AddressV4 string
	AddressV6 string
	// ShowRelayStatus is retained for storage compatibility only. Relay status
	// is automatic for enabled lines. RelayHealth remains health-worker-owned.
	ShowRelayStatus bool
	RelayHealth     []RelayHealth
	// FamilyHealth is the health-worker-owned per-address-family probe snapshot
	// (ADR 0045 §5): one entry per non-empty AddressV4 / AddressV6. It is
	// display-only — it never feeds HealthState and never removes a variant from
	// a subscription. Written solely by NodeRepo.UpdateHealth.
	FamilyHealth []AddressFamilyHealth
	// EgressPanelID sends this node's users out through another Passwall Node
	// server: the node (on its own server, the entry) authenticates them and a
	// tunnel carries their traffic to that server (the exit), which connects to
	// the destination under the exit's own destination policy. 0 leaves from
	// the node's own server, as every node did before.
	EgressPanelID int64
	// EgressReady is loaded state, never stored: both servers have applied the
	// link this node leaves through, with this node bound to it. A node whose
	// egress is not ready is withheld from subscriptions (see EgressPublishable).
	EgressReady bool
	// EgressWithheld is loaded state, never stored: the probes of the tunnel
	// this node leaves through have been down long enough that, with
	// withholding on, the node is taken out of subscriptions (transit.probe.v1).
	// It is the default exit's link only. EgressProbe is that link's quality
	// for display, nil when it is not probed.
	EgressWithheld bool
	EgressProbe    *ProbeQuality
	// DestRoutes are the node's routes by destination (transit.route.v1) and
	// RoutesSent / RoutesApplied the digests of what the panel last sent its
	// server and what the server confirmed. All three are loaded state, never
	// written through the node row: the routes have their own store.
	DestRoutes    []DestRoute
	RoutesSent    string
	RoutesApplied string
	// ParentNodeID and ParentLineID make this node the hidden listener of a
	// tunnel-mode line (transit_tunnel.go): a listener on the entry server of its
	// own, left out of node lists and groups, whose users are the parent's. Both
	// are zero/empty on every ordinary node.
	ParentNodeID int64
	ParentLineID string
	// RoutesWithheld is why the panel is not sending this node: its routes
	// cannot be sent, and the node without them would send their destinations
	// through its default exit. "" while it is sent.
	RoutesWithheld string
}

// RoutesRunning reports whether the server confirmed the routes the panel last
// sent for this node.
func (n *Node) RoutesRunning() bool {
	return n != nil && n.RoutesSent != "" && n.RoutesSent == n.RoutesApplied
}

// EgressPublishable reports whether the node may appear in subscriptions as
// far as its exit is concerned. A node that leaves from its own server always
// may; one that leaves through another server only once the link is ready, so
// a subscriber is never handed a node whose traffic has nowhere to go.
//
// A node whose routes are being withheld is not published either: it is not
// running on its server, and handing out a node whose routed destinations have
// nowhere to go would be the leak the withholding exists to prevent.
func (n *Node) EgressPublishable() bool {
	return n != nil && (n.EgressPanelID == 0 || n.EgressReady) && n.RoutesWithheld == ""
}

// NodeObservedEndpoint is the only payload accepted by the observed endpoint
// writer. Keeping node ID and desired values out of this type makes accidental
// desired-state mutation impossible at the repository boundary.
type NodeObservedEndpoint struct {
	Protocol string
	Port     int
}

func (n *Node) ObservedEndpoint() NodeObservedEndpoint {
	if n == nil {
		return NodeObservedEndpoint{}
	}
	return NodeObservedEndpoint{Protocol: n.ObservedProtocol, Port: n.ObservedPort}
}

func (n *Node) EndpointInSync() bool {
	return n != nil && n.DesiredPort == n.ObservedPort &&
		strings.EqualFold(n.DesiredProtocol, n.ObservedProtocol)
}

// HasEnabledRelays reports whether this node currently has at least one relay
// that participates in subscription rendering and health display.
func (n *Node) HasEnabledRelays() bool {
	if n == nil {
		return false
	}
	for _, relay := range n.Relays {
		if relay.Publishable() {
			return true
		}
	}
	return false
}

// EffectiveHideDirect controls only the standalone direct entry's visibility.
func (n *Node) EffectiveHideDirect() bool {
	return n != nil && n.HideDirect
}

// EffectiveShowRelayStatus automatically exposes enabled relay endpoints.
func (n *Node) EffectiveShowRelayStatus() bool {
	return n.HasEnabledRelays()
}

// RelayLine is one transit front for a Node (see Node.Relays). It changes only
// the dialed endpoint; the protocol, UUID-derived credentials and transport
// come from the landing inbound unchanged.
type RelayLine struct {
	// ID is a stable subscription-line identity, independent of label/order.
	ID string
	// Name labels the rendered entry (e.g. "广州移动中转"). Falls back to
	// Address when empty, and is appended to the node name by default.
	Name string
	// OnlyLineName omits the parent node name from this entry's label.
	// Missing legacy values keep the default combined label.
	OnlyLineName bool
	// Address is the transit front's host the client dials instead of the
	// landing's ServerAddress.
	Address string
	// Port is the transit front's listen port. 0 means "reuse the landing's
	// inbound port" (common when the relay preserves the port via DNAT).
	Port int
	// SNI overrides the TLS server name / Reality serverName for this line.
	// Empty keeps the landing's — only needed when the front terminates TLS
	// on a different domain (CDN fronting). Not applied to plain L4 relays.
	SNI string
	// Host overrides the WebSocket Host header for this line. Empty keeps the
	// landing's. Same CDN-fronting use case as SNI.
	Host string
	// Domain is a CDN line's own CDN domain (RelayModeCDN, transit_cdn.go): the
	// name the CDN proxies. Address, SNI and Host are filled from it when the
	// line is saved and are the values clients use; this field only records
	// which name they came from, for the editor and for checking the landing's
	// certificate. Empty on every other line.
	Domain string `json:",omitempty"`
	// ClientTLS is whether clients use TLS to the CDN (SNI, fingerprint), apart
	// from whether the landing itself does: Cloudflare Flexible reaches a plain
	// origin over a TLS client connection, an HTTP port needs none. Set when the
	// line is saved (on for a CDN HTTPS port, off for an HTTP one), then the
	// administrator's own value. Nil on every other line.
	ClientTLS *bool `json:",omitempty"`
	// Enabled gates whether the line renders. A disabled line is kept in the
	// DB (so the admin can toggle it back) but produces no subscription entry.
	Enabled bool
	// Region and Tags label this line in subscriptions (flag, node sets,
	// placeholders) and narrow which groups receive it (ADR 0040, 0041).
	Region string
	Tags   []string
	// FollowNode is whether the line takes the node's Region and Tags at every
	// save of the node (ADR 0046) instead of keeping its own. The labels above
	// are always the effective ones, so nothing that reads them asks for this.
	// Nil is a request that does not say, or a row an older version wrote;
	// ResolveRelayLabels and the startup upgrade settle it.
	FollowNode *bool `json:",omitempty"`
	// RegionUnresolved / TagsUnresolved mark a field the request omitted. They
	// exist only between request parsing and ResolveRelayLabels; storage
	// refuses a line that still carries either marker.
	RegionUnresolved bool `json:"-"`
	TagsUnresolved   bool `json:"-"`
	// ModeUnresolved marks a request that omitted the mode: the saved line keeps
	// its own.
	ModeUnresolved bool `json:"-"`
	// EntryPanelID selects who runs the forwarding. 0 is an external entry:
	// the administrator forwards Address:Port to the landing outside the panel
	// (a relay machine, a CDN front). Non-zero is a managed entry: that
	// Passwall Node server relays Port to this node, and PSP publishes the
	// forward and gates the line on the server confirming it.
	EntryPanelID int64 `json:",omitempty"`
	// Mode is how the line is carried: "" is a raw port forward to the
	// landing's listener (直接转发, or an external entry), RelayModeTunnel is a
	// listener of its own on the entry that carries the traffic to the landing's
	// server through a tunnel (加密隧道, transit_tunnel.go), RelayModeCDN is a
	// CDN in front of the landing (transit_cdn.go). Fixed when the line is made;
	// forward and tunnel change only through the confirmed mode switch, a CDN
	// line never changes.
	Mode string `json:",omitempty"`
	// TunnelNodeID is the hidden listener node a tunnel-mode line is served by
	// (Node.ParentNodeID names the landing back). Owned by the node service.
	TunnelNodeID int64 `json:",omitempty"`
	// TunnelNode is loaded state, never stored: the listener node of a tunnel
	// line, nil for any other line or when the row is gone.
	TunnelNode *Node `json:"-"`
	// TrafficFactorMilli is this line's traffic multiplier in thousandths
	// (traffic_factor.go): what a user is charged per byte through this line,
	// whatever servers it passes. Absent is one-for-one; 0 is free.
	TrafficFactorMilli *int `json:",omitempty"`
	// SourceCIDRs are source addresses (canonical prefixes) the administrator
	// adds to this line's source set (source_guard.go): where a direct forward,
	// an external line or a CDN line's traffic reaches the landing from. Empty
	// adds nothing. A tunnel line has none.
	SourceCIDRs []string `json:",omitempty"`
	// SourceCIDRsUnresolved marks a request that omitted source_cidrs: the saved
	// line keeps its own, so an editor that does not know the field cannot clear
	// it.
	SourceCIDRsUnresolved bool `json:"-"`
	// SourceWithheld is loaded state, never stored: why the source guard keeps
	// this line out of subscriptions (domain.SourceWithheld*), or "".
	SourceWithheld string `json:"-"`
	// ManagedReady is loaded state, never stored: the entry server has applied
	// exactly the forward this line now asks for. Read it through Publishable.
	ManagedReady bool `json:"-"`
	// ProbeWithheld is loaded state, never stored: the entry server's probes of
	// this managed line's forward have been down long enough that, with
	// withholding on, the line is taken out of subscriptions. Probe is the
	// forward's quality for display, nil when it is not probed.
	ProbeWithheld bool          `json:"-"`
	Probe         *ProbeQuality `json:"-"`
	// Position is loaded state, never stored in the relays column: this line's
	// explicit place on the subscription sort scale (the one nodes.sort_order and
	// separators share), from the subscription_line_positions table. Nil means
	// the line was never positioned and stays right after its landing, as it
	// always did (PlaceFloatingLines). It is not in the JSON, so an editor that
	// rewrites the relays column can neither wipe nor forge it.
	Position *int `json:"-"`
}

// RelayHealth is a health-worker-owned snapshot for one relay endpoint. Index
// plus endpoint identity prevents a stale result from being shown after an
// admin reorders or edits the relay before the next health pass.
type RelayHealth struct {
	Index     int
	Address   string
	Port      int
	State     NodeHealthState
	CheckedAt *time.Time
}

// AddressFamilyHealth is the health-worker-owned probe result for one literal
// address family (Family "v4" or "v6") of a dual-stack node. State may be
// NodeHealthNotProbed when the PSP host itself cannot reach that family.
type AddressFamilyHealth struct {
	Family    string
	Address   string
	Port      int
	State     NodeHealthState
	Detail    string
	CheckedAt *time.Time
}

// SeparatorMode controls how a SeparatorEntry decides whether to appear
// in a given group's subscription. Two values:
//
//   - SeparatorModeGlobal:    visible in every group, position by SortOrder.
//   - SeparatorModeNodeBound: visible only when the group includes at least
//     one node from NodeIDs. Position is still SortOrder — NodeIDs only
//     gates visibility, not where it lands in the list.
type SeparatorMode string

const (
	SeparatorModeGlobal    SeparatorMode = "global"
	SeparatorModeNodeBound SeparatorMode = "node_bound"
)

// SeparatorEntry is a decoration row rendered as a DIRECT proxy in
// subscription documents, used to visually group nodes (e.g. an entry
// titled "----- Taiwan -----"). Lives in its own table (nodes_separator)
// separate from real 3X-UI-backed nodes so traffic / health / reconcile
// loops can iterate the Node list without ever needing a runtime
// IsSeparator() filter — replaces the v3.0.0-beta.6 design where a
// separator was a row in `nodes` with kind='separator' and a synthetic
// negative inbound_id.
//
// Visibility / position model (v3.0.0-rc.4):
//   - Mode=global:     always visible; position by SortOrder.
//   - Mode=node_bound: visible only when the rendered group's node list
//     contains at least one ID in NodeIDs. Position is still SortOrder.
//     NodeIDs only gates visibility, not placement.
//
// SortOrder shares the same integer scale as Node.SortOrder so admins can
// drag a separator into place between two real nodes in NodesView.
type SeparatorEntry struct {
	ID          int64
	DisplayName string
	SortOrder   int
	Enabled     bool
	Mode        SeparatorMode
	// NodeIDs is the relevant set of node IDs when Mode=node_bound. Empty
	// (with Mode=node_bound) means "never visible" — the explicit
	// hidden state, parallel to a node that's disabled.
	NodeIDs   []int64
	CreatedAt time.Time
}

// VisibleForNodes reports whether the separator should appear when the
// group being rendered contains the supplied node IDs. Encapsulates the
// global / node_bound precedence so callers don't reimplement it.
func (s *SeparatorEntry) VisibleForNodes(groupNodeIDs []int64) bool {
	if s == nil || !s.Enabled {
		return false
	}
	if s.Mode == SeparatorModeGlobal {
		return true
	}
	// node_bound: any intersection between NodeIDs and groupNodeIDs.
	if len(s.NodeIDs) == 0 || len(groupNodeIDs) == 0 {
		return false
	}
	wanted := make(map[int64]struct{}, len(s.NodeIDs))
	for _, id := range s.NodeIDs {
		wanted[id] = struct{}{}
	}
	for _, id := range groupNodeIDs {
		if _, ok := wanted[id]; ok {
			return true
		}
	}
	return false
}

// NodeHealthState classifies the outcome of the most recent health probe.
type NodeHealthState string

const (
	// NodeHealthUnknown is the initial value before any probe has run, and
	// also the value used when the node is disabled (we don't waste calls
	// on disabled nodes).
	NodeHealthUnknown NodeHealthState = ""
	// NodeHealthOK means the 3X-UI panel responded and the inbound exists
	// and is enabled.
	NodeHealthOK NodeHealthState = "ok"
	// NodeHealthPanelUnreachable means the 3X-UI panel itself didn't
	// respond (network, auth, or server-side error). The inbound's actual
	// state is unknown.
	NodeHealthPanelUnreachable NodeHealthState = "panel_unreachable"
	// NodeHealthInboundMissing means the panel responded but the inbound
	// ID is no longer present (deleted on the 3X-UI side).
	NodeHealthInboundMissing NodeHealthState = "inbound_missing"
	// NodeHealthInboundDisabled means the panel returned the inbound but
	// it's flagged off in 3X-UI — subscriptions will render it as a dead
	// proxy.
	NodeHealthInboundDisabled NodeHealthState = "inbound_disabled"
	// NodeHealthUnreachable means the inbound exists and is enabled in 3X-UI
	// (control-plane OK) but a TCP connection to the node's ServerAddress:Port
	// failed — i.e. the proxy endpoint isn't actually reachable from the panel
	// server. This is the data-plane probe layered on top of the inbound check.
	NodeHealthUnreachable NodeHealthState = "unreachable"
	// NodeHealthInconclusive means the probe RAN and could not decide. It is
	// deliberately distinct from NodeHealthUnknown ("" = never probed): a
	// detector that cannot see is not the same fact as a detector that has not
	// looked yet, and collapsing the two is how a blind probe starts reading as
	// a clean fleet.
	//
	// It exists because of connectionless UDP. A QUIC endpoint that answers our
	// version-negotiation probe is provably up; one that returns ICMP
	// port-unreachable is provably down; SILENCE is neither — it is a filtered
	// port, a dead host, or a live Hysteria2 server with obfuscation enabled
	// that is designed not to answer strangers. Reporting silence as "ok" (what
	// this code did until 2026-09-09) made the UDP probe structurally incapable
	// of ever saying anything but "up".
	//
	// Consumers must treat it as "not healthy" but NOT as an alert: an
	// obfuscated node is permanently unprobeable, and a detector that fires
	// forever on a condition nobody can fix trains its reader to ignore it.
	NodeHealthInconclusive NodeHealthState = "inconclusive"
	// NodeHealthNotProbed means the probe deliberately did NOT run — today only
	// for an IPv6 family address while the PSP host has no IPv6 egress (ADR 0045
	// §5). It is distinct from NodeHealthUnknown (never looked) and from
	// unreachable: the fault is on the observer's side, so it must never be
	// rendered or counted as a failure.
	NodeHealthNotProbed NodeHealthState = "not_probed"
)

// NodeTrafficSnapshot is the per-node analogue of TrafficSnapshot: a
// monotonic lifetime value at one point in time. Raw inbound counters are kept
// on Node.LastInbound* only as the baseline for the next delta calculation
// (v3.9.0; the legacy Node.LastTraffic* baseline is frozen, see Node).
type NodeTrafficSnapshot struct {
	ID         int64
	NodeID     int64
	UpBytes    int64
	DownBytes  int64
	TotalBytes int64
	CapturedAt time.Time
}

// HasTag reports whether the node carries an exact-match tag.
func (n *Node) HasTag(tag string) bool {
	for _, t := range n.Tags {
		if t == tag {
			return true
		}
	}
	return false
}

// XUIClientEntry is one row of the ownership table: it records which 3X-UI
// client a panel user owns. SyncSvc's write guard rejects any client write
// whose (PanelID, InboundID, ClientEmail) tuple does NOT appear here.
type XUIClientEntry struct {
	ID          int64
	UserID      int64
	PanelID     int64
	InboundID   int
	ClientEmail string
	ClientUUID  string
	CreatedAt   time.Time
	// Lifetime counters accumulate per-cycle deltas across 3X-UI counter
	// resets, mirroring the same fields on User / Node. Updated by the
	// traffic poll. Makes "top clients by all-time usage" a direct SQL
	// ORDER BY rather than a snapshot scan.
	LifetimeUpBytes    int64
	LifetimeDownBytes  int64
	LifetimeTotalBytes int64
	// LastRawXxx is the most recently observed raw 3X-UI cumulative counter,
	// used as the baseline for the next poll's monotonicDelta computation.
	// Zero on a fresh ownership row → the first poll treats the current
	// cumulative as the initial delta.
	LastRawUpBytes    int64
	LastRawDownBytes  int64
	LastRawTotalBytes int64
	// PeriodBaselineXxx is LifetimeXxx as it stood when the owning user's
	// TrafficPeriodStart last advanced — the per-client mirror of
	// User.PeriodBaselineBytes. Per-client period usage is LifetimeXxx minus
	// this; summed across a user's clients it equals the user's period usage
	// (the rollover sets each client's baseline to lifetime minus that cycle's
	// own delta, so the sum stays exact). Zero on a fresh ownership row and on
	// existing rows after an upgrade — in both cases period usage reads as
	// lifetime until the user's next rollover seeds it, which is correct for a
	// client created in the current period and self-heals for upgrades.
	PeriodBaselineUpBytes    int64
	PeriodBaselineDownBytes  int64
	PeriodBaselineTotalBytes int64
	// ChargedLifetimeBytes is LifetimeTotalBytes weighted by the server's
	// traffic factor delta by delta. The Lifetime / PeriodBaseline fields above
	// stay RAW.
	ChargedLifetimeBytes int64
}

// TrafficSnapshot captures the monotonic lifetime traffic of a panel user at
// one point in time. The poll worker derives these values from per-client raw
// counter deltas so a reset on one inbound cannot hide growth on another.
type TrafficSnapshot struct {
	ID         int64
	UserID     int64
	UpBytes    int64
	DownBytes  int64
	TotalBytes int64
	CapturedAt time.Time
}

// HourlyTraffic is one (entity, UTC-hour) delta bucket read from a *_hourly
// rollup table — already the consumed up/down/total within that hour (not a
// cumulative counter). BucketStart is the UTC hour start. Shared by the user
// and node hourly readers that back the traffic charts.
type HourlyTraffic struct {
	BucketStart time.Time
	UpBytes     int64
	DownBytes   int64
	TotalBytes  int64
}

// ClientTrafficSnapshot captures the raw cumulative counters for one managed
// 3X-UI client. User-level lifetime snapshots are derived from per-client
// deltas so a reset on one inbound cannot hide traffic on another inbound.
type ClientTrafficSnapshot struct {
	ID          int64
	UserID      int64
	PanelID     int64
	InboundID   int
	ClientEmail string
	UpBytes     int64
	DownBytes   int64
	TotalBytes  int64
	CapturedAt  time.Time
}

// ClientMatchKey is the (panel, inbound, email) tuple that uniquely identifies
// one managed 3X-UI client — i.e. one (user, node) pair, since the email
// encodes both. Used as a map key when correlating ownership rows with
// per-client snapshots (e.g. the per-node usage view's "today" baseline).
func ClientMatchKey(panelID int64, inboundID int, email string) string {
	return fmt.Sprintf("%d|%d|%s", panelID, inboundID, email)
}

// SubLog records one subscription URL fetch for diagnostics.
type SubLog struct {
	ID          int64     `json:"id"`
	UserID      int64     `json:"user_id"`
	UserUPN     string    `json:"user_upn,omitempty"`
	UserDisplay string    `json:"user_display,omitempty"`
	UserGroupID int64     `json:"user_group_id,omitempty"`
	IP          string    `json:"ip"`
	UA          string    `json:"ua"`
	ClientType  string    `json:"client_type"`
	AccessedAt  time.Time `json:"accessed_at"`
	// DeviceID is the keyed per-user digest of the client's declared x-hwid
	// (subdevice.Hasher), never the raw header; DeviceLabel is the sanitized
	// OS/version/model the same fetch declared. Both are admin-only, and the
	// sub-log API is staff-visible and serves this struct by embedding, so
	// they are NEVER serialized from here: an admin-only view copies them
	// into its own fields. "" = nothing declared, capture off, or a row that
	// predates capture.
	DeviceID    string `json:"-"`
	DeviceLabel string `json:"-"`
}

// AuditEntry is one immutable line in the admin audit log.
type AuditEntry struct {
	ID         int64     `json:"id"`
	Actor      string    `json:"actor"`
	Action     string    `json:"action"`
	Target     string    `json:"target"`
	BeforeJSON string    `json:"before_json"`
	AfterJSON  string    `json:"after_json"`
	IP         string    `json:"ip"`
	At         time.Time `json:"at"`
}

// AuthMethod and AuthOutcome classify an AuthEvent.
type AuthMethod string
type AuthOutcome string

const (
	AuthMethodLocal   AuthMethod = "local"
	AuthMethodSAML    AuthMethod = "saml"
	AuthMethodOIDC    AuthMethod = "oidc"
	AuthMethodPasskey AuthMethod = "passkey"

	AuthOutcomeSuccess AuthOutcome = "success"
	AuthOutcomeFailure AuthOutcome = "failure"
)

// Auth failure reason codes (AuthEvent.Reason). Single source of truth shared by
// the producer (login handler) and the consumer (lockout/captcha guard, which
// counts failures via AuthEventRepo.RecentAuthFailures) so the two can't drift.
//
//   - AuthReasonInvalidCredentials is the genuine brute-force signal the guard
//     counts toward the captcha/lockout thresholds.
//   - AuthReasonLockedOut marks a request the guard itself rejected because the
//     scope was already locked. It is deliberately NOT a counted reason, so the
//     lock window anchors on the real credential failures and can't slide
//     forward forever as locked-out retries keep arriving.
const (
	AuthReasonInvalidCredentials = "invalid_credentials"
	AuthReasonLockedOut          = "locked_out"
	// AuthReason2FAInvalid marks a wrong second-factor code (TOTP / recovery /
	// emailed code) at the 2FA login step. Counted PER ACCOUNT (across all source
	// IPs) toward a 2FA verification lockout, so an attacker who already has the
	// password can't grind TOTP from many IPs — the per-IP login limiter wouldn't
	// stop that distributed guessing.
	AuthReason2FAInvalid = "2fa_invalid"
	// AuthReason2FALockedOut marks a 2FA attempt the guard itself rejected because
	// the account was already 2FA-locked. Like AuthReasonLockedOut it is NOT a
	// counted reason, so the lock window can't slide forward forever.
	AuthReason2FALockedOut = "2fa_locked_out"
)

// AuthEvent is one authentication attempt — a login via any method, success or
// failure. First-class and separate from AuditEntry so logins are queryable by
// method / outcome / user and retained on their own schedule. (Token refresh
// stays in the generic audit log, not here.) Region is resolved from IP at view
// time, never stored — same as AuditEntry / SubLog.
type AuthEvent struct {
	ID      int64       `json:"id"`
	UserID  int64       `json:"user_id,omitempty"` // 0 when the attempt couldn't be resolved to a user
	UPN     string      `json:"upn"`               // resolved (success) or attempted (failure) identifier
	Method  AuthMethod  `json:"method"`
	Outcome AuthOutcome `json:"outcome"`
	Reason  string      `json:"reason,omitempty"` // failure reason code; "" on success
	IP      string      `json:"ip"`
	UA      string      `json:"ua,omitempty"`
	At      time.Time   `json:"at"`
}

// AuthToken is a one-time, hashed, TTL-bounded credential for self-service auth
// flows — password recovery now, email verification later. A row carries either
// a long random link token (TokenHash) OR a short OTP code (CodeHash) depending
// on the configured delivery, never the raw value. Single-use: UsedAt is
// stamped the moment it's consumed.
type AuthToken struct {
	ID        int64
	UserID    int64  // 0 when not yet tied to a user (email_verify pre-account)
	Purpose   string // AuthTokenPurpose*
	TokenHash string // sha256 hex of the link token; "" for OTP delivery
	CodeHash  string // sha256 hex of the OTP code; "" for link delivery
	Email     string // recipient address the token was sent to
	ExpiresAt time.Time
	UsedAt    *time.Time
	CreatedAt time.Time
}

// AuthToken purposes.
const (
	AuthTokenPurposePasswordReset = "password_reset"
	AuthTokenPurposeEmailVerify   = "email_verify"
	// AuthTokenPurposeLogin2FA is a one-time code emailed to complete the login
	// 2FA challenge when the admin enables email as an alternative factor.
	AuthTokenPurposeLogin2FA = "login_2fa"
)

// PasskeyCredential is one registered WebAuthn credential (a "passkey") bound to
// a local-password account. Credential holds the full opaque webauthn.Credential
// record as JSON (the library's recommended storage shape — preserving it intact
// is what keeps re-verification, the clone/sign-count check, and AAGUID working);
// CredentialID (base64url of the raw credential ID) is the globally-unique lookup
// key used by discoverable (usernameless) login; SignCount is denormalized out of
// the record so the repo can gate the anti-rollback update on it. Name is a
// user-chosen label. The public key is not a secret, so nothing here is encrypted.
type PasskeyCredential struct {
	ID           int64
	UserID       int64
	CredentialID string // base64url(raw credential id); globally unique
	Credential   []byte // JSON of the full webauthn.Credential record
	SignCount    int64
	Name         string
	CreatedAt    time.Time
	LastUsedAt   *time.Time
}

// SAMLLoginRequest is one SP-initiated SAML login: the server-side record that
// makes "we really did start this login, in this browser, under this
// configuration" a fact rather than a claim the request makes about itself.
//
// Only hashes are stored. RelayState round-trips through the IdP and is
// therefore attacker-controlled, so the raw token is never persisted — a stolen
// database row must not be replayable as a login — and the browser binding
// random is likewise kept only as a digest.
type SAMLLoginRequest struct {
	// TokenHash is SHA-256 hex of the RelayState token, and the primary key.
	TokenHash string
	// BrowserHash is SHA-256 hex of the per-request binding random that is also
	// set as a host-only cookie. A different browser holding the same token
	// cannot complete the login without it.
	BrowserHash string
	// RequestID is the AuthnRequest ID. The ACS passes exactly this value as the
	// only possible request ID, so a Response cannot nominate its own.
	RequestID string
	// ConfigDigest is a deterministic digest of the effective SAML
	// configuration at the moment the login started, so a request begun under
	// one set of trust and mapping rules cannot be completed under another.
	ConfigDigest string
	// ReturnTo is an already-sanitised in-site path. It is re-sanitised before
	// the redirect, and it never comes from the ACS payload.
	ReturnTo string
	// CreatedAt and ExpiresAt are UTC. ExpiresAt is the only expiry that counts;
	// a cookie's MaxAge is browser housekeeping.
	CreatedAt time.Time
	ExpiresAt time.Time
	// ConsumedAt is set when the request is claimed. Consumed rows are kept
	// until the window closes, so a replayed POST lands on "already used"
	// rather than "unknown token".
	ConsumedAt *time.Time
}

// Consumed reports whether this request has already been claimed.
func (r *SAMLLoginRequest) Consumed() bool { return r != nil && r.ConsumedAt != nil }

// GeoLocation is a resolved geolocation for an IP. Empty name fields mean
// "unknown" (private/reserved IP, lookup disabled, or provider failure).
// CountryCode is ISO 3166-1 alpha-2 (e.g. "HK"); the frontend renders the
// flag from it.
//
// Only the four names reach JSON. The sub-log, audit and auth-event views
// serve this type verbatim, and their bytes must not change. The fields
// after them are for in-memory judging; evidence exposes what it needs of
// them through its own fields, and coordinates never leave memory.
type GeoLocation struct {
	CountryCode string `json:"country_code"`
	Country     string `json:"country"`
	Region      string `json:"region"`
	City        string `json:"city"`
	// RegionCode is Region's ISO 3166-2 code without the country prefix
	// ("GD"), as the database gave it; normalize with NormalizeRegionCode.
	RegionCode string `json:"-"`
	// Latitude/Longitude place the NETWORK (WGS84), a pair or none; (0, 0)
	// means none. AccuracyRadiusKm is the database's radius around it, 0 =
	// none given (not "exact"). In memory only: see GeoPoint.
	Latitude         float64 `json:"-"`
	Longitude        float64 `json:"-"`
	AccuracyRadiusKm int     `json:"-"`
}

// Empty reports whether nothing useful was resolved. It reads the four names
// only, mirroring authcore's Location.Empty: a record carrying a region code
// or coordinates but no name is still "nothing resolved", as it was before
// those fields existed, so the geo service keeps dropping it.
func (g GeoLocation) Empty() bool {
	return g.CountryCode == "" && g.Country == "" && g.Region == "" && g.City == ""
}

// SyncTask is a persistent retryable operation that must change a 3X-UI
// panel before the panel-side state can be considered complete.
type SyncTask struct {
	ID         int64          `json:"id"`
	Type       SyncTaskType   `json:"type"`
	Status     SyncTaskStatus `json:"status"`
	TargetType string         `json:"target_type"`
	TargetID   int64          `json:"target_id"`
	Summary    string         `json:"summary"`
	Payload    string         `json:"payload"`
	LastError  string         `json:"last_error"`
	Attempts   int            `json:"attempts"`
	NextRunAt  time.Time      `json:"next_run_at"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
	FinishedAt *time.Time     `json:"finished_at"`
}

// RuleSet is one rules shard stored in the DB.
type RuleSet struct {
	Slug string
	// Revision is read-only: the first 16 hex chars of the SHA-256 of the
	// rule set's file bytes as stored on disk. The YAML adapter fills it on
	// read and after a save; it is never written into the file, so a hand
	// edit on disk changes it too. Used for optimistic-concurrency saves.
	Revision string `yaml:"-" json:"-"`
	Name     string
	Sort     int
	Enabled  bool
	// DirectSubscriptionDomain prepends a rule for the hostname in
	// UISettings.SubBaseURL so clients fetch their next subscription directly.
	// The hostname is resolved at render time so changing the public URL does
	// not leave a stale domain in a ruleset file.
	DirectSubscriptionDomain bool
	// DirectNodeAddresses puts DIRECT rules for the addresses the user's own
	// subscription entries dial ahead of every other rule, personal rules
	// included. A client never routes its own connection to a node through its
	// rules, but a second proxy layer in front of it (a router running the same
	// subscription) does, and would otherwise send that connection through
	// another node. The addresses come from the render, so nothing goes stale.
	DirectNodeAddresses bool
	ProxyGroupOrder     []string
	// ProxyGroupMembers optionally overrides the generated choices for an
	// individual policy group. A nil/empty map preserves the legacy
	// name-based defaults in render.proxyGroupChoices.
	ProxyGroupMembers map[string][]ProxyGroupMember
	// ProxyGroupOptions optionally changes the generated proxy group type and
	// its health-check settings. Missing entries preserve the legacy select
	// behavior. sing-box maps url-test to urltest; unsupported types and fields
	// keep their selector behavior or are silently omitted.
	ProxyGroupOptions map[string]ProxyGroupOptions
	// Content is the single PSP rule stream. Mihomo consumes the original
	// Mihomo-style lines; the sing-box compiler translates only rule types it
	// supports and ignores Mihomo-only control-flow rules.
	Content string
	// MihomoSubRules and MihomoRematchOutbounds are emitted only for Mihomo.
	// Slices preserve the administrator's display order while still allowing
	// duplicate-name validation before the structures become YAML maps.
	MihomoSubRules         []MihomoSubRule
	MihomoRematchOutbounds []MihomoRematchOutbound
}

// MihomoSubRule is one named Mihomo sub-rules entry. Content is a raw YAML
// sequence fragment using the same line format as RuleSet.Content.
type MihomoSubRule struct {
	Name    string `json:"name" yaml:"name"`
	Content string `json:"content" yaml:"content"`
}

// MihomoRematchOutbound describes Mihomo's built-in rematch outbound. At
// least one target must be set; both may be used together.
type MihomoRematchOutbound struct {
	Name              string `json:"name" yaml:"name"`
	TargetRematchName string `json:"target_rematch_name,omitempty" yaml:"target_rematch_name,omitempty"`
	TargetSubRule     string `json:"target_sub_rule,omitempty" yaml:"target_sub_rule,omitempty"`
}

// ProxyGroupMember is one ordered choice in a generated Mihomo/sing-box
// selector. Kind is one of: builtin, proxy_group, node, line, node_set, rematch.
// NodeID is used only by node; Value carries the builtin/group/rematch name
// or a node-set selector (remaining, region:XX, tag:name).
type ProxyGroupMember struct {
	Kind   string `json:"kind" yaml:"kind"`
	Value  string `json:"value,omitempty" yaml:"value,omitempty"`
	NodeID int64  `json:"node_id,omitempty" yaml:"node_id,omitempty"`
	LineID string `json:"line_id,omitempty" yaml:"line_id,omitempty"`
}

// ProxyGroupOptions configures one generated proxy group. Pointer
// scalars preserve the distinction between an omitted value (use the panel
// default) and an explicit zero, which is meaningful for interval.
type ProxyGroupOptions struct {
	Type      string `json:"type" yaml:"type"`
	URL       string `json:"url,omitempty" yaml:"url,omitempty"`
	Interval  *int   `json:"interval,omitempty" yaml:"interval,omitempty"`
	Lazy      *bool  `json:"lazy,omitempty" yaml:"lazy,omitempty"`
	Timeout   *int   `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	Tolerance *int   `json:"tolerance,omitempty" yaml:"tolerance,omitempty"`
	Strategy  string `json:"strategy,omitempty" yaml:"strategy,omitempty"`
}

// Template is one Clash/Sing-box config template stored under config/templates/.
type Template struct {
	Slug            string
	Name            string
	ClientType      ClientType
	IsDefault       bool
	RuleSets        []string
	ProxyGroupOrder []string
	Content         string // contains placeholders such as {{ proxies }}, {{ proxy_groups }}, {{ rules_common }}
}

// PanelKind identifies the upstream implementation behind a registered panel.
// Keep these stable: values are persisted in xui_panels.kind and are part of
// the admin API. The table keeps its historical name for a zero-downtime,
// additive migration; the domain model is intentionally generic.
type PanelKind string

const (
	PanelKind3XUI PanelKind = "3xui"
	PanelKindSUI  PanelKind = "sui"
	PanelKindPSP  PanelKind = "psp"
)

// NormalizePanelKind maps an empty legacy value to 3X-UI. Every panel row that
// predates the pluggable-adapter layer therefore keeps its existing behaviour
// without a data backfill.
func NormalizePanelKind(kind PanelKind) PanelKind {
	switch kind {
	case PanelKindSUI, PanelKindPSP:
		return kind
	case PanelKind3XUI, "":
		return PanelKind3XUI
	default:
		return kind
	}
}

// XUIAuthMethod selects how the client authenticates to a panel. It retains
// its historical name for API/source compatibility. Adapters may support only
// a subset (S-UI, for example, uses token auth for its external API).
type XUIAuthMethod string

const (
	// XUIAuthAuto is the legacy/default behavior: use the Bearer token when one
	// is set, otherwise fall back to username/password cookie login. Existing
	// rows (no stored method) resolve to this.
	XUIAuthAuto XUIAuthMethod = ""
	// XUIAuthToken forces Bearer-token auth.
	XUIAuthToken XUIAuthMethod = "token"
	// XUIAuthPassword forces username/password cookie auth even if a token is
	// also stored (so switching modes doesn't require clearing the token).
	XUIAuthPassword XUIAuthMethod = "password"
)

// Panel holds the connection credentials for one upstream panel. Adapter-
// specific behaviour lives behind ports.PanelClient; services should branch
// on capabilities rather than on Kind wherever possible.
type Panel struct {
	ID       int64
	Kind     PanelKind
	Name     string
	URL      string
	APIToken string // preferred: Bearer token auth
	Username string // fallback: 3X-UI panel username/password cookie session
	Password string
	Remark   string
	Region   string
	Tags     []string
	// UpdateChannel is a Passwall Node-only release preference, not an automatic
	// update policy. Empty legacy values resolve to stable via Effective().
	UpdateChannel PanelUpdateChannel
	// AuthMethod chooses Bearer-token vs username/password explicitly. Empty
	// (XUIAuthAuto) keeps the legacy infer-from-presence behavior for rows
	// written before this field existed.
	AuthMethod XUIAuthMethod
	// InsecureSkipVerify disables TLS certificate verification when dialing this
	// panel — for 3X-UI behind a self-signed / mismatched cert. Off by default;
	// scoped to this one panel's HTTP client.
	InsecureSkipVerify bool

	// Version-identity snapshot, written by the boot-time compat probe
	// (v3.6.0-beta.1) and refreshed on demand from admin actions. Empty
	// strings / nil mean "never probed" or "last probe failed" — version.CheckXUI
	// treats that as CompatUnknown rather than a hard error. PanelVersion is
	// the 3X-UI release ("3.1.0"); XrayVersion is the xray-core binary
	// ("26.5.9"); VersionCheckedAt is the timestamp of the last successful
	// probe.
	PanelVersion     string
	XrayVersion      string
	VersionCheckedAt *time.Time

	// IPLimitEnforcement is the last answer from this node's fail2ban probe:
	// whether a limitIp PSP pushes here does anything at all. It is a fact
	// about the NODE, not about the panel's API surface, which is why it is
	// stored beside the version snapshot rather than derived from a capability.
	// Unknown covers never probed, probe failed, and panel older than 3.7.0.
	// IPLimitProbedAt is nil until the first probe answers; a stale timestamp
	// with an Enforcing state is how a node that lost fail2ban stays visible.
	IPLimitEnforcement IPLimitEnforcement
	IPLimitProbedAt    *time.Time

	// AuditCollect is how much this Passwall Node server records of what its
	// destination rules did. Only meaningful for Kind == psp. It is written
	// ONLY through the native-metadata writer: a whole-row Save never touches it
	// (an admin editing the server's credentials must not reset a privacy
	// choice), and Create normalises empty to the default.
	AuditCollect AuditCollect

	// DestResolve is how this Passwall Node server's routing treats a hostname
	// against IP rules (as_is or on_demand). Only meaningful for Kind == psp,
	// and written ONLY through the native-metadata writer, like AuditCollect.
	DestResolve DestResolve
}

// XUIPanel is a compatibility alias. New code should use Panel; retaining the
// alias lets the adapter refactor land without a high-risk all-at-once rename
// across repositories, services, tests, and external integrations.
type XUIPanel = Panel

// CertStatus is the lifecycle state of a PSP-managed TLS certificate
// (cert_source=psp_managed).
type CertStatus string

const (
	CertStatusPending CertStatus = "pending" // created; issuance not yet completed
	CertStatusActive  CertStatus = "active"  // issued and currently valid
	CertStatusFailed  CertStatus = "failed"  // last issuance/renewal attempt failed
	CertStatusExpired CertStatus = "expired" // DERIVED for display: active but past NotAfter (never stored)
)

// CertSource discriminates how a node's inbound TLS certificate is provisioned.
type CertSource string

const (
	CertSourceUnset     CertSource = ""            // historical / hand-managed (default)
	CertSourceManual    CertSource = "manual"      // admin hand-filled file path or inline PEM
	CertSourceFromPanel CertSource = "from_panel"  // file paths pulled from the panel's getWebCertFiles (3.2.7+)
	CertSourceManaged   CertSource = "psp_managed" // a PSP-managed ACME cert, inlined on deploy
)

// TLSCertificate is a PSP-managed ACME certificate. PSP owns its full lifecycle
// (DNS-01 issuance, renewal, and inline deploy into bound inbounds). CertPEM and
// KeyPEM are encrypted at rest. Domains is the SAN list and may include a
// wildcard (e.g. "*.example.com"), which DNS-01 supports.
type TLSCertificate struct {
	ID              int64
	Name            string
	Domains         []string
	ACMEAccountID   int64
	DNSCredentialID int64
	CertPEM         string // fullchain (leaf + issuer)
	KeyPEM          string // private key
	Status          CertStatus
	LastError       string
	NotBefore       *time.Time
	NotAfter        *time.Time // leaf expiry — drives the renewal threshold
	Fingerprint     string     // leaf SHA-256, for content-diff-gated redeploy
	AutoRenew       bool
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// CertEventKind is the lifecycle action a CertEvent records.
type CertEventKind string

const (
	CertEventIssue CertEventKind = "issue" // initial / from-pending issuance
	CertEventRenew CertEventKind = "renew" // renewal of an existing cert
)

// CertEvent is one terminal outcome of a cert issuance/renewal attempt, kept as
// an append-only activity log (surfaced in the Logs page). Deploy is NOT recorded
// here — it runs as a node sync-task and is visible on the Sync Tasks page.
// CertName is snapshotted so the log survives the cert being deleted. A CertEvent
// NEVER carries PEM material.
type CertEvent struct {
	ID        int64
	CertID    int64
	CertName  string
	Kind      CertEventKind
	Success   bool
	Message   string // empty on success; the error on failure
	CreatedAt time.Time
}

// DNSCredential is a DNS-provider credential set used to solve ACME DNS-01
// challenges. Provider is the lego provider code (e.g. "cloudflare", "alidns").
// Credentials is the provider-specific key/value set (e.g.
// {"CF_DNS_API_TOKEN": "..."}) and is encrypted at rest.
type DNSCredential struct {
	ID          int64
	Name        string
	Provider    string
	Credentials map[string]string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ACMEAccount is an admin-managed ACME CA account profile. A certificate selects
// which account to issue under (multi-account support: different CAs / contact
// emails / EAB credentials per cert). Name/Email/Directory/EAB*/KeyType are
// admin-entered config; AccountKey (PEM, encrypted) + Registration (lego resource
// JSON, carries the account URI) are machine-generated and filled lazily on first
// issuance, then reused so the account stays under the CA's rate limits.
type ACMEAccount struct {
	ID        int64
	Name      string // admin label, e.g. "Let's Encrypt — ops@team.com"
	Email     string // ACME account contact
	Directory string // CA directory URL (LE prod/staging, ZeroSSL, Google, custom)
	// External Account Binding — required by ZeroSSL / Google Public CA and other
	// EAB-gated CAs. Empty EABKeyID => plain registration. EABHMACKey encrypted.
	EABKeyID   string
	EABHMACKey string
	// KeyType is the issued certificate's key algorithm: "EC256" (default) /
	// "EC384" / "RSA2048" / "RSA4096". Empty => EC256.
	KeyType      string
	AccountKey   string // generated account key PEM (encrypted), lazy
	Registration string // lego registration resource JSON, lazy
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// ACMEKeyType is the set of certificate key algorithms an ACME account may issue
// with. The lego adapter maps these to certcrypto.KeyType; anything else (incl.
// "") falls back to EC256.
var ACMEKeyTypes = []string{"EC256", "EC384", "RSA2048", "RSA4096"}

type MailReminderKind string

const (
	MailReminderExpireBefore     MailReminderKind = "expire_before"
	MailReminderExpired          MailReminderKind = "expired"
	MailReminderTrafficLow       MailReminderKind = "traffic_low"
	MailReminderTrafficExhausted MailReminderKind = "traffic_exhausted"
	MailReminderAccountDisable   MailReminderKind = "account_disabled"
	MailReminderAccountEnable    MailReminderKind = "account_enabled"
	// Service-axis (proxy/subscription) suspend & restore. Distinct from the
	// account_disabled/enabled pair: a service suspension does NOT block panel
	// login (the user can still sign in to see why), so the copy must not say
	// "account disabled". Carries the reason (blocked-client / manual / quota /
	// expiry) so the user knows what happened.
	MailReminderServiceSuspended MailReminderKind = "service_suspended"
	MailReminderServiceRestored  MailReminderKind = "service_restored"
	MailReminderAnnouncement     MailReminderKind = "announcement"
	MailReminderBlockedClient    MailReminderKind = "blocked_client"
	MailReminderCertFailure      MailReminderKind = "cert_failure"
	MailReminderPasswordReset    MailReminderKind = "password_reset"
	MailReminderEmailVerify      MailReminderKind = "email_verify"
	MailReminderLogin2FA         MailReminderKind = "login_2fa"
)

type MailSettings struct {
	Enabled      bool
	SMTPHost     string
	SMTPPort     int
	SMTPUsername string
	SMTPPassword string
	FromEmail    string
	FromName     string
	Encryption   string // none | starttls | tls
}

type MailTemplate struct {
	Kind      MailReminderKind
	Subject   string
	Body      string
	Enabled   bool
	UpdatedAt time.Time
}

// EmailLog is a row from the mail_sent table joined with the recipient
// user — surfaced to admin's Logs → Email tab so an outgoing reminder
// has a verifiable audit trail (matches the SubLog / AuditEntry pattern).
// The (user_id, kind, window_key) trio comes from mail_sent's unique
// index so the same notification window only ever produces one log row.
type EmailLog struct {
	ID          int64            `json:"id"`
	UserID      int64            `json:"user_id"`
	UserUPN     string           `json:"user_upn,omitempty"`
	UserDisplay string           `json:"user_display,omitempty"`
	ToEmail     string           `json:"to_email"`
	Kind        MailReminderKind `json:"kind"`
	WindowKey   string           `json:"window_key"`
	SentAt      time.Time        `json:"sent_at"`
}
