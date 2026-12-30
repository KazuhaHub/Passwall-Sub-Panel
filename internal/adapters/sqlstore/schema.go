package sqlstore

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/KazuhaHub/passwall-sub-panel/internal/config"
	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// ---- GORM row types ----
//
// Each row type mirrors a domain entity 1:1 but carries GORM tags and JSON
// wrappers. The service layer only ever touches domain.* types; rows are an
// adapter-internal concern, converted via to/from helpers.

type userRow struct {
	ID  int64  `gorm:"primaryKey;autoIncrement"`
	UPN string `gorm:"size:255;uniqueIndex;not null"`
	// SSOProvider + SSOSubject form the SSO identity. Local accounts
	// carry ('local', UPN); SSO accounts carry
	// ('saml:<name>'|'oidc:<name>', NameID|sub). idx_user_sso is a
	// non-unique composite index for GetBySSO lookups — uniqueness is
	// guarded by EnsureSSO's GetBySSO-first + strict-conflict policy,
	// not by a DB constraint, so a legacy install upgrading from
	// pre-v2.3.0 (every row defaulting to ('local','')) doesn't fail
	// AutoMigrate; first-time SSO login backfills sso_subject on demand.
	SSOProvider string `gorm:"size:64;not null;default:local;index:idx_user_sso,priority:1"`
	SSOSubject  string `gorm:"size:255;not null;default:'';index:idx_user_sso,priority:2"`
	// Email previously carried `;index` but no callsite ever issued
	// `WHERE email = ?` — every search is `LOWER(email) LIKE ?` which
	// can't use a B-tree index. The index was pure write amplification
	// on the busy users table. The V3 -> V4 bridge normalizes this
	// app-owned obsolete index once, including failed best-effort V3 cleanup.
	Email           string `gorm:"size:255"`
	PasswordHash    string `gorm:"size:255"`
	Role            string `gorm:"size:16;not null;default:user"`
	SubToken        string `gorm:"size:64;uniqueIndex;not null"`
	UUID            string `gorm:"size:36;not null"`
	GroupID         int64  `gorm:"index;not null"`
	EnabledRuleSets jsonStrings
	PersonalRules   string `gorm:"type:text"`
	// SubAddressFamily: the user's own address-family preference (ADR 0045).
	// size:16 varchar with a '' default so the ADDed column backfills on all
	// three dialects (a text column could not carry the default). '' = follow
	// the group / global setting.
	SubAddressFamily string `gorm:"size:16;not null;default:''"`
	ExpireAt         *time.Time
	// The three entitlement columns are NULLABLE, and the null is load-bearing:
	// NULL = inherit from the group, 0 = explicitly unlimited, N = explicitly N.
	// Without the third state 0 would be ambiguous the moment groups gained a
	// policy, and reading it wrong invents a quota for a user who has none.
	// See domain/limits.go. The supported V3 baseline already has this
	// meaning; V4 must not reinterpret a deliberately-entered zero.
	TrafficLimitBytes  *int64
	IPLimit            *int
	DeviceLimit        *int
	TrafficResetPeriod string `gorm:"size:16;default:never"`
	TrafficPeriodStart *time.Time
	LifetimeUpBytes    int64 `gorm:"default:0"`
	LifetimeDownBytes  int64 `gorm:"default:0"`
	LifetimeTotalBytes int64 `gorm:"default:0"`
	// RawLifetime*: the same deltas before the per-server traffic factor; the
	// Lifetime* columns above are the charged ledger. Display only.
	RawLifetimeUpBytes    int64 `gorm:"not null;default:0"`
	RawLifetimeDownBytes  int64 `gorm:"not null;default:0"`
	RawLifetimeTotalBytes int64 `gorm:"not null;default:0"`
	// PeriodBaselineBytes: LifetimeTotalBytes at the start of the current
	// period. periodUsage simplifies to lifetime - baseline (O(1)). Pre-v3
	// derived from a LastBefore(period_start) snapshot query on every read.
	PeriodBaselineBytes    int64 `gorm:"default:0"`
	LifetimeBaselineAt     *time.Time
	DisplayName            string `gorm:"size:128"`
	Remark                 string `gorm:"size:255"`
	Enabled                bool   `gorm:"not null"`
	AutoDisabledReason     string `gorm:"size:32"`
	DisableDetail          string `gorm:"type:text"`
	ServiceDisabledReason  string `gorm:"size:32;not null;default:''"`
	ServiceDisableDetail   string `gorm:"type:text"`
	ServiceDisabledAt      *time.Time
	SelfRegistered         bool `gorm:"not null;default:false"`
	BlockViolationCount    int  `gorm:"default:0"`
	LastBlockViolationAt   *time.Time
	EmergencyUsedCount     int
	EmergencyUntil         *time.Time
	EmergencyBaselineBytes int64 `gorm:"default:0"`
	// TokenVersion bumps invalidate every JWT issued before the bump
	// (admin disable / role demote / password change). Auth middleware
	// rejects a token whose tv claim doesn't match the live row's
	// value. Default 0 so existing rows simply pass the check on a
	// row that hasn't been bumped yet.
	TokenVersion int `gorm:"default:0;not null"`
	// 2FA / TOTP (v3.7.0). totp_secret is the base32 seed, AES-GCM encrypted at
	// rest (enc:v1: prefix) — the encrypted form is ~90 chars, so varchar(255) is
	// ample. It is varchar (NOT text) deliberately: this column is ADDED to the
	// existing users table, so it needs a non-null backfill, and only varchar can
	// carry a DEFAULT across all three dialects (MySQL forbids a default on TEXT;
	// Postgres rejects NOT-NULL-without-default on a populated table). recovery_codes
	// is a JSON array of SHA-256 hashes of one-time backup codes (jsonStrings.Scan
	// tolerates NULL, so it needs no default). All three are written ONLY via the
	// column-scoped TOTP repo methods and are in pollOwnedColumns, so the generic
	// Update never touches (or clobbers) them.
	TOTPSecret    string      `gorm:"column:totp_secret;size:255;not null;default:''"`
	TOTPEnabled   bool        `gorm:"column:totp_enabled;not null;default:false"`
	RecoveryCodes jsonStrings `gorm:"column:recovery_codes"`
	// PermissionOverrides carries per-user grant/deny layered on top of the
	// user's role(s) (RBAC v2). Like the TOTP columns above it is an OWNED
	// column: written ONLY via the column-scoped UpdatePermissionOverrides writer
	// and listed in pollOwnedColumns, so a stale edit-dialog Save can't clobber a
	// just-granted override. Not mapped in to/fromDomain for the same reason —
	// the effective-permission resolver reads it directly. jsonPermOverrides.Scan
	// tolerates NULL so AutoMigrate needs no backfill.
	PermissionOverrides jsonPermOverrides `gorm:"column:permission_overrides"`
	// NOTE: the per-user require_2fa column was dropped from the model in v3.8.0
	// (enforcement is now staff-wide ∨ per-group). AutoMigrate does not drop
	// columns, so the existing `require_2fa` column lingers as a harmless orphan
	// on upgraded DBs and is simply never read; fresh installs don't create it.
	// LastOnlineAt is the most recent moment the user was seen using the
	// proxy: the instant a panel reports per client
	// (clientStats.lastOnline), or, on a panel that reports none, the time
	// of the traffic poll that found the client's counter advanced; the
	// latest across the user's clients. Refreshed by the traffic poll. Nil =
	// never seen online. Pointer so "never seen" is
	// distinguishable from "seen at unix epoch 0".
	LastOnlineAt *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (userRow) TableName() string { return "users" }

func (r *userRow) toDomain() *domain.User {
	return &domain.User{
		ID:               r.ID,
		UPN:              r.UPN,
		SSOProvider:      r.SSOProvider,
		SSOSubject:       r.SSOSubject,
		Email:            r.Email,
		PasswordHash:     r.PasswordHash,
		Role:             domain.Role(r.Role),
		SubToken:         r.SubToken,
		UUID:             r.UUID,
		GroupID:          r.GroupID,
		EnabledRuleSets:  []string(r.EnabledRuleSets),
		PersonalRules:    r.PersonalRules,
		SubAddressFamily: r.SubAddressFamily,
		ExpireAt:         r.ExpireAt,
		Limits: domain.LimitOverrides{
			TrafficLimitBytes: r.TrafficLimitBytes,
			IPLimit:           r.IPLimit,
			DeviceLimit:       r.DeviceLimit,
		},
		TrafficResetPeriod:     domain.ResetPeriod(r.TrafficResetPeriod),
		TrafficPeriodStart:     r.TrafficPeriodStart,
		LifetimeUpBytes:        r.LifetimeUpBytes,
		LifetimeDownBytes:      r.LifetimeDownBytes,
		LifetimeTotalBytes:     r.LifetimeTotalBytes,
		RawLifetimeUpBytes:     r.RawLifetimeUpBytes,
		RawLifetimeDownBytes:   r.RawLifetimeDownBytes,
		RawLifetimeTotalBytes:  r.RawLifetimeTotalBytes,
		LifetimeBaselineAt:     r.LifetimeBaselineAt,
		PeriodBaselineBytes:    r.PeriodBaselineBytes,
		DisplayName:            r.DisplayName,
		Remark:                 r.Remark,
		Enabled:                r.Enabled,
		AutoDisabledReason:     domain.AutoDisabledReason(r.AutoDisabledReason),
		DisableDetail:          r.DisableDetail,
		ServiceDisabledReason:  domain.AutoDisabledReason(r.ServiceDisabledReason),
		ServiceDisableDetail:   r.ServiceDisableDetail,
		ServiceDisabledAt:      r.ServiceDisabledAt,
		SelfRegistered:         r.SelfRegistered,
		TOTPEnabled:            r.TOTPEnabled,
		BlockViolationCount:    r.BlockViolationCount,
		LastBlockViolationAt:   r.LastBlockViolationAt,
		EmergencyUsedCount:     r.EmergencyUsedCount,
		EmergencyUntil:         r.EmergencyUntil,
		EmergencyBaselineBytes: r.EmergencyBaselineBytes,
		TokenVersion:           r.TokenVersion,
		LastOnlineAt:           r.LastOnlineAt,
		CreatedAt:              r.CreatedAt,
		UpdatedAt:              r.UpdatedAt,
	}
}

func userFromDomain(u *domain.User) *userRow {
	return &userRow{
		ID:               u.ID,
		UPN:              u.UPN,
		SSOProvider:      u.SSOProvider,
		SSOSubject:       u.SSOSubject,
		Email:            u.Email,
		PasswordHash:     u.PasswordHash,
		Role:             string(u.Role),
		SubToken:         u.SubToken,
		UUID:             u.UUID,
		GroupID:          u.GroupID,
		EnabledRuleSets:  jsonStrings(u.EnabledRuleSets),
		PersonalRules:    u.PersonalRules,
		SubAddressFamily: u.SubAddressFamily,
		ExpireAt:         u.ExpireAt,
		// Deliberately u.Limits and not the resolved u.TrafficLimitBytes /
		// u.IPLimit / u.DeviceLimit: writing a resolved value back would turn
		// an inheriting user into an explicitly-pinned one, silently detaching
		// them from their group's policy.
		TrafficLimitBytes:      u.Limits.TrafficLimitBytes,
		IPLimit:                u.Limits.IPLimit,
		DeviceLimit:            u.Limits.DeviceLimit,
		TrafficResetPeriod:     string(u.TrafficResetPeriod),
		TrafficPeriodStart:     u.TrafficPeriodStart,
		LifetimeUpBytes:        u.LifetimeUpBytes,
		LifetimeDownBytes:      u.LifetimeDownBytes,
		LifetimeTotalBytes:     u.LifetimeTotalBytes,
		RawLifetimeUpBytes:     u.RawLifetimeUpBytes,
		RawLifetimeDownBytes:   u.RawLifetimeDownBytes,
		RawLifetimeTotalBytes:  u.RawLifetimeTotalBytes,
		LifetimeBaselineAt:     u.LifetimeBaselineAt,
		PeriodBaselineBytes:    u.PeriodBaselineBytes,
		DisplayName:            u.DisplayName,
		Remark:                 u.Remark,
		Enabled:                u.Enabled,
		AutoDisabledReason:     string(u.AutoDisabledReason),
		DisableDetail:          u.DisableDetail,
		ServiceDisabledReason:  string(u.ServiceDisabledReason),
		ServiceDisableDetail:   u.ServiceDisableDetail,
		ServiceDisabledAt:      u.ServiceDisabledAt,
		SelfRegistered:         u.SelfRegistered,
		BlockViolationCount:    u.BlockViolationCount,
		LastBlockViolationAt:   u.LastBlockViolationAt,
		EmergencyUsedCount:     u.EmergencyUsedCount,
		EmergencyUntil:         u.EmergencyUntil,
		EmergencyBaselineBytes: u.EmergencyBaselineBytes,
		TokenVersion:           u.TokenVersion,
		LastOnlineAt:           u.LastOnlineAt,
		CreatedAt:              u.CreatedAt,
		UpdatedAt:              u.UpdatedAt,
	}
}

// roleRow is a role definition: a named bundle of permissions (RBAC v2). Slug
// equals the domain.Role string that users.role stores — an FK-by-convention
// (AutoMigrate emits no real FKs on any table, xui_panel_repo.go:113). Permissions
// reuse the text-pinned jsonStrings wrapper. Built-ins are seeded by
// seedBuiltinRoles; the immutable Global Administrator (slug "admin") holds ["*"].
type roleRow struct {
	ID          int64       `gorm:"primaryKey;autoIncrement"`
	Slug        string      `gorm:"size:64;uniqueIndex;not null"`
	Name        string      `gorm:"size:128;not null"`
	Description string      `gorm:"size:255"`
	Builtin     bool        `gorm:"not null;default:false"` // cannot be deleted
	Immutable   bool        `gorm:"not null;default:false"` // GA only: cannot be edited; perms locked to ["*"]
	Permissions jsonStrings `gorm:"column:permissions"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (roleRow) TableName() string { return "roles" }

// roleAssignmentRow is an ADDITIONAL, optionally group-scoped role grant beyond a
// user's primary users.role (Entra administrative unit). ScopeGroupIDs reuses the
// text-pinned jsonInt64s wrapper (empty/NULL = tenant-wide). Origin
// ("admin" | "sso:<provider>") is provenance so SSO reconcile only ever rewrites
// its own sso:* rows and never an admin's hand-grant. (user, role, scope)
// uniqueness can't be a DB index (scope is a JSON blob) — deduped in the service.
type roleAssignmentRow struct {
	ID            int64      `gorm:"primaryKey;autoIncrement"`
	UserID        int64      `gorm:"not null;index:idx_role_assign_user"`
	RoleSlug      string     `gorm:"size:64;not null;index:idx_role_assign_role"`
	ScopeGroupIDs jsonInt64s `gorm:"column:scope_group_ids"`
	Origin        string     `gorm:"size:64;not null;default:admin"`
	CreatedAt     time.Time
}

func (roleAssignmentRow) TableName() string { return "role_assignments" }

type groupRow struct {
	ID         int64  `gorm:"primaryKey;autoIncrement"`
	Slug       string `gorm:"size:64;uniqueIndex;not null"`
	Name       string `gorm:"size:128;not null"`
	TagFilter  jsonTagFilter
	Layout     jsonLayout
	Remark     string `gorm:"size:255"`
	Require2FA bool   `gorm:"column:require_2fa;not null;default:false"`
	// The group's entitlement policy. NULL = the group states nothing, which
	// resolves to unlimited. New columns on an existing table arrive NULL, so
	// an upgraded install starts with every group stating nothing and every
	// member's effective limits unchanged.
	TrafficLimitBytes *int64
	IPLimit           *int
	DeviceLimit       *int
	// The group's destination allowlist (see domain.DestAllowlist). Like the
	// limits above these arrive NULL on an existing table, and NULL is off. The
	// list ids are JSON in a text column, which has no default. Only the dest
	// side writes them (DestGroupAllowlistRepo): a group edit does not.
	DestAllowlistState          *string    `gorm:"column:dest_allowlist_state;size:16"`
	DestAllowlistListIDs        *string    `gorm:"column:dest_allowlist_list_ids;type:text"`
	DestAllowlistBaseListID     *int64     `gorm:"column:dest_allowlist_base_list_id"`
	DestAllowlistExtraListID    *int64     `gorm:"column:dest_allowlist_extra_list_id"`
	DestAllowlistStateChangedAt *time.Time `gorm:"column:dest_allowlist_state_changed_at"`
	DestAllowlistUpdatedAt      *time.Time `gorm:"column:dest_allowlist_updated_at"`
	CreatedAt                   time.Time
}

// groupAllowlistColumns are the columns only the dest side writes.
var groupAllowlistColumns = []string{
	"DestAllowlistState", "DestAllowlistListIDs", "DestAllowlistBaseListID", "DestAllowlistExtraListID",
	"DestAllowlistStateChangedAt", "DestAllowlistUpdatedAt",
}

// "groups" is a reserved word in some MySQL versions; use groups_ to avoid quoting issues.
func (groupRow) TableName() string { return "groups_" }

func (r *groupRow) toDomain() *domain.Group {
	return &domain.Group{
		ID:         r.ID,
		Slug:       r.Slug,
		Name:       r.Name,
		TagFilter:  domain.TagFilter(r.TagFilter),
		Layout:     domain.Layout(r.Layout),
		Remark:     r.Remark,
		Require2FA: r.Require2FA,
		Limits: domain.GroupLimits{
			TrafficLimitBytes: r.TrafficLimitBytes,
			IPLimit:           r.IPLimit,
			DeviceLimit:       r.DeviceLimit,
		},
		DestAllowlist: r.destAllowlist(),
		CreatedAt:     r.CreatedAt,
	}
}

func groupFromDomain(g *domain.Group) *groupRow {
	row := &groupRow{
		ID:                g.ID,
		Slug:              g.Slug,
		Name:              g.Name,
		TagFilter:         jsonTagFilter(g.TagFilter),
		Layout:            jsonLayout(g.Layout),
		Remark:            g.Remark,
		Require2FA:        g.Require2FA,
		TrafficLimitBytes: g.Limits.TrafficLimitBytes,
		IPLimit:           g.Limits.IPLimit,
		DeviceLimit:       g.Limits.DeviceLimit,
		CreatedAt:         g.CreatedAt,
	}
	row.setDestAllowlist(g.DestAllowlist)
	return row
}

type nodeRow struct {
	ID            int64  `gorm:"primaryKey;autoIncrement"`
	PanelID       int64  `gorm:"not null;index;uniqueIndex:uk_panel_inbound,priority:1"`
	InboundID     int    `gorm:"not null;uniqueIndex:uk_panel_inbound,priority:2"`
	DisplayName   string `gorm:"size:255;not null"`
	ServerAddress string `gorm:"size:255"`
	// AddressV4 / AddressV6: the node's literal public address per IP family
	// (ADR 0045). varchar with a '' default, not text, so AutoMigrate can add
	// them to a populated table on every dialect. '' = unset.
	AddressV4        string `gorm:"size:255;not null;default:''"`
	AddressV6        string `gorm:"size:255;not null;default:''"`
	Flow             string `gorm:"size:64"`
	DesiredProtocol  string `gorm:"size:32;default:''"`
	DesiredPort      int    `gorm:"default:0"`
	ObservedProtocol string `gorm:"size:32;default:''"`
	ObservedPort     int    `gorm:"default:0"`
	Region           string `gorm:"size:16;not null"`
	Tags             jsonStrings
	SortOrder        int `gorm:"default:0"`
	// *bool for the reason separatorRow.Enabled documents: a plain bool with a
	// column default cannot store false on create. A node created disabled came
	// back enabled, which on this table means it was handed straight to every
	// subscription — the one column where getting this wrong ships traffic.
	Enabled *bool `gorm:"default:true"`
	// Kind discriminates real 3X-UI-backed nodes from layout-only
	// separator entries. Empty (the default for rows written before this
	// column existed) is treated as "real" by the toDomain mapping so
	// AutoMigrate alone is enough — no backfill needed.
	Kind                  string `gorm:"size:16;default:'real'"`
	LifetimeUpBytes       int64  `gorm:"default:0"`
	LifetimeDownBytes     int64  `gorm:"default:0"`
	LifetimeTotalBytes    int64  `gorm:"default:0"`
	LastTrafficUpBytes    int64  `gorm:"default:0"`
	LastTrafficDownBytes  int64  `gorm:"default:0"`
	LastTrafficTotalBytes int64  `gorm:"default:0"`
	// v3.9.0 node-traffic baseline (sourced from the inbound counter; see
	// domain.Node). AutoMigrate adds these defaulting to 0/false;
	// repairTrafficCounterNulls COALESCEs any NULLs on existing rows
	// (defense-in-depth, symmetric with last_traffic_*). recordNodeStats seeds
	// the live baseline on the first poll (LastInboundSeeded gate).
	LastInboundUpBytes      int64  `gorm:"default:0"`
	LastInboundDownBytes    int64  `gorm:"default:0"`
	LastInboundTotalBytes   int64  `gorm:"default:0"`
	LastInboundCounterEpoch uint64 `gorm:"default:0"`
	LastInboundSeeded       bool   `gorm:"default:false"`
	HealthState             string `gorm:"size:32;default:''"`
	HealthCheckedAt         *time.Time
	HealthDetail            string `gorm:"size:512;default:''"`
	// ---- Inbound config snapshot (v3.5) ----
	// Faithful copy of the 3X-UI inbound's connection config (mirrors
	// ports.InboundSpec minus clients[]) so render reads locally and reconcile
	// can push PSP's version back. Empty on rows written before v3.5;
	// backfilled by the health/traffic poll and write-through on
	// create/update/import. See docs/inbound-ownership.md.
	InboundListen      string `gorm:"size:64;default:''"`
	InboundRemark      string `gorm:"size:255;default:''"`
	InboundSettings    string `gorm:"type:text"`
	StreamSettings     string `gorm:"type:text"`
	Sniffing           string `gorm:"type:text"`
	Allocate           string `gorm:"type:text"`
	InboundExpiryTime  int64  `gorm:"default:0"`
	ConfigSyncedAt     *time.Time
	ConfigSyncState    string `gorm:"size:32;default:''"`
	ConfigPendingSince *time.Time
	// Managed certificate binding (v3.6.4): cert_source discriminates the TLS
	// cert provisioning mode; cert_id points to tls_certificates when
	// cert_source='psp_managed'. AutoMigrate adds them; empty/0 = unmanaged.
	CertSource string `gorm:"size:16;default:''"`
	CertID     int64  `gorm:"default:0;index"`
	// Relays / transit lines (v3.8.0): JSON array of transit fronts this node is
	// additionally offered through. HideDirect drops the direct entry when at
	// least one relay is enabled. AutoMigrate adds both; empty/false on legacy
	// rows, no backfill.
	Relays     jsonRelays `gorm:"column:relays"`
	HideDirect bool       `gorm:"default:false"`
	// TrafficFactorMilli: the direct line's traffic multiplier (ADR 0043).
	// Relay lines carry theirs inside relays. A pointer so 0 (free) is
	// storable: GORM replaces a zero value with the default on INSERT.
	TrafficFactorMilli *int `gorm:"not null;default:1000"`
	ShowRelayStatus    bool `gorm:"default:false"`
	// EgressPanelID: the Passwall Node server this node's users leave through
	// (0 = its own server). See domain.Node.EgressPanelID.
	EgressPanelID int64           `gorm:"not null;default:0;index"`
	RelayHealth   jsonRelayHealth `gorm:"column:relay_health"`
	// FamilyHealth is the per-address-family probe snapshot (ADR 0045 §5);
	// written only by UpdateHealth. type:text via GormDBDataType, no DEFAULT.
	FamilyHealth jsonFamilyHealth `gorm:"column:family_health"`
	// ParentNodeID / ParentLineID mark the hidden listener of a tunnel-mode
	// relay line (domain.Node.ParentNodeID); 0 / '' on every ordinary node.
	ParentNodeID int64  `gorm:"not null;default:0;index"`
	ParentLineID string `gorm:"size:128;not null;default:''"`
	CreatedAt    time.Time
}

func (nodeRow) TableName() string { return "nodes" }

func (r *nodeRow) toDomain() (*domain.Node, error) {
	kind := domain.NodeKind(r.Kind)
	if kind == "" {
		kind = domain.NodeKindReal
	}
	// StreamSettings can hold a Reality privateKey or inline TLS certificate
	// keys, and InboundSettings holds the SS-2022 server PSK (top-level
	// `password`). Both are server-identity secrets; AES-GCM at rest matches
	// the trust-boundary we already apply to xui_panels.api_token / SMTP.
	// Pre-v3.5 rows are plaintext (no enc:v1: prefix) and round-trip unchanged.
	inboundSettings, err := decryptSecret(r.InboundSettings)
	if err != nil {
		return nil, fmt.Errorf("decrypt inbound_settings (node id=%d): %w", r.ID, err)
	}
	streamSettings, err := decryptSecret(r.StreamSettings)
	if err != nil {
		return nil, fmt.Errorf("decrypt stream_settings (node id=%d): %w", r.ID, err)
	}
	return &domain.Node{
		ID:                      r.ID,
		PanelID:                 r.PanelID,
		InboundID:               r.InboundID,
		DisplayName:             r.DisplayName,
		ServerAddress:           r.ServerAddress,
		AddressV4:               r.AddressV4,
		AddressV6:               r.AddressV6,
		DesiredPort:             r.DesiredPort,
		ObservedPort:            r.ObservedPort,
		Flow:                    r.Flow,
		DesiredProtocol:         r.DesiredProtocol,
		ObservedProtocol:        r.ObservedProtocol,
		Region:                  r.Region,
		Tags:                    []string(r.Tags),
		SortOrder:               r.SortOrder,
		Enabled:                 r.Enabled != nil && *r.Enabled,
		Kind:                    kind,
		LifetimeUpBytes:         r.LifetimeUpBytes,
		LifetimeDownBytes:       r.LifetimeDownBytes,
		LifetimeTotalBytes:      r.LifetimeTotalBytes,
		LastTrafficUpBytes:      r.LastTrafficUpBytes,
		LastTrafficDownBytes:    r.LastTrafficDownBytes,
		LastTrafficTotalBytes:   r.LastTrafficTotalBytes,
		LastInboundUpBytes:      r.LastInboundUpBytes,
		LastInboundDownBytes:    r.LastInboundDownBytes,
		LastInboundTotalBytes:   r.LastInboundTotalBytes,
		LastInboundCounterEpoch: r.LastInboundCounterEpoch,
		LastInboundSeeded:       r.LastInboundSeeded,
		HealthState:             domain.NodeHealthState(r.HealthState),
		HealthCheckedAt:         r.HealthCheckedAt,
		HealthDetail:            r.HealthDetail,
		InboundListen:           r.InboundListen,
		InboundRemark:           r.InboundRemark,
		InboundSettings:         inboundSettings,
		StreamSettings:          streamSettings,
		Sniffing:                r.Sniffing,
		Allocate:                r.Allocate,
		InboundExpiryTime:       r.InboundExpiryTime,
		ConfigSyncedAt:          r.ConfigSyncedAt,
		ConfigPendingSince:      r.ConfigPendingSince,
		ConfigSyncState:         r.ConfigSyncState,
		CertSource:              domain.CertSource(r.CertSource),
		CertID:                  r.CertID,
		Relays:                  []domain.RelayLine(r.Relays),
		HideDirect:              r.HideDirect,
		TrafficFactorMilli:      r.TrafficFactorMilli,
		ShowRelayStatus:         r.ShowRelayStatus,
		EgressPanelID:           r.EgressPanelID,
		RelayHealth:             []domain.RelayHealth(r.RelayHealth),
		FamilyHealth:            []domain.AddressFamilyHealth(r.FamilyHealth),
		ParentNodeID:            r.ParentNodeID,
		ParentLineID:            r.ParentLineID,
		CreatedAt:               r.CreatedAt,
	}, nil
}

func nodeFromDomain(n *domain.Node) (*nodeRow, error) {
	kind := n.Kind
	if kind == "" {
		kind = domain.NodeKindReal
	}
	inboundSettings, err := encryptSecret(n.InboundSettings)
	if err != nil {
		return nil, fmt.Errorf("encrypt inbound_settings: %w", err)
	}
	streamSettings, err := encryptSecret(n.StreamSettings)
	if err != nil {
		return nil, fmt.Errorf("encrypt stream_settings: %w", err)
	}
	return &nodeRow{
		ID:                      n.ID,
		PanelID:                 n.PanelID,
		InboundID:               n.InboundID,
		DisplayName:             n.DisplayName,
		ServerAddress:           n.ServerAddress,
		AddressV4:               n.AddressV4,
		AddressV6:               n.AddressV6,
		DesiredPort:             n.DesiredPort,
		ObservedPort:            n.ObservedPort,
		Flow:                    n.Flow,
		DesiredProtocol:         n.DesiredProtocol,
		ObservedProtocol:        n.ObservedProtocol,
		Region:                  n.Region,
		Tags:                    jsonStrings(n.Tags),
		SortOrder:               n.SortOrder,
		Enabled:                 &n.Enabled,
		Kind:                    string(kind),
		LifetimeUpBytes:         n.LifetimeUpBytes,
		LifetimeDownBytes:       n.LifetimeDownBytes,
		LifetimeTotalBytes:      n.LifetimeTotalBytes,
		LastTrafficUpBytes:      n.LastTrafficUpBytes,
		LastTrafficDownBytes:    n.LastTrafficDownBytes,
		LastTrafficTotalBytes:   n.LastTrafficTotalBytes,
		LastInboundUpBytes:      n.LastInboundUpBytes,
		LastInboundDownBytes:    n.LastInboundDownBytes,
		LastInboundTotalBytes:   n.LastInboundTotalBytes,
		LastInboundCounterEpoch: n.LastInboundCounterEpoch,
		LastInboundSeeded:       n.LastInboundSeeded,
		HealthState:             string(n.HealthState),
		HealthCheckedAt:         n.HealthCheckedAt,
		HealthDetail:            n.HealthDetail,
		InboundListen:           n.InboundListen,
		InboundRemark:           n.InboundRemark,
		InboundSettings:         inboundSettings,
		StreamSettings:          streamSettings,
		Sniffing:                n.Sniffing,
		Allocate:                n.Allocate,
		InboundExpiryTime:       n.InboundExpiryTime,
		ConfigSyncedAt:          n.ConfigSyncedAt,
		ConfigPendingSince:      n.ConfigPendingSince,
		ConfigSyncState:         n.ConfigSyncState,
		CertSource:              string(n.CertSource),
		CertID:                  n.CertID,
		Relays:                  jsonRelays(n.Relays),
		HideDirect:              n.HideDirect,
		// Never NULL into the NOT NULL column: a node built in code without
		// a factor is one-for-one.
		TrafficFactorMilli: ptrInt(n.EffectiveTrafficFactor()),
		ShowRelayStatus:    n.ShowRelayStatus,
		EgressPanelID:      n.EgressPanelID,
		RelayHealth:        jsonRelayHealth(n.RelayHealth),
		FamilyHealth:       jsonFamilyHealth(n.FamilyHealth),
		ParentNodeID:       n.ParentNodeID,
		ParentLineID:       n.ParentLineID,
		CreatedAt:          n.CreatedAt,
	}, nil
}

type ownershipRow struct {
	ID          int64  `gorm:"primaryKey;autoIncrement"`
	UserID      int64  `gorm:"index;not null"`
	PanelID     int64  `gorm:"not null;index;uniqueIndex:uk_owner_match,priority:1"`
	InboundID   int    `gorm:"not null;uniqueIndex:uk_owner_match,priority:2"`
	ClientEmail string `gorm:"size:255;not null;uniqueIndex:uk_owner_match,priority:3"`
	ClientUUID  string `gorm:"size:36;not null"`
	CreatedAt   time.Time
	// Lifetime counters accumulate monotonically across 3X-UI counter
	// resets, mirroring the same fields on users / nodes. The traffic poll
	// derives the per-cycle delta as monotonicDelta(current_raw, LastRawXxx),
	// updates LastRawXxx to the new raw value, and adds the delta to
	// LifetimeXxx in one transaction. Per-client lifetime makes "top clients
	// by all-time usage" a single ORDER BY rather than a snapshot-table scan.
	LifetimeUpBytes    int64 `gorm:"default:0"`
	LifetimeDownBytes  int64 `gorm:"default:0"`
	LifetimeTotalBytes int64 `gorm:"default:0"`
	// LastRawXxx records the most recently observed raw 3X-UI cumulative
	// counter. Treated as 0 on the first poll for a freshly-imported client
	// (in that case the full current cumulative becomes the initial delta,
	// matching the prior LatestForClient-based bootstrap).
	LastRawUpBytes    int64 `gorm:"default:0"`
	LastRawDownBytes  int64 `gorm:"default:0"`
	LastRawTotalBytes int64 `gorm:"default:0"`
	// PeriodBaselineXxx mirrors users.period_baseline_bytes at per-client
	// granularity: LifetimeXxx at the owning user's last period rollover. The
	// per-node "this period" usage view reads LifetimeXxx - this. AutoMigrate
	// adds these columns (default 0) on upgrade; see XUIClientEntry doc.
	PeriodBaselineUpBytes    int64 `gorm:"default:0"`
	PeriodBaselineDownBytes  int64 `gorm:"default:0"`
	PeriodBaselineTotalBytes int64 `gorm:"default:0"`
	// ChargedLifetimeBytes: lifetime_total_bytes weighted by the server's
	// traffic factor, delta by delta. The other counters stay raw.
	ChargedLifetimeBytes int64 `gorm:"not null;default:0"`
}

// user_xui_clients (renamed from xui_clients in v3): per-local-user ownership
// of a 3X-UI client row identified by (panel_id, inbound_id, client_email).
// The "user_" prefix makes the join-table semantics explicit — this is not a
// cache of 3X-UI's own client list.
func (ownershipRow) TableName() string { return "user_xui_clients" }

func (r *ownershipRow) toDomain() *domain.XUIClientEntry {
	return &domain.XUIClientEntry{
		ID:                 r.ID,
		UserID:             r.UserID,
		PanelID:            r.PanelID,
		InboundID:          r.InboundID,
		ClientEmail:        r.ClientEmail,
		ClientUUID:         r.ClientUUID,
		CreatedAt:          r.CreatedAt,
		LifetimeUpBytes:    r.LifetimeUpBytes,
		LifetimeDownBytes:  r.LifetimeDownBytes,
		LifetimeTotalBytes: r.LifetimeTotalBytes,
		LastRawUpBytes:     r.LastRawUpBytes,
		LastRawDownBytes:   r.LastRawDownBytes,
		LastRawTotalBytes:  r.LastRawTotalBytes,

		PeriodBaselineUpBytes:    r.PeriodBaselineUpBytes,
		PeriodBaselineDownBytes:  r.PeriodBaselineDownBytes,
		PeriodBaselineTotalBytes: r.PeriodBaselineTotalBytes,
		ChargedLifetimeBytes:     r.ChargedLifetimeBytes,
	}
}

func ownershipFromDomain(e *domain.XUIClientEntry) *ownershipRow {
	return &ownershipRow{
		ID:                 e.ID,
		UserID:             e.UserID,
		PanelID:            e.PanelID,
		InboundID:          e.InboundID,
		ClientEmail:        e.ClientEmail,
		ClientUUID:         e.ClientUUID,
		CreatedAt:          e.CreatedAt,
		LifetimeUpBytes:    e.LifetimeUpBytes,
		LifetimeDownBytes:  e.LifetimeDownBytes,
		LifetimeTotalBytes: e.LifetimeTotalBytes,
		LastRawUpBytes:     e.LastRawUpBytes,
		LastRawDownBytes:   e.LastRawDownBytes,
		LastRawTotalBytes:  e.LastRawTotalBytes,

		PeriodBaselineUpBytes:    e.PeriodBaselineUpBytes,
		PeriodBaselineDownBytes:  e.PeriodBaselineDownBytes,
		PeriodBaselineTotalBytes: e.PeriodBaselineTotalBytes,
		ChargedLifetimeBytes:     e.ChargedLifetimeBytes,
	}
}

type trafficRow struct {
	ID         int64 `gorm:"primaryKey;autoIncrement"`
	UserID     int64 `gorm:"not null;index:idx_user_time,priority:1"`
	UpBytes    int64
	DownBytes  int64
	TotalBytes int64
	// captured_at carries TWO indexes:
	//   idx_user_time (user_id, captured_at) — covers per-user queries (Latest,
	//     LastBefore, ListByUser).
	//   idx_traffic_captured (captured_at) — covers the retention DELETE
	//     (WHERE captured_at < cutoff). idx_user_time can't serve that query
	//     because user_id is the leading column, so without this second index
	//     the hourly prune degenerates to a full table scan once the table
	//     grows past a few hundred thousand rows.
	CapturedAt time.Time `gorm:"not null;index:idx_user_time,priority:2;index:idx_traffic_captured"`
}

func (trafficRow) TableName() string { return "traffic_snapshots" }

func (r *trafficRow) toDomain() *domain.TrafficSnapshot {
	return &domain.TrafficSnapshot{
		ID:         r.ID,
		UserID:     r.UserID,
		UpBytes:    r.UpBytes,
		DownBytes:  r.DownBytes,
		TotalBytes: r.TotalBytes,
		CapturedAt: r.CapturedAt,
	}
}

type clientTrafficRow struct {
	ID          int64  `gorm:"primaryKey;autoIncrement"`
	UserID      int64  `gorm:"not null;index:idx_client_time,priority:1"`
	PanelID     int64  `gorm:"not null;index:idx_client_time,priority:2"`
	InboundID   int    `gorm:"not null;index:idx_client_time,priority:3"`
	ClientEmail string `gorm:"size:255;not null;index:idx_client_time,priority:4"`
	UpBytes     int64
	DownBytes   int64
	TotalBytes  int64
	// See trafficRow.CapturedAt for the second-index rationale —
	// client_traffic_snapshots is the largest of the three time-series tables,
	// so the dedicated captured_at index matters most here.
	CapturedAt time.Time `gorm:"not null;index:idx_client_time,priority:5;index:idx_client_traffic_captured"`
}

func (clientTrafficRow) TableName() string { return "client_traffic_snapshots" }

type nodeTrafficRow struct {
	ID         int64 `gorm:"primaryKey;autoIncrement"`
	NodeID     int64 `gorm:"not null;index:idx_node_time,priority:1"`
	UpBytes    int64
	DownBytes  int64
	TotalBytes int64
	CapturedAt time.Time `gorm:"not null;index:idx_node_time,priority:2;index:idx_node_traffic_captured"`
}

func (nodeTrafficRow) TableName() string { return "node_traffic_snapshots" }

func (r *nodeTrafficRow) toDomain() *domain.NodeTrafficSnapshot {
	return &domain.NodeTrafficSnapshot{
		ID:         r.ID,
		NodeID:     r.NodeID,
		UpBytes:    r.UpBytes,
		DownBytes:  r.DownBytes,
		TotalBytes: r.TotalBytes,
		CapturedAt: r.CapturedAt,
	}
}

// ---- Hourly rollup tables (v3.0.0-beta.6+) -----------------------------
//
// Each *_hourly table stores per-entity *delta* within a 1-hour UTC bucket.
// Populated by the rollup service from the raw 5-min snapshot tables, then
// served to chart queries that want Day/Week/Month granularity in any
// caller-provided timezone — the query layer fetches the UTC range, then
// converts and groups by local day/week/month in Go.
//
// Idempotency: the (entity_id, ..., bucket_start) unique index lets rollup
// be re-run safely (ON DUPLICATE KEY UPDATE / ON CONFLICT DO UPDATE),
// which is what makes the first run after upgrade act as a backfill.

type trafficHourlyRow struct {
	ID          int64     `gorm:"primaryKey;autoIncrement"`
	UserID      int64     `gorm:"not null;uniqueIndex:uk_user_bucket_h,priority:1"`
	BucketStart time.Time `gorm:"not null;uniqueIndex:uk_user_bucket_h,priority:2;index:idx_traffic_hourly_bucket"`
	UpBytes     int64
	DownBytes   int64
	TotalBytes  int64
}

func (trafficHourlyRow) TableName() string { return "traffic_snapshots_hourly" }

type clientTrafficHourlyRow struct {
	ID          int64     `gorm:"primaryKey;autoIncrement"`
	UserID      int64     `gorm:"not null;index:idx_client_hourly_user"`
	PanelID     int64     `gorm:"not null;uniqueIndex:uk_client_bucket_h,priority:1"`
	InboundID   int       `gorm:"not null;uniqueIndex:uk_client_bucket_h,priority:2"`
	ClientEmail string    `gorm:"size:255;not null;uniqueIndex:uk_client_bucket_h,priority:3"`
	BucketStart time.Time `gorm:"not null;uniqueIndex:uk_client_bucket_h,priority:4;index:idx_client_hourly_bucket"`
	UpBytes     int64
	DownBytes   int64
	TotalBytes  int64
}

func (clientTrafficHourlyRow) TableName() string { return "client_traffic_snapshots_hourly" }

type nodeTrafficHourlyRow struct {
	ID          int64     `gorm:"primaryKey;autoIncrement"`
	NodeID      int64     `gorm:"not null;uniqueIndex:uk_node_bucket_h,priority:1"`
	BucketStart time.Time `gorm:"not null;uniqueIndex:uk_node_bucket_h,priority:2;index:idx_node_hourly_bucket"`
	UpBytes     int64
	DownBytes   int64
	TotalBytes  int64
}

func (nodeTrafficHourlyRow) TableName() string { return "node_traffic_snapshots_hourly" }

type auditRow struct {
	ID     int64  `gorm:"primaryKey;autoIncrement"`
	Actor  string `gorm:"size:255;not null"`
	Action string `gorm:"size:64;not null"`
	Target string `gorm:"size:255"`
	// Stored as plain text, not a JSON column: these hold opaque serialized
	// snapshots that are never queried with JSON operators, and the audit
	// helpers legitimately write "" (e.g. a create has no before-state).
	// Postgres' json type rejects the empty string, so text is the portable
	// choice across sqlite / mysql / postgres.
	BeforeJSON string    `gorm:"type:text"`
	AfterJSON  string    `gorm:"type:text"`
	IP         string    `gorm:"size:64"`
	At         time.Time `gorm:"index"`
}

func (auditRow) TableName() string { return "audit_log" }

func (r *auditRow) toDomain() *domain.AuditEntry {
	return &domain.AuditEntry{
		ID:         r.ID,
		Actor:      r.Actor,
		Action:     r.Action,
		Target:     r.Target,
		BeforeJSON: r.BeforeJSON,
		AfterJSON:  r.AfterJSON,
		IP:         r.IP,
		At:         r.At,
	}
}

// authEventRow is the first-class authentication-event log (logins across every
// method). Composite (user_id, at) index serves the per-user activity view; the
// standalone at index serves the global time-ordered list + retention prune.
type authEventRow struct {
	ID      int64     `gorm:"primaryKey;autoIncrement"`
	UserID  int64     `gorm:"index:idx_authevent_user_time,priority:1;default:0"`
	UPN     string    `gorm:"size:255;not null;default:''"`
	Method  string    `gorm:"size:16;not null"`
	Outcome string    `gorm:"size:16;not null"`
	Reason  string    `gorm:"size:64;not null;default:''"`
	IP      string    `gorm:"size:64"`
	UA      string    `gorm:"size:512"`
	At      time.Time `gorm:"index:idx_authevent_user_time,priority:2;index:idx_authevent_at"`
}

func (authEventRow) TableName() string { return "auth_events" }

// ssoAssertionSeenRow is the durable SAML consumed-assertion set (see
// ports.SAMLReplayRepo). AssertionID is the PRIMARY KEY, which is what makes
// "INSERT ... ON CONFLICT DO NOTHING" an atomic insert-if-absent — the replay
// check is only sound because the uniqueness is enforced by the database rather
// than by a read-then-write in application code.
//
// Rows are pure housekeeping once ExpiresAt passes; DeleteExpired sweeps them
// on the hourly cleanup loop, so the table stays bounded by the number of SSO
// logins inside one assertion lifetime (minutes).
type ssoAssertionSeenRow struct {
	AssertionID string    `gorm:"primaryKey;size:255"`
	ExpiresAt   time.Time `gorm:"index:idx_sso_assertion_expires;not null"`
	ConsumedAt  time.Time `gorm:"not null"`
}

func (ssoAssertionSeenRow) TableName() string { return "sso_assertion_seen" }

// samlLoginRequestRow is one SP-initiated SAML login's server-side record (see
// ports.SAMLRequestRepo). TokenHash is the primary key: the raw RelayState token
// round-trips through the IdP and is attacker-controlled, so only its SHA-256 is
// stored and a stolen row is not itself replayable as a login.
//
// Every string column is a bounded size:N rather than type:text. These are all
// fixed-shape digests or identifiers, and a type:text column must never carry a
// DEFAULT (MySQL error 1101), so keeping them varchar avoids that entire class
// of cross-dialect trouble.
type samlLoginRequestRow struct {
	TokenHash    string    `gorm:"primaryKey;size:64"`
	BrowserHash  string    `gorm:"size:64;not null"`
	RequestID    string    `gorm:"size:255;not null"`
	ConfigDigest string    `gorm:"size:64;not null"`
	ReturnTo     string    `gorm:"size:2048;not null"`
	CreatedAt    time.Time `gorm:"not null"`
	ExpiresAt    time.Time `gorm:"index:idx_saml_request_expires;not null"`
	ConsumedAt   *time.Time
}

func (samlLoginRequestRow) TableName() string { return "saml_login_requests" }

func (r *authEventRow) toDomain() *domain.AuthEvent {
	return &domain.AuthEvent{
		ID:      r.ID,
		UserID:  r.UserID,
		UPN:     r.UPN,
		Method:  domain.AuthMethod(r.Method),
		Outcome: domain.AuthOutcome(r.Outcome),
		Reason:  r.Reason,
		IP:      r.IP,
		UA:      r.UA,
		At:      r.At,
	}
}

type subLogRow struct {
	ID         int64  `gorm:"primaryKey;autoIncrement"`
	UserID     int64  `gorm:"index:idx_sub_user_time,priority:1"`
	IP         string `gorm:"size:64"`
	UA         string `gorm:"size:255"`
	ClientType string `gorm:"size:32"`
	// idx_sub_user_time (user_id, accessed_at) covers the dominant admin
	// query "WHERE user_id = ? ORDER BY accessed_at DESC LIMIT N" with a
	// single index scan — etag-revalidating polls land here frequently.
	// idx_sub_accessed (accessed_at alone) serves the retention DELETE
	// (WHERE accessed_at < cutoff); leading-column user_id in the composite
	// idx can't, same rationale as traffic_snapshots.
	AccessedAt time.Time `gorm:"index:idx_sub_user_time,priority:2;index:idx_sub_accessed"`
	// DeviceID is a keyed per-user digest of the client's declared x-hwid
	// (subdevice.Hasher), NEVER the raw header. The empty string means nothing
	// declared, capture off, or a row that predates capture.
	//
	// Both device columns are varchar with an empty DEFAULT, never text: a
	// text column may not carry a DEFAULT on MySQL (TestSchemaNoDefaultOnTextColumns),
	// and the DEFAULT is what lets AutoMigrate add a NOT NULL column to a
	// populated table. The ADD COLUMN is instant on MySQL 8, metadata-only on
	// Postgres 11+ and O(1) on SQLite, which matters on the busiest table.
	DeviceID string `gorm:"size:16;not null;default:''"`
	// DeviceLabel is the sanitized OS/version/model the same fetch declared
	// (subdevice.Label, at most 64 runes). Admin-only on every read path.
	DeviceLabel string `gorm:"size:64;not null;default:''"`
}

func (r subLogRow) toDomain() domain.SubLog {
	return domain.SubLog{
		ID:          r.ID,
		UserID:      r.UserID,
		IP:          r.IP,
		UA:          r.UA,
		ClientType:  r.ClientType,
		AccessedAt:  r.AccessedAt,
		DeviceID:    r.DeviceID,
		DeviceLabel: r.DeviceLabel,
	}
}

type syncTaskRow struct {
	ID         int64  `gorm:"primaryKey;autoIncrement"`
	Type       string `gorm:"size:64;not null;index:idx_task_due,priority:1"`
	Status     string `gorm:"size:32;not null;index:idx_task_due,priority:2;index:idx_task_due_run,priority:1"`
	TargetType string `gorm:"size:64;not null;index:idx_task_target,priority:1"`
	TargetID   int64  `gorm:"not null;index:idx_task_target,priority:2"`
	Summary    string `gorm:"size:255"`
	Payload    string `gorm:"type:text"`
	LastError  string `gorm:"type:text"`
	Attempts   int
	// ListDue is `status=? AND next_run_at<=? AND type IN ? ORDER BY next_run_at,
	// id`. Either index can serve it: idx_task_due (type, status, next_run_at)
	// for a narrow type set, idx_task_due_run (status, next_run_at) when the
	// planner prefers walking the due rows in order and filtering type. Before
	// the type filter existed only idx_task_due_run was usable (idx_task_due
	// leads with `type`, which the query never predicated).
	NextRunAt time.Time `gorm:"index:idx_task_due,priority:3;index:idx_task_due_run,priority:2"`
	CreatedAt time.Time
	UpdatedAt time.Time
	// idx_task_finished covers the hourly cleanup paths
	// (DeleteSucceededBefore + DeleteFinished) which filter on
	// finished_at. Neither idx_task_due (type, status, next_run_at)
	// nor idx_task_target (target_type, target_id) helps; without
	// this index the prune scans the whole table.
	FinishedAt *time.Time `gorm:"index:idx_task_finished"`
}

func (syncTaskRow) TableName() string { return "sync_tasks" }

func (r *syncTaskRow) toDomain() *domain.SyncTask {
	return &domain.SyncTask{
		ID:         r.ID,
		Type:       domain.SyncTaskType(r.Type),
		Status:     domain.SyncTaskStatus(r.Status),
		TargetType: r.TargetType,
		TargetID:   r.TargetID,
		Summary:    r.Summary,
		Payload:    r.Payload,
		LastError:  r.LastError,
		Attempts:   r.Attempts,
		NextRunAt:  r.NextRunAt,
		CreatedAt:  r.CreatedAt,
		UpdatedAt:  r.UpdatedAt,
		FinishedAt: r.FinishedAt,
	}
}

func syncTaskFromDomain(t *domain.SyncTask) *syncTaskRow {
	return &syncTaskRow{
		ID:         t.ID,
		Type:       string(t.Type),
		Status:     string(t.Status),
		TargetType: t.TargetType,
		TargetID:   t.TargetID,
		Summary:    t.Summary,
		Payload:    t.Payload,
		LastError:  t.LastError,
		Attempts:   t.Attempts,
		NextRunAt:  t.NextRunAt,
		CreatedAt:  t.CreatedAt,
		UpdatedAt:  t.UpdatedAt,
		FinishedAt: t.FinishedAt,
	}
}

type xuiPanelRow struct {
	ID int64 `gorm:"primaryKey;autoIncrement"`
	// Kind selects the adapter. Empty is the legacy 3X-UI value and is
	// normalized on read, so this is an additive migration with no backfill.
	Kind     string `gorm:"size:32;not null;default:'';index"`
	Name     string `gorm:"size:128;uniqueIndex;not null"`
	URL      string `gorm:"size:512;not null"`
	APIToken string `gorm:"type:text"`
	Username string `gorm:"size:255"`
	Password string `gorm:"type:text"`
	Remark   string `gorm:"size:255"`
	Region   string `gorm:"size:32"`
	Tags     jsonStrings
	// Additive preference; empty legacy values are effectively stable. Keep raw
	// values so omitted edits cannot erase preferences written by newer builds.
	UpdateChannel string `gorm:"size:16;not null;default:''"`
	// AuthMethod: "" (auto) / "token" / "password"; InsecureSkipVerify skips TLS
	// cert checks for this panel. AutoMigrate adds both; empty/false on legacy rows.
	AuthMethod         string `gorm:"size:16;default:''"`
	InsecureSkipVerify bool   `gorm:"default:false"`
	// ---- Version-identity snapshot (v3.6.0-beta.1) ----
	// Written by the boot-time compat probe + future admin "refresh version"
	// actions. Empty / NULL = never probed. Column-scoped writes via
	// UpdateVersion avoid clobbering admin-edited credentials on a
	// concurrent Save() — same lifecycle as nodes.health_state.
	PanelVersion     string `gorm:"size:32;default:''"`
	XrayVersion      string `gorm:"size:32;default:''"`
	VersionCheckedAt *time.Time
	// ---- IP-cap enforcement probe (v3.9.2-beta.16) ----
	// Whether limitIp actually bans anything on this node. AutoMigrate adds
	// both; legacy rows read back empty, which maps to "unknown" rather than
	// to a state that reassures or accuses. Written column-scoped via
	// UpdateIPLimitEnforcement for the same reason as the version columns.
	IPLimitEnforcement string `gorm:"size:24;default:''"`
	IPLimitProbedAt    *time.Time
	// AuditCollect is how much a native node records of its destination rules'
	// hits: off, hits or hits_and_usage. A sized varchar with a default, never
	// text, so a legacy row reads as the default after AutoMigrate. Written ONLY
	// by UpdateNativeMetadata: Save omits it on update.
	AuditCollect string `gorm:"column:audit_collect;size:16;not null;default:'hits'"`
	// DestResolve is how a native node's routing treats a hostname against IP
	// rules: as_is or on_demand. Same shape and same rule as AuditCollect: a
	// sized varchar with a default, written ONLY by UpdateNativeMetadata (Save
	// omits it on update).
	DestResolve string `gorm:"column:dest_resolve;size:16;not null;default:'as_is'"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type mailSettingsRow struct {
	ID           int64 `gorm:"primaryKey"`
	Enabled      bool
	SMTPHost     string `gorm:"size:255"`
	SMTPPort     int
	SMTPUsername string `gorm:"size:255"`
	SMTPPassword string `gorm:"type:text"`
	FromEmail    string `gorm:"size:255"`
	FromName     string `gorm:"size:128"`
	Encryption   string `gorm:"size:16"`
	UpdatedAt    time.Time
}

func (mailSettingsRow) TableName() string { return "mail_settings" }

func (r *mailSettingsRow) toDomain() (domain.MailSettings, error) {
	password, err := decryptSecret(r.SMTPPassword)
	if err != nil {
		return domain.MailSettings{}, err
	}
	return domain.MailSettings{
		Enabled:      r.Enabled,
		SMTPHost:     r.SMTPHost,
		SMTPPort:     r.SMTPPort,
		SMTPUsername: r.SMTPUsername,
		SMTPPassword: password,
		FromEmail:    r.FromEmail,
		FromName:     r.FromName,
		Encryption:   r.Encryption,
	}, nil
}

func mailSettingsFromDomain(s domain.MailSettings) (*mailSettingsRow, error) {
	password, err := encryptSecret(s.SMTPPassword)
	if err != nil {
		return nil, err
	}
	return &mailSettingsRow{
		ID:           1,
		Enabled:      s.Enabled,
		SMTPHost:     s.SMTPHost,
		SMTPPort:     s.SMTPPort,
		SMTPUsername: s.SMTPUsername,
		SMTPPassword: password,
		FromEmail:    s.FromEmail,
		FromName:     s.FromName,
		Encryption:   s.Encryption,
	}, nil
}

type mailTemplateRow struct {
	Kind      string `gorm:"size:32;primaryKey"`
	Subject   string `gorm:"size:255"`
	Body      string `gorm:"type:text"`
	Enabled   bool
	UpdatedAt time.Time
}

func (mailTemplateRow) TableName() string { return "mail_templates" }

func (r *mailTemplateRow) toDomain() *domain.MailTemplate {
	return &domain.MailTemplate{
		Kind:      domain.MailReminderKind(r.Kind),
		Subject:   r.Subject,
		Body:      r.Body,
		Enabled:   r.Enabled,
		UpdatedAt: r.UpdatedAt,
	}
}

func mailTemplateFromDomain(t *domain.MailTemplate) *mailTemplateRow {
	return &mailTemplateRow{
		Kind:    string(t.Kind),
		Subject: t.Subject,
		Body:    t.Body,
		Enabled: t.Enabled,
	}
}

type mailSentRow struct {
	ID        int64  `gorm:"primaryKey;autoIncrement"`
	UserID    int64  `gorm:"not null;uniqueIndex:uk_mail_once,priority:1"`
	Kind      string `gorm:"size:32;not null;uniqueIndex:uk_mail_once,priority:2"`
	WindowKey string `gorm:"size:128;not null;uniqueIndex:uk_mail_once,priority:3"`
	ToEmail   string `gorm:"size:255;not null"`
	// idx_mail_sent_at covers the hourly retention DELETE
	// (WHERE sent_at < cutoff). uk_mail_once can't serve it — user_id
	// leads — so without the dedicated index the prune degenerates to
	// a full table scan as mail_sent grows.
	SentAt time.Time `gorm:"index:idx_mail_sent_at"`
}

func (mailSentRow) TableName() string { return "mail_sent" }

func (xuiPanelRow) TableName() string { return "xui_panels" }

func (r *xuiPanelRow) toDomain() (*domain.XUIPanel, error) {
	apiToken, err := decryptSecret(r.APIToken)
	if err != nil {
		return nil, err
	}
	password, err := decryptSecret(r.Password)
	if err != nil {
		return nil, err
	}
	return &domain.XUIPanel{
		ID:                 r.ID,
		Kind:               domain.NormalizePanelKind(domain.PanelKind(r.Kind)),
		Name:               r.Name,
		URL:                r.URL,
		APIToken:           apiToken,
		Username:           r.Username,
		Password:           password,
		Remark:             r.Remark,
		Region:             r.Region,
		Tags:               []string(r.Tags),
		UpdateChannel:      domain.PanelUpdateChannel(r.UpdateChannel),
		AuthMethod:         domain.XUIAuthMethod(r.AuthMethod),
		InsecureSkipVerify: r.InsecureSkipVerify,
		PanelVersion:       r.PanelVersion,
		XrayVersion:        r.XrayVersion,
		VersionCheckedAt:   r.VersionCheckedAt,
		// Anything unrecognised — a legacy empty string, a hand-edited row,
		// a state a newer build wrote — reads as unknown. The alternative is
		// surfacing junk as a verdict about somebody's node.
		IPLimitEnforcement: normalizeIPLimitEnforcement(r.IPLimitEnforcement),
		IPLimitProbedAt:    r.IPLimitProbedAt,
		AuditCollect:       domain.NormalizeAuditCollect(domain.AuditCollect(r.AuditCollect)),
		DestResolve:        domain.NormalizeDestResolve(domain.DestResolve(r.DestResolve)),
	}, nil
}

func xuiPanelFromDomain(p *domain.XUIPanel) (*xuiPanelRow, error) {
	apiToken, err := encryptSecret(p.APIToken)
	if err != nil {
		return nil, err
	}
	password, err := encryptSecret(p.Password)
	if err != nil {
		return nil, err
	}
	return &xuiPanelRow{
		ID:                 p.ID,
		Kind:               string(domain.NormalizePanelKind(p.Kind)),
		Name:               p.Name,
		URL:                p.URL,
		APIToken:           apiToken,
		Username:           p.Username,
		Password:           password,
		Remark:             p.Remark,
		Region:             p.Region,
		Tags:               jsonStrings(p.Tags),
		UpdateChannel:      string(p.UpdateChannel),
		AuthMethod:         string(p.AuthMethod),
		InsecureSkipVerify: p.InsecureSkipVerify,
		PanelVersion:       p.PanelVersion,
		XrayVersion:        p.XrayVersion,
		VersionCheckedAt:   p.VersionCheckedAt,
		IPLimitEnforcement: string(normalizeIPLimitEnforcement(string(p.IPLimitEnforcement))),
		IPLimitProbedAt:    p.IPLimitProbedAt,
		AuditCollect:       string(domain.NormalizeAuditCollect(p.AuditCollect)),
		DestResolve:        string(domain.NormalizeDestResolve(p.DestResolve)),
	}, nil
}

// normalizeIPLimitEnforcement keeps an unreadable stored value from becoming a
// claim about a node. Both directions go through it so a round trip cannot
// launder junk into the domain, and an admin edit of the panel (a full Save,
// which carries every column) cannot write junk back.
func normalizeIPLimitEnforcement(s string) domain.IPLimitEnforcement {
	if e := domain.IPLimitEnforcement(s); e.Valid() {
		return e
	}
	return domain.IPLimitEnforcementUnknown
}

func (subLogRow) TableName() string { return "sub_logs" }

// separatorRow stores subscription-list separators (the "----- Taiwan -----"
// decoration rows). Lives in its own table so node-iterating workers
// (traffic / health / reconcile) never see them and don't need a runtime
// IsSeparator() check on every row. Replaces the pre-v3.0.0-beta.7 model
// of mixing separators into `nodes` with a `kind` column + a synthetic
// negative inbound_id; V4 requires that V3 already migrated those rows.
type separatorRow struct {
	ID          int64  `gorm:"primaryKey;autoIncrement"`
	DisplayName string `gorm:"size:255;not null"`
	SortOrder   int    `gorm:"default:0"`
	// *bool, not bool. GORM omits a zero-valued field from an INSERT when the
	// column carries a default, so a plain `bool` with `default:true` CANNOT
	// store false on create: an admin creating a separator with the toggle off
	// got an enabled one. The column default is kept because AutoMigrate uses
	// it to backfill rows that predate the column; the pointer is what stops
	// Go's false from reading as "unset". Same trap the geo streak repo
	// documents on its `complete` column.
	Enabled *bool `gorm:"default:true"`
	// Mode replaces the legacy show_in_all_groups bool. "global" =
	// visible everywhere; "node_bound" = visible only when the group
	// being rendered contains at least one node listed in NodeIDs.
	Mode string `gorm:"size:32;not null;default:global"`
	// NodeIDs is the gate set when Mode='node_bound'. Empty under that
	// mode means "never visible" (explicit hidden state).
	NodeIDs   jsonInt64s
	CreatedAt time.Time
}

func (separatorRow) TableName() string { return "nodes_separator" }

func (r *separatorRow) toDomain() *domain.SeparatorEntry {
	mode := domain.SeparatorMode(r.Mode)
	// Coerce stray / empty values to the safe default. AutoMigrate sets
	// the column default to "global", but rows mid-upgrade or hand-edited
	// by an admin could carry anything.
	if mode != domain.SeparatorModeGlobal && mode != domain.SeparatorModeNodeBound {
		mode = domain.SeparatorModeGlobal
	}
	return &domain.SeparatorEntry{
		ID:          r.ID,
		DisplayName: r.DisplayName,
		SortOrder:   r.SortOrder,
		Enabled:     r.Enabled != nil && *r.Enabled,
		Mode:        mode,
		NodeIDs:     []int64(r.NodeIDs),
		CreatedAt:   r.CreatedAt,
	}
}

func separatorFromDomain(s *domain.SeparatorEntry) *separatorRow {
	mode := s.Mode
	if mode != domain.SeparatorModeGlobal && mode != domain.SeparatorModeNodeBound {
		mode = domain.SeparatorModeGlobal
	}
	return &separatorRow{
		ID:          s.ID,
		DisplayName: s.DisplayName,
		SortOrder:   s.SortOrder,
		Enabled:     &s.Enabled,
		Mode:        string(mode),
		NodeIDs:     jsonInt64s(s.NodeIDs),
		CreatedAt:   s.CreatedAt,
	}
}

// ---- JSON field wrappers (driver.Valuer / sql.Scanner) ----

// jsonInt64s persists []int64 as a JSON array column. Mirrors jsonStrings
// — used for separatorRow.GroupIDs.
type jsonInt64s []int64

func (j jsonInt64s) Value() (driver.Value, error) {
	if j == nil {
		return "[]", nil
	}
	b, err := json.Marshal(j)
	return string(b), err
}

// GormDBDataType pins the column to text on every dialect. Without it GORM's
// Postgres driver infers a `text[]` / `bigint[]` ARRAY column from the
// []string / []int64 underlying type and then rejects the JSON string that
// Value() writes; SQLite and MySQL tolerate the inference, Postgres does not.
// (Same "don't ship a driver-inferred slice/json column type — use text" rule
// the project applies elsewhere.)
func (jsonInt64s) GormDBDataType(*gorm.DB, *schema.Field) string { return "text" }

func (j *jsonInt64s) Scan(value any) error {
	if value == nil {
		*j = nil
		return nil
	}
	var b []byte
	switch v := value.(type) {
	case []byte:
		b = v
	case string:
		b = []byte(v)
	default:
		return fmt.Errorf("unsupported scan type for jsonInt64s: %T", value)
	}
	if len(b) == 0 {
		*j = nil
		return nil
	}
	return json.Unmarshal(b, j)
}

type jsonStrings []string

func (j jsonStrings) Value() (driver.Value, error) {
	if j == nil {
		return "[]", nil
	}
	b, err := json.Marshal(j)
	return string(b), err
}

// GormDBDataType — see jsonInt64s.GormDBDataType. Pins recovery_codes /
// enabled_rule_sets / tags / domains to a text column on every dialect so
// Postgres doesn't infer a text[] array and reject the JSON string Value writes.
func (jsonStrings) GormDBDataType(*gorm.DB, *schema.Field) string { return "text" }

func (j *jsonStrings) Scan(value any) error {
	if value == nil {
		*j = nil
		return nil
	}
	var b []byte
	switch v := value.(type) {
	case []byte:
		b = v
	case string:
		b = []byte(v)
	default:
		return fmt.Errorf("unsupported scan type for jsonStrings: %T", value)
	}
	if len(b) == 0 {
		*j = nil
		return nil
	}
	return json.Unmarshal(b, j)
}

// jsonRoleRules persists []config.SSORoleRule as a JSON blob in the
// saml_settings / oidc_settings table. Same shape as jsonStrings — Value()
// returns "[]" for nil so the DB column stays NOT NULL.
type jsonRoleRules []config.SSORoleRule

func (j jsonRoleRules) Value() (driver.Value, error) {
	if j == nil {
		return "[]", nil
	}
	b, err := json.Marshal(j)
	return string(b), err
}

// GormDBDataType — see jsonInt64s.GormDBDataType. []config.SSORoleRule would
// otherwise infer a Postgres array column; pin it to text.
func (jsonRoleRules) GormDBDataType(*gorm.DB, *schema.Field) string { return "text" }

func (j *jsonRoleRules) Scan(value any) error {
	if value == nil {
		*j = nil
		return nil
	}
	var b []byte
	switch v := value.(type) {
	case []byte:
		b = v
	case string:
		b = []byte(v)
	default:
		return fmt.Errorf("unsupported scan type for jsonRoleRules: %T", value)
	}
	if len(b) == 0 {
		*j = nil
		return nil
	}
	return json.Unmarshal(b, j)
}

// jsonGroupRules persists []config.SSOGroupRule as a JSON blob, the same
// way jsonRoleRules does for the role rules that live beside it. Kept as a
// distinct type rather than a generic one because the Scan error message
// naming the actual column is worth more than the saved lines when a row
// fails to decode.
type jsonGroupRules []config.SSOGroupRule

func (j jsonGroupRules) Value() (driver.Value, error) {
	if j == nil {
		return "[]", nil
	}
	b, err := json.Marshal(j)
	return string(b), err
}

func (jsonGroupRules) GormDBDataType(*gorm.DB, *schema.Field) string { return "text" }

func (j *jsonGroupRules) Scan(value any) error {
	if value == nil {
		*j = nil
		return nil
	}
	var b []byte
	switch v := value.(type) {
	case []byte:
		b = v
	case string:
		b = []byte(v)
	default:
		return fmt.Errorf("unsupported scan type for jsonGroupRules: %T", value)
	}
	if len(b) == 0 {
		*j = nil
		return nil
	}
	return json.Unmarshal(b, j)
}

// jsonPermOverrides persists []domain.PermissionOverride as a JSON blob on the
// users table (RBAC v2 per-user grant/deny). Same shape as jsonRoleRules —
// Value returns "[]" for nil so the column stays NOT NULL / text; Scan tolerates
// NULL so AutoMigrate needs no backfill.
type jsonPermOverrides []domain.PermissionOverride

func (j jsonPermOverrides) Value() (driver.Value, error) {
	if j == nil {
		return "[]", nil
	}
	b, err := json.Marshal(j)
	return string(b), err
}

// GormDBDataType — see jsonInt64s.GormDBDataType. []domain.PermissionOverride
// would otherwise infer a Postgres array/composite column; pin it to text.
func (jsonPermOverrides) GormDBDataType(*gorm.DB, *schema.Field) string { return "text" }

func (j *jsonPermOverrides) Scan(value any) error {
	if value == nil {
		*j = nil
		return nil
	}
	var b []byte
	switch v := value.(type) {
	case []byte:
		b = v
	case string:
		b = []byte(v)
	default:
		return fmt.Errorf("unsupported scan type for jsonPermOverrides: %T", value)
	}
	if len(b) == 0 {
		*j = nil
		return nil
	}
	return json.Unmarshal(b, j)
}

type jsonTagFilter domain.TagFilter

func (j jsonTagFilter) Value() (driver.Value, error) {
	// No condition selects nothing (ADR 0046 §2). Before 4.5 that was so under
	// "any" only and every other mode selected every node, so it is always
	// written as "any": a version rolled back to must not hand out more, and
	// the startup upgrade can tell a row this version wrote from an older one.
	if domain.TagFilter(j).Empty() {
		j.Mode = "any"
	}
	b, err := json.Marshal(domain.TagFilter(j))
	return string(b), err
}

// GormDBDataType — see jsonInt64s.GormDBDataType. The struct would otherwise
// let the Postgres driver infer a column type from its fields; pin it to text
// (it's stored as a JSON blob on the groups table). Load-bearing for grouping.
func (jsonTagFilter) GormDBDataType(*gorm.DB, *schema.Field) string { return "text" }

func (j *jsonTagFilter) Scan(value any) error {
	if value == nil {
		return nil
	}
	var b []byte
	switch v := value.(type) {
	case []byte:
		b = v
	case string:
		b = []byte(v)
	default:
		return fmt.Errorf("unsupported scan type for jsonTagFilter: %T", value)
	}
	return json.Unmarshal(b, (*domain.TagFilter)(j))
}

type jsonLayout domain.Layout

func (j jsonLayout) Value() (driver.Value, error) {
	b, err := json.Marshal(domain.Layout(j))
	return string(b), err
}

// GormDBDataType — see jsonTagFilter.GormDBDataType. The Layout struct is also
// a JSON blob on the groups table; pin it to text for Postgres.
func (jsonLayout) GormDBDataType(*gorm.DB, *schema.Field) string { return "text" }

func (j *jsonLayout) Scan(value any) error {
	if value == nil {
		return nil
	}
	var b []byte
	switch v := value.(type) {
	case []byte:
		b = v
	case string:
		b = []byte(v)
	default:
		return fmt.Errorf("unsupported scan type for jsonLayout: %T", value)
	}
	return json.Unmarshal(b, (*domain.Layout)(j))
}

// jsonRelays persists a node's []domain.RelayLine (transit fronts) as a JSON
// array column on the nodes table. Same shape as jsonStrings / jsonLayout.
type jsonRelays []domain.RelayLine

func (j jsonRelays) Value() (driver.Value, error) {
	// Return "[]" (not nil) for the empty case so the column stays NOT NULL
	// and GORM keeps inferring it as a text data type — mirrors jsonRoleRules.
	if len(j) == 0 {
		return "[]", nil
	}
	if err := domain.CheckRelayLabelsResolved(j); err != nil {
		return nil, err
	}
	// Always write both label keys (ADR 0040): an empty value then means an
	// explicit clear, which the startup backfill must not overwrite.
	lines := append([]domain.RelayLine(nil), j...)
	for i := range lines {
		if lines[i].Tags == nil {
			lines[i].Tags = []string{}
		}
	}
	b, err := json.Marshal(lines)
	return string(b), err
}

// GormDBDataType — see jsonInt64s.GormDBDataType. []domain.RelayLine would
// otherwise make Postgres infer a composite/array column; pin it to text.
func (jsonRelays) GormDBDataType(*gorm.DB, *schema.Field) string { return "text" }

func (j *jsonRelays) Scan(value any) error {
	if value == nil {
		*j = nil
		return nil
	}
	var b []byte
	switch v := value.(type) {
	case []byte:
		b = v
	case string:
		b = []byte(v)
	default:
		return fmt.Errorf("unsupported scan type for jsonRelays: %T", value)
	}
	if len(b) == 0 {
		*j = nil
		return nil
	}
	return json.Unmarshal(b, (*[]domain.RelayLine)(j))
}

// jsonRelayHealth persists health-worker-owned relay probe snapshots separately
// from the admin-owned relay configuration, avoiding lost updates between the
// node editor and the periodic health loop.
type jsonRelayHealth []domain.RelayHealth

func (j jsonRelayHealth) Value() (driver.Value, error) {
	if len(j) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal([]domain.RelayHealth(j))
	return string(b), err
}

func (jsonRelayHealth) GormDBDataType(*gorm.DB, *schema.Field) string { return "text" }

func (j *jsonRelayHealth) Scan(value any) error {
	if value == nil {
		*j = nil
		return nil
	}
	var b []byte
	switch v := value.(type) {
	case []byte:
		b = v
	case string:
		b = []byte(v)
	default:
		return fmt.Errorf("unsupported scan type for jsonRelayHealth: %T", value)
	}
	if len(b) == 0 {
		*j = nil
		return nil
	}
	return json.Unmarshal(b, (*[]domain.RelayHealth)(j))
}

// jsonFamilyHealth persists the health-worker-owned per-address-family probe
// snapshot (ADR 0045 §5), serialized exactly like jsonRelayHealth.
type jsonFamilyHealth []domain.AddressFamilyHealth

func (j jsonFamilyHealth) Value() (driver.Value, error) {
	if len(j) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal([]domain.AddressFamilyHealth(j))
	return string(b), err
}

func (jsonFamilyHealth) GormDBDataType(*gorm.DB, *schema.Field) string { return "text" }

func (j *jsonFamilyHealth) Scan(value any) error {
	if value == nil {
		*j = nil
		return nil
	}
	var b []byte
	switch v := value.(type) {
	case []byte:
		b = v
	case string:
		b = []byte(v)
	default:
		return fmt.Errorf("unsupported scan type for jsonFamilyHealth: %T", value)
	}
	if len(b) == 0 {
		*j = nil
		return nil
	}
	return json.Unmarshal(b, (*[]domain.AddressFamilyHealth)(j))
}

// ---- Schema ----

// schemaModels is every current row managed by AutoMigrate and inspected by
// schema_guard_test. Retired V2 tables are never created by the V4 binary.
var schemaModels = []any{
	&schemaMigrationRow{},
	&userRow{},
	&roleRow{},
	&roleAssignmentRow{},
	&groupRow{},
	&nodeRow{},
	// ownershipRow (user_xui_clients) is intentionally NOT here: v3.9.0 retired the
	// per-node ownership model. A fresh install never creates the table; an upgrade
	// keeps its existing one (AutoMigrate leaves untracked tables alone) until the
	// shared-client migration DROPs it. The ownership repo tolerates its absence.
	&pspClientRow{},
	&pspClientInboundRow{},
	&nodeAgentRow{},
	&nodeAgentStreamRow{},
	&nodeAgentIssueRow{},
	&nodeAgentTaskRow{},
	&nodeAgentTaskResultQuarantineRow{},
	&trafficRow{},
	&clientTrafficRow{},
	&nodeTrafficRow{},
	&trafficHourlyRow{},
	&clientTrafficHourlyRow{},
	&nodeTrafficHourlyRow{},
	&auditRow{},
	&authEventRow{},
	&ssoAssertionSeenRow{},
	&samlLoginRequestRow{},
	&authTokenRow{},
	&webauthnCredentialRow{},
	&subLogRow{},
	&geoStreakRow{},
	&riskSignalRow{},
	&connectionHistoryRow{},
	&flagRecordRow{},
	&riskReviewRow{},
	&syncTaskRow{},
	&xuiPanelRow{},
	&separatorRow{},
	&settingRow{},
	&scopeSettingRow{},
	&mailSettingsRow{},
	&mailTemplateRow{},
	&mailSentRow{},
	&samlConfigRow{},
	&oidcConfigRow{},
	&dnsCredentialRow{},
	&acmeAccountRow{},
	&tlsCertificateRow{},
	&certEventRow{},
	// Node host telemetry (v4.x). Four tables because the four shapes are read
	// differently: one row per agent, an append-only range, a per-layout list,
	// and an upserted hourly aggregate.
	&nodeHostObservationRow{},
	&nodeHostMetricSampleRow{},
	&nodeInterfaceMetricSampleRow{},
	&nodeHostMetricHourlyRow{},
	// Destination policy ("access control", v4.x): definitions, publish
	// bookkeeping and per-agent delivery state. See dest_schema.go.
	&destListRow{},
	&destPolicyRow{},
	&destExemptionRow{},
	&destSourceRuleRow{},
	&destPolicyStateRow{},
	&destPolicySnapshotRow{},
	&destAgentPolicyRow{},
	// Destination-rule hit records (v4.x): hourly aggregates, the batch ids
	// that keep a re-sent batch from counting twice, and the per-hour counts
	// of reported rows that were not stored. See dest_hit_schema.go.
	&destHitRow{},
	&destAuditBatchRow{},
	&destAuditDropRow{},
	&destUsageRow{},
	// Privacy and terms: the published documents and who accepted which
	// consent version. See legal_repo.go.
	&legalDocumentRow{},
	&legalConsentRow{},
	&transitForwardRow{},
	&transitForwardHourlyRow{},
	&transitLinkRow{},
	&transitProbeRow{},
	&transitFrontRow{},
	&sourceGuardCloudflareRow{},
	&sourceGuardHitRow{},
	&transitRouteRow{},
	&transitRouteListRow{},
	// Per-line subscription ordering: explicit positions of relay lines.
	&subscriptionLinePositionRow{},
}

// EnsureSchema validates the supported input before performing any DDL, then
// maintains the current schema and applies the bounded V3 -> V4 bridge.
func EnsureSchema(db *gorm.DB) error {
	empty, err := inspectSchemaBaseline(db)
	if err != nil {
		return err
	}
	if empty {
		if err := beginEmptyV4Initialization(db); err != nil {
			return err
		}
	}
	if err := autoMigrateCurrentSchema(db); err != nil {
		return err
	}
	if err := migrateV3ToV4(db); err != nil {
		return err
	}
	if err := repairTrafficCounterNulls(db); err != nil {
		return err
	}
	if err := migrateV4_2(db); err != nil {
		return err
	}
	if err := migrateV4_3(db); err != nil {
		return err
	}
	if err := migrateV4_5(db); err != nil {
		return err
	}
	return seedBuiltinRoles(db)
}

// seedBuiltinRoles ensures the three built-in roles (RBAC v2) exist after
// AutoMigrate. It runs on every boot and is idempotent:
//
//   - The Global Administrator (slug "admin") is UPSERTED, self-healing: its
//     definition columns are forced to the canonical immutable {"Global
//     Administrator", ["*"]} every boot. This is safe precisely because the role
//     is immutable — there are no admin edits to preserve — and it guarantees a
//     bad migration or manual DB edit can never leave the panel with a GA that
//     silently lost the wildcard and no recovery role (M4 / security invariant #1).
//     Keeping slug "admin" makes the migration zero-row-change: every existing
//     users.role='admin' row, CountEnabledAdmins ("WHERE role='admin'"), the JWT
//     "r" claim, and existing SSO rules carry forward untouched.
//   - operator and user are INSERT-IF-ABSENT by slug (never overwrite), so a
//     later admin edit to their permission set survives a restart — mirroring
//     initAdminIfNeeded's create-once posture.
//
// Seeded permission sets reproduce today's role powers exactly, so the migration
// is behaviourally a no-op until enforcement flips on in a later phase.
func seedBuiltinRoles(db *gorm.DB) error {
	ga := roleRow{
		Slug:        string(domain.RoleAdmin),
		Name:        "Global Administrator",
		Description: "Holds every permission. Immutable and can never be locked out.",
		Builtin:     true,
		Immutable:   true,
		Permissions: jsonStrings{string(domain.PermAll)},
	}
	var existing roleRow
	switch err := db.Where("slug = ?", ga.Slug).First(&existing).Error; {
	case errors.Is(err, gorm.ErrRecordNotFound):
		if err := db.Create(&ga).Error; err != nil {
			return fmt.Errorf("seed global-administrator role: %w", err)
		}
	case err != nil:
		return fmt.Errorf("load global-administrator role: %w", err)
	default:
		// Self-heal the definition columns (never the id/created_at). Column-scoped
		// Updates so we touch only what the immutable contract owns.
		if err := db.Model(&roleRow{}).Where("slug = ?", ga.Slug).Updates(map[string]any{
			"name":        ga.Name,
			"description": ga.Description,
			"builtin":     true,
			"immutable":   true,
			"permissions": ga.Permissions,
		}).Error; err != nil {
			return fmt.Errorf("self-heal global-administrator role: %w", err)
		}
	}

	// operator: the exact closure of today's staffGroup access (day-to-day user
	// management + per-user traffic + sync), minus every admin-only break-glass
	// permission (no users.elevate, no *.write infra, no node-aggregate traffic).
	editable := []roleRow{
		{
			Slug:        string(domain.RoleOperator),
			Name:        "Operator",
			Description: "Day-to-day user management without integration credentials or system settings.",
			Builtin:     true,
			Permissions: jsonStrings{
				string(domain.PermUsersRead), string(domain.PermUsersWrite), string(domain.PermUsersDelete),
				string(domain.PermTrafficRead), string(domain.PermTrafficWrite), string(domain.PermSyncOperate),
				string(domain.PermNodesRead), string(domain.PermNodesToggle), string(domain.PermGroupsRead),
				string(domain.PermContentRead), string(domain.PermAuditRead),
			},
		},
		{
			Slug:        string(domain.RoleUser),
			Name:        "User",
			Description: "End user with self-service access only.",
			Builtin:     true,
			Permissions: jsonStrings{},
		},
	}
	for _, seed := range editable {
		row := seed
		if err := db.Where(roleRow{Slug: row.Slug}).Attrs(row).FirstOrCreate(&row).Error; err != nil {
			return fmt.Errorf("seed builtin role %q: %w", row.Slug, err)
		}
	}
	return nil
}

// repairTrafficCounterNulls is ongoing defensive data repair, not a version
// conversion. It zeroes NULL traffic counters left by columns
// that were added before they had a default. The WHERE clauses make this a
// no-op once every row is non-NULL (the common case) — without them the UPDATE
// rewrote EVERY users + nodes row on every single boot (pure write amplification
// that grows with the deployment).
func repairTrafficCounterNulls(db *gorm.DB) error {
	if err := db.Exec(`
UPDATE users
SET
	lifetime_up_bytes = COALESCE(lifetime_up_bytes, 0),
	lifetime_down_bytes = COALESCE(lifetime_down_bytes, 0),
	lifetime_total_bytes = COALESCE(lifetime_total_bytes, 0)
WHERE lifetime_up_bytes IS NULL OR lifetime_down_bytes IS NULL OR lifetime_total_bytes IS NULL
`).Error; err != nil {
		return err
	}
	if err := db.Exec(`
UPDATE nodes
SET
	lifetime_up_bytes = COALESCE(lifetime_up_bytes, 0),
	lifetime_down_bytes = COALESCE(lifetime_down_bytes, 0),
	lifetime_total_bytes = COALESCE(lifetime_total_bytes, 0),
	last_traffic_up_bytes = COALESCE(last_traffic_up_bytes, 0),
	last_traffic_down_bytes = COALESCE(last_traffic_down_bytes, 0),
	last_traffic_total_bytes = COALESCE(last_traffic_total_bytes, 0),
	last_inbound_up_bytes = COALESCE(last_inbound_up_bytes, 0),
	last_inbound_down_bytes = COALESCE(last_inbound_down_bytes, 0),
	last_inbound_total_bytes = COALESCE(last_inbound_total_bytes, 0),
	last_inbound_seeded = COALESCE(last_inbound_seeded, FALSE)
WHERE lifetime_up_bytes IS NULL OR lifetime_down_bytes IS NULL OR lifetime_total_bytes IS NULL
	OR last_traffic_up_bytes IS NULL OR last_traffic_down_bytes IS NULL OR last_traffic_total_bytes IS NULL
	OR last_inbound_up_bytes IS NULL OR last_inbound_down_bytes IS NULL OR last_inbound_total_bytes IS NULL
	OR last_inbound_seeded IS NULL
`).Error; err != nil {
		return err
	}
	return nil
}

// wrapNotFound maps GORM's ErrRecordNotFound to domain.ErrNotFound so that
// service-layer code can rely on a single sentinel.
func wrapNotFound(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return domain.ErrNotFound
	}
	return err
}

// schemaMigrationRow records one-shot data migrations that must NOT re-run.
//
// The boot-time backfills above are all idempotent — they coalesce NULLs to a
// zero that was always the intended value, so running them twice changes
// nothing. A migration that reinterprets an existing value is different: it is
// correct exactly once, and running it again would corrupt data an operator
// has since entered deliberately. Those need a durable marker, and a row in
// this table is it.
type schemaMigrationRow struct {
	ID        string `gorm:"primaryKey;size:64"`
	AppliedAt time.Time
}

func (schemaMigrationRow) TableName() string { return "schema_migrations" }

// applyOnce runs fn if this migration ID has never been recorded, and records
// it in the SAME transaction as fn's own writes.
//
// The transaction is the whole point: a crash between the data change and the
// marker would otherwise leave the migration eligible to run a second time,
// which for a reinterpreting migration means silent corruption. Either both
// land or neither does.
func applyOnce(db *gorm.DB, id string, fn func(tx *gorm.DB) error) error {
	var count int64
	if err := db.Model(&schemaMigrationRow{}).Where("id = ?", id).Count(&count).Error; err != nil {
		return fmt.Errorf("schema migration %s: check: %w", id, err)
	}
	if count > 0 {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := fn(tx); err != nil {
			return fmt.Errorf("schema migration %s: %w", id, err)
		}
		return tx.Create(&schemaMigrationRow{ID: id, AppliedAt: time.Now().UTC()}).Error
	})
}

func ptrInt(v int) *int { return &v }
