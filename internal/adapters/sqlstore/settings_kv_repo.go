package sqlstore

//lint:file-ignore SA1019 This file intentionally reads v3 legacy fields for the one-time v4 migration.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	nodeprotocol "github.com/KazuhaHub/passwall-protocol/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

// settingRow is one (type, name, value) cell in the unified KV settings
// table. Replaces the previous wide ui_settings row. Grouping by `type` is
// purely organizational — it lets the admin scan the table by category in a
// SQL browser instead of one giant flat list.
//
// encrypted is provided for symmetry with the SAML/OIDC/mail single-row
// tables and is unused by the current UISettings field set (which is all
// non-secret strings, ints, bools, and JSON blobs). Future secret-type
// settings flip this flag and the repo will transparently AES-GCM encrypt
// the value at rest via the shared secrets.go helpers.
type settingRow struct {
	ID        int64  `gorm:"primaryKey;autoIncrement"`
	Type      string `gorm:"size:32;not null;uniqueIndex:uk_setting_kv,priority:1;index:idx_setting_type"`
	Name      string `gorm:"size:128;not null;uniqueIndex:uk_setting_kv,priority:2"`
	Value     string `gorm:"type:text"`
	Encrypted bool   `gorm:"not null;default:false"`
	UpdatedAt time.Time
}

func (settingRow) TableName() string { return "settings" }

// kvSettingsRepo implements ports.SettingsRepo against the KV settings table.
// External contract is unchanged from the previous wide-row repo: Load
// returns a fully populated ports.UISettings, Save persists one. Internals
// flatten that struct into ~40 KV rows and rebuild it on read.
type kvSettingsRepo struct{ db *gorm.DB }

func newKVSettingsRepo(db *gorm.DB) *kvSettingsRepo { return &kvSettingsRepo{db: db} }

func (r *kvSettingsRepo) Load(ctx context.Context, defaults ports.UISettings) (ports.UISettings, error) {
	var rows []settingRow
	if err := r.db.WithContext(ctx).Find(&rows).Error; err != nil {
		return defaults, err
	}

	// Build an addressable target so the descriptor unmarshalers can write
	// into it directly. Start from defaults so missing keys keep their
	// caller-provided default; applyDefaults at the bottom fills the rest.
	out := defaults
	byKey := map[string]settingRow{}
	for _, row := range rows {
		byKey[row.Type+"."+row.Name] = row
	}

	for _, d := range settingDescriptors(&out) {
		row, ok := byKey[d.Type+"."+d.Name]
		if !ok {
			// Setting never written — leave whatever the descriptor's pointer
			// already holds (caller's default).
			continue
		}
		raw := row.Value
		if d.Encrypted || row.Encrypted {
			plain, err := decryptSecret(raw)
			if err != nil {
				return defaults, fmt.Errorf("decrypt setting %s.%s: %w", d.Type, d.Name, err)
			}
			raw = plain
		}
		if err := d.Unmarshal(raw); err != nil {
			return defaults, fmt.Errorf("decode setting %s.%s: %w", d.Type, d.Name, err)
		}
	}

	// 0 = "keep forever" for these retention fields (their UI hints say so), so
	// the bounded default applies ONLY when the key was never written — an
	// explicit 0 must survive. Key-presence is the only way to distinguish unset
	// from an explicit 0 (both are the int zero); applyUISettingsDefaults can't.
	// Guarded on out.X==0 so a non-zero caller default still wins for an unset key.
	if _, ok := byKey["security.traffic_history_days"]; !ok && out.TrafficHistoryDays == 0 {
		out.TrafficHistoryDays = defaultTrafficHistoryDays
	}
	if _, ok := byKey["sub.sub_log_retention_days"]; !ok && out.SubLogRetentionDays == 0 {
		out.SubLogRetentionDays = defaultSubLogRetentionDays
	}
	if _, ok := byKey["security.auth_event_retention_days"]; !ok && out.AuthEventRetentionDays == 0 {
		out.AuthEventRetentionDays = defaultAuthEventRetentionDays
	}
	// Protocol fail-safe: an EXPLICIT zero means every agent report is full,
	// while a missing row means the operator has never selected a cadence and
	// receives the 60-second product default. Do this by key presence rather
	// than applyUISettingsDefaults, which cannot distinguish those two states.
	if _, ok := byKey["runtime.full_report_seconds"]; !ok && out.FullReportSeconds == 0 {
		out.FullReportSeconds = nodeprotocol.DefaultFullReportSeconds
	}
	if _, ok := byKey["runtime.node_poll_seconds"]; !ok && out.NodePollSeconds == 0 {
		out.NodePollSeconds = nodeprotocol.DefaultNextPollSeconds
	}
	// Unlike log retention, task-evidence windows do NOT give explicit zero a
	// special meaning. Default only absent keys from the product policy (not a
	// caller's branding/runtime fallback: that must not select support windows);
	// malformed stored policy fails closed rather than silently shrinking a
	// support promise. No cleanup consumes these settings until task-specific
	// immutable retention deadlines and the remaining lifecycle gates exist.
	policyDefaults := domain.DefaultNodeTaskLifecyclePolicy()
	if _, ok := byKey["runtime.node_task_offline_reconcile_days"]; !ok {
		out.NodeTaskOfflineReconcileDays = policyDefaults.OfflineReconcileDays
	}
	if _, ok := byKey["runtime.node_task_backup_restore_days"]; !ok {
		out.NodeTaskBackupRestoreDays = policyDefaults.BackupRestoreDays
	}
	if _, ok := byKey["runtime.node_task_result_retention_days"]; !ok {
		out.NodeTaskResultRetentionDays = policyDefaults.ResultRetentionDays
	}
	if err := out.NodeTaskLifecyclePolicy().Validate(); err != nil {
		return defaults, fmt.Errorf("load native task lifecycle policy: %w", err)
	}

	return applyUISettingsDefaults(out, defaults), nil
}

// Defaults for the "0 = keep forever" retention fields, applied by Load only
// when the key is absent (see Load).
const (
	defaultTrafficHistoryDays     = 730 // 2y: 2x the longest "last 1 year" chart range
	defaultSubLogRetentionDays    = 7
	defaultAuthEventRetentionDays = 90 // compliance-friendly default; admin may lower or set 0=forever
)

func (r *kvSettingsRepo) Save(ctx context.Context, s ports.UISettings) error {
	policy := s.NodeTaskLifecyclePolicy()
	// Old in-process writers (notably migration and partial struct literals)
	// know none of these fields and pass an all-zero group. Treat that group as
	// OMITTED, not as a reset: preserve any administrator-selected policy in DB.
	// The HTTP boundary distinguishes omission from an explicit zero and always
	// passes a complete validated policy. A partially specified group is invalid.
	omitTaskPolicy := policy == (domain.NodeTaskLifecyclePolicy{})
	if omitTaskPolicy {
		// Preserve the first-save contract of one row per descriptor. Defaults
		// below are INSERT-only for absent policy keys, NEVER an UPDATE/reset.
		policy = domain.DefaultNodeTaskLifecyclePolicy()
		s.NodeTaskOfflineReconcileDays = policy.OfflineReconcileDays
		s.NodeTaskBackupRestoreDays = policy.BackupRestoreDays
		s.NodeTaskResultRetentionDays = policy.ResultRetentionDays
	} else {
		if err := policy.Validate(); err != nil {
			return fmt.Errorf("save native task lifecycle policy: %w", err)
		}
	}
	now := time.Now()
	descriptors := settingDescriptors(&s)
	rows := make([]settingRow, 0, len(descriptors))
	for _, d := range descriptors {
		raw, err := d.Marshal()
		if err != nil {
			return fmt.Errorf("encode setting %s.%s: %w", d.Type, d.Name, err)
		}
		if d.Encrypted {
			enc, err := encryptSecret(raw)
			if err != nil {
				return fmt.Errorf("encrypt setting %s.%s: %w", d.Type, d.Name, err)
			}
			raw = enc
		}
		rows = append(rows, settingRow{
			Type:      d.Type,
			Name:      d.Name,
			Value:     raw,
			Encrypted: d.Encrypted,
			UpdatedAt: now,
		})
	}
	// UPDATE-in-place write model (mirrors Cloudreve): rows that already exist
	// are UPDATEd, never re-INSERTed, so a save no longer burns an auto-increment
	// id per row. A plain batch `INSERT ... ON DUPLICATE KEY UPDATE` is a
	// mixed-mode insert under InnoDB — it reserves (then discards) an autoinc
	// value for every VALUES row that turns out to conflict, so each ~46-row save
	// left a large id gap. Here we SELECT the present keys first, UPDATE those,
	// and INSERT only genuinely-new keys. Still one transaction: all-or-nothing,
	// matching the old single-batch upsert's atomicity. New keys stay lazily
	// created (first save mints exactly one id each).
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// (1) Deterministically fetch the keys already present. We rely on this
		// SELECT — NOT on UPDATE's RowsAffected — because MySQL reports 0 rows
		// affected for an UPDATE whose values are unchanged, which would
		// misclassify an existing row as missing and re-INSERT it (id burn again).
		var existing []settingRow
		if err := tx.Model(&settingRow{}).Select("type", "name").Find(&existing).Error; err != nil {
			return err
		}
		have := make(map[string]bool, len(existing))
		for _, e := range existing {
			have[e.Type+"\x00"+e.Name] = true
		}

		// (2) Existing → pure UPDATE (never mints an id). Missing → collect.
		var missing []settingRow
		var taskPolicyDefaults []settingRow
		for i := range rows {
			row := rows[i]
			if omitTaskPolicy && isNodeTaskLifecycleSetting(row.Type, row.Name) {
				if !have[row.Type+"\x00"+row.Name] {
					taskPolicyDefaults = append(taskPolicyDefaults, row)
				}
				continue
			}
			if have[row.Type+"\x00"+row.Name] {
				// map[string]any, NOT a struct: GORM's struct Updates skips zero
				// values, so value="" / encrypted=false would silently not be
				// written. The map form writes them unconditionally.
				if err := tx.Model(&settingRow{}).
					Where("type = ? AND name = ?", row.Type, row.Name).
					Updates(map[string]any{
						"value":      row.Value,
						"encrypted":  row.Encrypted,
						"updated_at": now,
					}).Error; err != nil {
					return err
				}
			} else {
				missing = append(missing, row)
			}
		}

		// (3) Only genuinely-new keys are inserted (one id each). OnConflict
		// guards the first-insert race between two concurrent Saves seeding the
		// same new key.
		if len(missing) > 0 {
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "type"}, {Name: "name"}},
				DoUpdates: clause.AssignmentColumns([]string{"value", "encrypted", "updated_at"}),
			}).Create(&missing).Error; err != nil {
				return err
			}
		}
		if len(taskPolicyDefaults) > 0 {
			// A legacy writer can race the first explicit administrator save.
			// INSERT ... DO NOTHING preserves a policy inserted after our
			// existence read; generic DoUpdates would reset it to 30/30/90.
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "type"}, {Name: "name"}},
				DoNothing: true,
			}).Create(&taskPolicyDefaults).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func isNodeTaskLifecycleSetting(typ, name string) bool {
	if typ != "runtime" {
		return false
	}
	switch name {
	case "node_task_offline_reconcile_days", "node_task_backup_restore_days", "node_task_result_retention_days":
		return true
	default:
		return false
	}
}

// settingDescriptor is one (type, name) pair backed by a typed UISettings
// field. Marshal serializes the field to the KV string representation;
// Unmarshal parses it back. Encrypted=true routes the value through
// secrets.go enc/dec helpers transparently.
type settingDescriptor struct {
	Type      string
	Name      string
	Encrypted bool
	Marshal   func() (string, error)
	Unmarshal func(raw string) error
}

// KnownSettingNames returns the set of KV `name`s the live settings layer
// recognizes (one per settingDescriptor). Exported so out-of-package writers
// that seed the settings table — notably the v3 migrator's copySettingsKV — can
// be drift-tested against the canonical key set, catching a key that was
// renamed in settingDescriptors but not in the writer (which would silently
// strand the value on a dead key).
func KnownSettingNames() map[string]bool {
	var s ports.UISettings
	descs := settingDescriptors(&s)
	out := make(map[string]bool, len(descs))
	for _, d := range descs {
		out[d.Name] = true
	}
	return out
}

// KnownSettingKeys is like KnownSettingNames but keyed on the FULL "type.name"
// the resolver and write-gate actually match on (applyScopeOverrides builds
// d.Type+"."+d.Name; settingKeyEncrypted matches d.Type && d.Name). The
// OverridableScopeKeys drift guard must validate the full key, not just the
// name — a mistyped type prefix passes a name-only check yet silently no-ops at
// both seams (SetOverride rejects it, applyScopeOverrides skips it).
func KnownSettingKeys() map[string]bool {
	var s ports.UISettings
	descs := settingDescriptors(&s)
	out := make(map[string]bool, len(descs))
	for _, d := range descs {
		out[d.Type+"."+d.Name] = true
	}
	return out
}

// settingKeyEncrypted reports whether (typ, name) is a known setting descriptor
// and, if so, whether it is encrypted-at-rest. Used by the scope-override repo to
// reject writes to unknown keys and to enforce that encrypted (global-only)
// settings are never per-scope overridden (docs §10-3).
func settingKeyEncrypted(typ, name string) (encrypted, known bool) {
	var s ports.UISettings
	for _, d := range settingDescriptors(&s) {
		if d.Type == typ && d.Name == name {
			return d.Encrypted, true
		}
	}
	return false, false
}

// settingDescriptors returns the full mapping between UISettings fields and
// (type, name) KV cells. The order groups rows by `type` so a SQL browser
// displays them by category. To add a new field: declare it on UISettings,
// then add one line in this list.
func settingDescriptors(s *ports.UISettings) []settingDescriptor {
	return []settingDescriptor{
		// site --- branding / domain
		strField("site", "site_title", &s.SiteTitle),
		strField("site", "app_title", &s.AppTitle),
		strField("site", "icon_url", &s.IconURL),
		strField("site", "logo_url", &s.LogoURL),
		strField("site", "logo_url_dark", &s.LogoURLDark),
		strField("site", "footer_text", &s.FooterText),
		strField("site", "theme_color", &s.ThemeColor),
		strField("site", "email_domain", &s.EmailDomain),
		strField("site", "sub_base_url", &s.SubBaseURL),
		strField("site", "panel_path", &s.PanelPath),

		// auth --- JWT + login policy
		strField("auth", "login_mode", &s.LoginMode),
		strField("auth", "jwt_issuer", &s.JWTIssuer),
		intField("auth", "jwt_access_ttl_minutes", &s.JWTAccessTTLMinutes),
		intField("auth", "jwt_refresh_ttl_minutes", &s.JWTRefreshTTLMinutes),
		boolField("auth", "disallow_user_local_login", &s.DisallowUserLocalLogin),
		boolField("auth", "disallow_user_password_change", &s.DisallowUserPasswordChange),

		// sub --- subscription rendering & access
		strField("sub", "sub_path", &s.SubPath),
		intField("sub", "sub_update_interval_hours", &s.SubUpdateIntervalHours),
		strField("sub", "sub_profile_name_template", &s.SubProfileNameTemplate),
		boolField("sub", "sub_region_flag_prefix", &s.SubRegionFlagPrefix),
		strField("sub", "sub_address_family", &s.SubAddressFamily),
		boolField("sub", "sub_block_auto_disable", &s.SubBlockAutoDisable),
		intField("sub", "sub_block_auto_disable_count", &s.SubBlockAutoDisableCount),
		boolField("sub", "sub_block_notify_user", &s.SubBlockNotifyUser),
		intField("sub", "sub_block_notify_max_per_day", &s.SubBlockNotifyMaxPerDay),
		intField("sub", "sub_log_retention_days", &s.SubLogRetentionDays),
		intField("notify", "mail_sent_retention_days", &s.MailSentRetentionDays),
		strField("sub", "sub_import_tutorial_url", &s.SubImportTutorialURL),
		jsonField("sub", "sub_client_rules", &s.SubClientRules),     // legacy, read-only for one-time migration (v3.3.0 → drop v4.0.0)
		jsonField("sub", "sub_import_clients", &s.SubImportClients), // legacy, read-only for one-time migration (v3.3.0 → drop v4.0.0)
		jsonField("sub", "sub_clients", &s.SubClients),
		strField("sub", "sub_client_filter_mode", &s.SubClientFilterMode),

		// security --- rate limits, retentions, emergency access
		intField("security", "sub_per_ip_per_min", &s.SubPerIPPerMin),
		intField("security", "login_per_ip_per_min", &s.LoginPerIPPerMin),
		intField("security", "audit_retention_days", &s.AuditRetentionDays),
		intField("security", "auth_event_retention_days", &s.AuthEventRetentionDays),
		intField("security", "sync_task_retention_days", &s.SyncTaskRetentionDays),
		intField("security", "traffic_history_days", &s.TrafficHistoryDays),
		boolField("security", "emergency_access_enabled", &s.EmergencyAccessEnabled),
		intField("security", "emergency_access_hours", &s.EmergencyAccessHours),
		intField("security", "emergency_access_max_count", &s.EmergencyAccessMaxCount),
		floatField("security", "emergency_access_quota_gb", &s.EmergencyAccessQuotaGB),

		// security --- login protection: CAPTCHA (v3.7.0)
		boolField("security", "captcha_enabled", &s.CaptchaEnabled),
		strField("security", "captcha_provider", &s.CaptchaProvider),
		strField("security", "captcha_trigger", &s.CaptchaTrigger),
		intField("security", "captcha_fail_threshold", &s.CaptchaFailThreshold),
		strField("security", "captcha_site_key", &s.CaptchaSiteKey),
		encStrField("security", "captcha_secret_key", &s.CaptchaSecretKey), // encrypted at rest
		boolField("security", "captcha_register_enabled", &s.CaptchaRegisterEnabled),
		boolField("security", "captcha_forgot_enabled", &s.CaptchaForgotEnabled),
		// security --- login protection: account lockout (v3.7.0)
		boolField("security", "lockout_enabled", &s.LockoutEnabled),
		intField("security", "lockout_threshold", &s.LockoutThreshold),
		intField("security", "lockout_window_minutes", &s.LockoutWindowMinutes),
		intField("security", "lockout_duration_minutes", &s.LockoutDurationMinutes),
		strField("security", "lockout_scope", &s.LockoutScope),
		// security --- self-service password recovery (v3.7.0)
		boolField("security", "password_recovery_enabled", &s.PasswordRecoveryEnabled),
		strField("security", "password_recovery_delivery", &s.PasswordRecoveryDelivery),
		// security --- self-service registration (v3.7.0)
		boolField("security", "registration_enabled", &s.RegistrationEnabled),
		boolField("security", "registration_allow_unverified", &s.RegistrationAllowUnverified),
		strField("security", "registration_email_domains", &s.RegistrationEmailDomains),
		int64Field("security", "registration_default_group_id", &s.RegistrationDefaultGroupID),
		strField("security", "registration_delivery", &s.RegistrationDelivery),
		floatField("security", "registration_default_traffic_gb", &s.RegistrationDefaultTrafficGB),
		intField("security", "registration_default_expire_days", &s.RegistrationDefaultExpireDays),
		// security --- two-factor auth / TOTP (v3.7.0)
		boolField("security", "totp_enabled", &s.TOTPEnabled),
		// security --- passkeys / WebAuthn (v3.7.0)
		boolField("security", "passkey_enabled", &s.PasskeyEnabled),
		boolField("security", "passkey_passwordless", &s.PasskeyPasswordless),
		// security --- alternative 2FA verification methods (v3.7.0)
		boolField("security", "twofa_allow_email", &s.TwoFAAllowEmail),
		intField("security", "twofa_email_resend_cooldown_sec", &s.TwoFAEmailResendCooldownSec),
		intField("security", "code_resend_cooldown_sec", &s.CodeResendCooldownSec),
		boolField("security", "require_2fa_for_staff", &s.Require2FAForStaff),

		// runtime --- cron / performance / tz / global toggles
		strField("runtime", "timezone", &s.Timezone),
		intField("runtime", "cron_traffic_pull_minutes", &s.CronTrafficPullMinutes),
		intField("runtime", "cron_reconcile_minutes", &s.CronReconcileMinutes),
		intField("runtime", "node_poll_seconds", &s.NodePollSeconds),
		intField("runtime", "full_report_seconds", &s.FullReportSeconds),
		intField("runtime", "node_task_offline_reconcile_days", &s.NodeTaskOfflineReconcileDays),
		intField("runtime", "node_task_backup_restore_days", &s.NodeTaskBackupRestoreDays),
		intField("runtime", "node_task_result_retention_days", &s.NodeTaskResultRetentionDays),
		intField("runtime", "max_panel_concurrency", &s.MaxPanelConcurrency),
		boolField("runtime", "allow_user_personal_rules", &s.AllowUserPersonalRules),

		// notice --- user-facing portal widgets
		jsonField("notice", "quick_links", &s.QuickLinks),
		jsonField("notice", "global_announcement", &s.GlobalAnnouncement),

		// notify --- mail trigger thresholds (moved out of mail_settings)
		intField("notify", "expire_before_days", &s.ExpireBeforeDays),
		intField("notify", "traffic_remain_percent", &s.TrafficRemainPercent),

		// geo_anomaly --- concurrent-location anomaly policy (traffic poll).
		// Per-group overridable except ignore_addresses, which is global only;
		// see ports.OverridableScopeKeys and docs/connection-limits.md §12.3.
		// Every int here stores 0 for "never configured" and is NOT defaulted
		// in applyUISettingsDefaults: domain.GeoPolicyFromSettings owns that
		// rule, and a group override of 0 must mean the same thing.
		strField("geo_anomaly", "scope", &s.GeoAnomalyScope),
		intField("geo_anomaly", "max_places", &s.GeoAnomalyMaxPlaces),
		intField("geo_anomaly", "max_regions", &s.GeoAnomalyMaxRegions),
		intField("geo_anomaly", "max_cities", &s.GeoAnomalyMaxCities),
		intField("geo_anomaly", "flag_after_polls", &s.GeoAnomalyFlagAfterPolls),
		intField("geo_anomaly", "clear_after_polls", &s.GeoAnomalyClearAfterPolls),
		floatField("geo_anomaly", "min_placed_ratio", &s.GeoAnomalyMinPlacedRatio),
		strField("geo_anomaly", "co_travel", &s.GeoAnomalyCoTravel),
		boolField("geo_anomaly", "allow_anywhere", &s.GeoAnomalyAllowAnywhere),
		strField("geo_anomaly", "ignore_addresses", &s.GeoAnomalyIgnoreAddresses),
		// geo_anomaly --- automatic temporary suspension (off by default).
		boolField("geo_anomaly", "ban_enabled", &s.GeoAnomalyBanEnabled),
		intField("geo_anomaly", "ban_max_countries", &s.GeoAnomalyBanMaxCountries),
		intField("geo_anomaly", "ban_max_regions", &s.GeoAnomalyBanMaxRegions),
		intField("geo_anomaly", "ban_max_cities", &s.GeoAnomalyBanMaxCities),
		intField("geo_anomaly", "ban_after_polls", &s.GeoAnomalyBanAfterPolls),
		intField("geo_anomaly", "ban_duration_minutes", &s.GeoAnomalyBanDurationMinutes),
		// geo_anomaly --- the detector's fleet-wide runtime (the former
		// constants). GLOBAL only (absent from ports.OverridableScopeKeys),
		// and, like the knobs above, 0 is "never configured":
		// domain.GeoRuntimeFromSettings owns both that and the clamps.
		intField("geo_anomaly", "fresh_window_seconds", &s.GeoAnomalyFreshWindowSeconds),
		intField("geo_anomaly", "shared_exit_min_users", &s.GeoAnomalySharedExitMinUsers),
		intField("geo_anomaly", "ban_max_per_poll", &s.GeoAnomalyBanMaxPerPoll),
		intField("geo_anomaly", "lift_max_per_poll", &s.GeoAnomalyLiftMaxPerPoll),
		intField("geo_anomaly", "infra_refresh_minutes", &s.GeoAnomalyInfraRefreshMinutes),
		intField("geo_anomaly", "infra_host_ttl_minutes", &s.GeoAnomalyInfraHostTTLMinutes),

		// risk --- risk signals (observe only). The judging policy below is
		// per-group overridable; hwid_capture_off is GLOBAL only (absent
		// from ports.OverridableScopeKeys): /sub reads it from the global
		// settings it already loaded.
		//
		// None of them is defaulted in applyUISettingsDefaults. The switches
		// are negative, so false (signal on, capture on) already is the
		// default; each number stores 0 for "never configured", and
		// domain.RiskPolicyFromSettings owns what 0 means — a group override
		// of 0 has to mean the same thing, which a filled-in global default
		// would break.
		boolField("risk", "sub_spread_off", &s.RiskSubSpreadOff),
		boolField("risk", "devices_off", &s.RiskDevicesOff),
		boolField("risk", "dest_block_off", &s.RiskDestBlockOff),
		intField("risk", "dest_block_threshold", &s.RiskDestBlockThreshold),
		boolField("risk", "usage_shift_off", &s.RiskUsageShiftOff),
		boolField("risk", "login_country_off", &s.RiskLoginCountryOff),
		intField("risk", "min_days", &s.RiskMinDays),
		intField("risk", "max_devices", &s.RiskMaxDevices),
		floatField("risk", "usage_ratio", &s.RiskUsageRatio),
		intField("risk", "usage_floor_gb", &s.RiskUsageFloorGB),
		intField("risk", "login_warmup_logins", &s.RiskLoginWarmupLogins),
		intField("risk", "login_hold_days", &s.RiskLoginHoldDays),
		intField("risk", "usage_warmup_days", &s.RiskUsageWarmupDays),
		intField("risk", "usage_flag_days", &s.RiskUsageFlagDays),
		intField("risk", "usage_suspect_days", &s.RiskUsageSuspectDays),
		boolField("risk", "hwid_capture_off", &s.RiskHWIDCaptureOff),
		// risk --- the worker's fleet-wide runtime (the former constants of
		// the loop, the fetch window, the login read, the bell and
		// usage_shift's series). GLOBAL only (absent from
		// ports.OverridableScopeKeys), and 0 is "never configured":
		// domain.RiskRuntimeFromSettings owns both that and the clamps.
		intField("risk", "refresh_interval_minutes", &s.RiskRefreshIntervalMinutes),
		intField("risk", "first_delay_minutes", &s.RiskFirstDelayMinutes),
		intField("risk", "alert_freshness_hours", &s.RiskAlertFreshnessHours),
		intField("risk", "window_days", &s.RiskWindowDays),
		intField("risk", "login_lookback_days", &s.RiskLoginLookbackDays),
		intField("risk", "usage_baseline_days", &s.RiskUsageBaselineDays),
		intField("risk", "usage_recent_days", &s.RiskUsageRecentDays),
		// connection_history's retention. Global like the runtime above,
		// and deliberately NOT given the key-presence default the other
		// retentions get in Load: 0 is the default week here, never "keep
		// forever" (domain.RiskRuntimeFromSettings).
		intField("risk", "connection_retention_days", &s.RiskConnectionRetentionDays),
		// flag_records' retention, the same way: global, no key-presence
		// default, 0 is the shipped 90 days and never "keep forever".
		intField("risk", "flag_record_retention_days", &s.RiskFlagRecordRetentionDays),
		// The risk center's live view: its staleness warning, the refresh
		// cooldown and the device-inference window. Global, 0 = default.
		intField("risk", "live_snapshot_stale_minutes", &s.RiskLiveSnapshotStaleMinutes),
		intField("risk", "live_refresh_cooldown_seconds", &s.RiskLiveRefreshCooldownSeconds),
		intField("risk", "device_infer_hours", &s.RiskDeviceInferHours),

		// dest --- access control (destination policy). Owned by
		// /api/admin/dest/settings. 0 and "" are "never configured";
		// ports.AccessControlEffectiveOf owns the defaults and the clamps, so
		// none of them is defaulted in Load.
		intField("dest", "policy_apply_min_seconds", &s.DestPolicyApplyMinSeconds),
		intField("dest", "list_refresh_hours", &s.DestListRefreshHours),
		strField("dest", "rules_update_mode", &s.DestRulesUpdateMode),
		// ruleset --- the official rule set's online update. Owned by
		// /api/admin/rules/official/mode. "" is "never configured" = manual.
		strField("ruleset", "update_mode", &s.RuleSetUpdateMode),
		// The retention keys are NOT given Load's key-presence default either:
		// 0 is the shipped default (30 / 7 days) and never "keep for ever"
		// (ports.AccessControlEffectiveOf), the same rule as
		// risk.connection_retention_days.
		intField("dest", "hit_retention_days", &s.DestHitRetentionDays),
		intField("dest", "trial_retention_days", &s.DestTrialRetentionDays),
		intField("dest", "usage_retention_days", &s.DestUsageRetentionDays),

		// transit_probe --- link probes (transit.probe.v1). Owned by
		// /api/admin/transit/probe-settings. 0 and "" are "never configured";
		// ports.TransitProbeEffectiveOf owns the defaults, so none is
		// defaulted in Load. Probing is stored inverted: absent = on.
		boolField("transit_probe", "off", &s.TransitProbeOff),
		intField("transit_probe", "interval_seconds", &s.TransitProbeIntervalSeconds),
		intField("transit_probe", "timeout_ms", &s.TransitProbeTimeoutMS),
		strField("transit_probe", "url", &s.TransitProbeURL),
		boolField("transit_probe", "url_off", &s.TransitProbeURLOff),
		boolField("transit_probe", "withhold", &s.TransitProbeWithhold),
		intField("transit_probe", "withhold_after", &s.TransitProbeWithholdAfter),
		intField("transit_probe", "restore_after", &s.TransitProbeRestoreAfter),

		// source_guard --- Cloudflare ranges auto-fetch (ADR 0044), stored
		// inverted: absent = fetch.
		boolField("source_guard", "cloudflare_fetch_off", &s.SourceGuardCloudflareFetchOff),

		// legal --- privacy and terms. legal.consent_version is written by the
		// publish endpoint only (the system settings PUT keeps it as stored).
		boolField("legal", "enabled", &s.LegalEnabled),
		intField("legal", "consent_version", &s.LegalConsentVersion),
		boolField("legal", "disclose_usage", &s.LegalDiscloseUsage),

		// geo --- IP geolocation for access-log region display (offline .mmdb)
		boolField("geo", "geo_ip_enabled", &s.GeoIPEnabled),
		strField("geo", "geo_ip_db_file", &s.GeoIPDBFile),
		boolField("geo", "geo_ip_auto_update", &s.GeoIPAutoUpdate),
		strField("geo", "geo_ip_update_source", &s.GeoIPUpdateSource),
		encStrField("geo", "geo_ip_update_token", &s.GeoIPUpdateToken), // encrypted at rest
		strField("geo", "geo_ip_update_url", &s.GeoIPUpdateURL),
		strField("geo", "geo_ip_update_edition", &s.GeoIPUpdateEdition),
		intField("geo", "geo_ip_update_interval_hours", &s.GeoIPUpdateIntervalHours),

		// cert --- PSP-managed ACME certificate automation (v3.6.4)
		intField("cert", "cert_renew_before_days", &s.CertRenewBeforeDays),
		intField("cert", "cert_renew_check_interval_hours", &s.CertRenewCheckIntervalHours),
	}
}

// ---- Field helpers ----

func strField(typ, name string, dst *string) settingDescriptor {
	return settingDescriptor{
		Type: typ, Name: name,
		Marshal:   func() (string, error) { return *dst, nil },
		Unmarshal: func(raw string) error { *dst = raw; return nil },
	}
}

// encStrField is a string setting whose value is encrypted at rest (AES-GCM via
// secrets.go), the same as the SMTP/SAML/OIDC credential columns. Used for
// provider tokens stored in the KV table (e.g. geo_ip_token). The admin GET
// handler must still mask it (return has_* instead of the value).
func encStrField(typ, name string, dst *string) settingDescriptor {
	d := strField(typ, name, dst)
	d.Encrypted = true
	return d
}

func intField(typ, name string, dst *int) settingDescriptor {
	return settingDescriptor{
		Type: typ, Name: name,
		Marshal: func() (string, error) { return strconv.Itoa(*dst), nil },
		Unmarshal: func(raw string) error {
			if raw == "" {
				return nil
			}
			v, err := strconv.Atoi(raw)
			if err != nil {
				return err
			}
			*dst = v
			return nil
		},
	}
}

func int64Field(typ, name string, dst *int64) settingDescriptor {
	return settingDescriptor{
		Type: typ, Name: name,
		Marshal: func() (string, error) { return strconv.FormatInt(*dst, 10), nil },
		Unmarshal: func(raw string) error {
			if raw == "" {
				return nil
			}
			v, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return err
			}
			*dst = v
			return nil
		},
	}
}

func floatField(typ, name string, dst *float64) settingDescriptor {
	return settingDescriptor{
		Type: typ, Name: name,
		Marshal: func() (string, error) { return strconv.FormatFloat(*dst, 'f', -1, 64), nil },
		Unmarshal: func(raw string) error {
			if raw == "" {
				return nil
			}
			v, err := strconv.ParseFloat(raw, 64)
			if err != nil {
				return err
			}
			*dst = v
			return nil
		},
	}
}

func boolField(typ, name string, dst *bool) settingDescriptor {
	return settingDescriptor{
		Type: typ, Name: name,
		Marshal: func() (string, error) {
			if *dst {
				return "1", nil
			}
			return "0", nil
		},
		Unmarshal: func(raw string) error {
			*dst = raw == "1" || raw == "true"
			return nil
		},
	}
}

func jsonField[T any](typ, name string, dst *T) settingDescriptor {
	return settingDescriptor{
		Type: typ, Name: name,
		Marshal: func() (string, error) {
			b, err := json.Marshal(*dst)
			if err != nil {
				return "", err
			}
			return string(b), nil
		},
		Unmarshal: func(raw string) error {
			if raw == "" || raw == "null" {
				return nil
			}
			return json.Unmarshal([]byte(raw), dst)
		},
	}
}

// ---- Defaults ----
//
// applyUISettingsDefaults fills in unset fields on the loaded settings.
// Runs on every Load (record found, record missing, table empty) so the
// panel always boots with sane runtime values — tickers and rate limiters
// panic on zero/negative intervals.
func applyUISettingsDefaults(out, defaults ports.UISettings) ports.UISettings {
	if out.LoginMode == "" {
		out.LoginMode = defaults.LoginMode
	}
	if out.SiteTitle == "" {
		out.SiteTitle = defaults.SiteTitle
	}
	if out.AppTitle == "" {
		out.AppTitle = defaults.AppTitle
		if out.AppTitle == "" {
			out.AppTitle = out.SiteTitle
		}
	}
	if out.EmailDomain == "" {
		out.EmailDomain = defaults.EmailDomain
	}
	if out.SubBaseURL == "" {
		out.SubBaseURL = defaults.SubBaseURL
	}
	if out.CronTrafficPullMinutes <= 0 {
		out.CronTrafficPullMinutes = 5
	}
	if out.CronReconcileMinutes <= 0 {
		out.CronReconcileMinutes = 15
	}
	if out.JWTAccessTTLMinutes <= 0 {
		// 60 min: halves the leak window of an access token vs the original 2h
		// default while still cheap on /refresh frequency (one extra HTTP round-
		// trip per hour per active session — negligible at self-use scale).
		out.JWTAccessTTLMinutes = 60
	}
	if out.JWTRefreshTTLMinutes <= 0 {
		// 1 day (was 7d): an idle session that didn't touch /refresh for 24h
		// must log in again. With sliding refresh still on (every /refresh
		// reissues a fresh refresh token alongside the access token), active
		// users still effectively never log out — only true abandonment hits
		// this ceiling. Tightens the absolute compromised-refresh-token
		// window from a week to a day at no UX cost for daily users.
		out.JWTRefreshTTLMinutes = 60 * 24
	}
	if out.JWTIssuer == "" {
		out.JWTIssuer = "passwall-sub-panel"
	}
	if out.SubPerIPPerMin <= 0 {
		out.SubPerIPPerMin = 60
	}
	if out.LoginPerIPPerMin <= 0 {
		out.LoginPerIPPerMin = 10
	}
	if out.TwoFAEmailResendCooldownSec <= 0 {
		out.TwoFAEmailResendCooldownSec = 60
	}
	if out.CodeResendCooldownSec <= 0 {
		out.CodeResendCooldownSec = 60
	}
	if out.SubPath == "" {
		out.SubPath = "sub"
	}
	// NOTE: SubLogRetentionDays, TrafficHistoryDays and AuthEventRetentionDays
	// are NOT floored here. Their UI hints promise "0 = keep forever" and the
	// admin may freely lower them; a floor can't tell an explicit 0 from an
	// unset field (both are the int zero). Load resolves their default by
	// key-presence instead (see Load); an explicit 0 must survive so the prune's
	// `> 0` / `<= 0` guards skip pruning. 730 (2y) for traffic gives the longest
	// "last 1 year" chart range a full year of buffer; auth defaults to 90.
	if out.MailSentRetentionDays <= 0 {
		out.MailSentRetentionDays = 30
	}
	if out.AuditRetentionDays <= 0 {
		out.AuditRetentionDays = 30
	}
	if out.SyncTaskRetentionDays <= 0 {
		out.SyncTaskRetentionDays = 30
	}
	if out.GeoIPUpdateSource == "" {
		// MaxMind GeoLite2-City is the recommended default: best free global
		// city-level detail. Inert until GeoIPEnabled + GeoIPAutoUpdate +
		// a license key are configured.
		out.GeoIPUpdateSource = "maxmind"
	}
	if out.GeoIPUpdateEdition == "" {
		out.GeoIPUpdateEdition = "GeoLite2-City"
	}
	if out.GeoIPUpdateIntervalHours < 1 {
		// Floor at 1h so a stray 0 (or a careless setting) can't turn the
		// updater into a tight loop against MaxMind / DB-IP. 12h default.
		out.GeoIPUpdateIntervalHours = 12
	}
	if out.CertRenewBeforeDays <= 0 {
		out.CertRenewBeforeDays = 30
	}
	if out.CertRenewCheckIntervalHours < 1 {
		// 12h default; the renewal scan is cheap (a DB read + threshold check).
		out.CertRenewCheckIntervalHours = 12
	}
	// Login protection (v3.7.0). Defaults are inert until CaptchaEnabled /
	// LockoutEnabled are turned on, so existing installs are unaffected.
	if out.CaptchaProvider == "" {
		// Self-hosted image captcha: CN-reachable, zero external calls — the
		// safe default for a proxy panel whose admins are often behind the GFW.
		out.CaptchaProvider = "image"
	}
	if out.CaptchaTrigger == "" {
		// Invisible until suspicious: only demand a captcha once an IP/account
		// has racked up failures (counted over LockoutWindowMinutes).
		out.CaptchaTrigger = "after_failures"
	}
	if out.CaptchaFailThreshold <= 0 {
		out.CaptchaFailThreshold = 3
	}
	if out.LockoutThreshold <= 0 {
		out.LockoutThreshold = 10
	}
	if out.LockoutWindowMinutes <= 0 {
		out.LockoutWindowMinutes = 15
	}
	if out.LockoutDurationMinutes <= 0 {
		out.LockoutDurationMinutes = 15
	}
	if out.LockoutScope == "" {
		// Lock the IP+username pair, not the bare IP: knowing a victim's
		// username can't then be weaponised to lock them out from elsewhere.
		out.LockoutScope = "ip_upn"
	}
	if out.PasswordRecoveryDelivery == "" {
		// A clickable reset link is the smoothest default; admins can switch to
		// OTP codes for environments where link-rewriting/preview bots would
		// otherwise auto-consume a one-time link.
		out.PasswordRecoveryDelivery = "link"
	}
	if out.RegistrationDelivery == "" {
		out.RegistrationDelivery = "link"
	}
	// Unified client registry (v3.3.0). When absent, either migrate the legacy
	// two-table config (sub_client_rules + sub_import_clients) in place — a
	// one-time best-effort fold, see sub_clients_legacy.go — or seed fresh
	// defaults. The legacy fields above stay readable solely for this.
	if out.SubClients == nil {
		if migrated := migrateLegacySubClients(out.SubClientRules, out.SubImportClients); migrated != nil {
			out.SubClients = migrated
		} else {
			out.SubClients = defaultSubClients()
		}
	}
	if out.SubClientFilterMode == "" {
		out.SubClientFilterMode = "blacklist"
	}
	if out.SubBlockAutoDisableCount <= 0 {
		out.SubBlockAutoDisableCount = 3
	}
	if out.SubBlockNotifyMaxPerDay <= 0 {
		out.SubBlockNotifyMaxPerDay = 1
	}
	if out.SubUpdateIntervalHours <= 0 {
		out.SubUpdateIntervalHours = 24
	}
	// An unset or unrecognised value is "auto": the subscription stays what it
	// was before address-family preferences existed (ADR 0045).
	out.SubAddressFamily = domain.NormalizeDefaultAddressFamily(out.SubAddressFamily)
	if out.FooterText == "" {
		out.FooterText = "© Kazuha Hub Passwall"
	}
	if out.ExpireBeforeDays <= 0 {
		out.ExpireBeforeDays = 3
	}
	if out.TrafficRemainPercent <= 0 {
		out.TrafficRemainPercent = 10
	}
	return out
}

// defaultSubClients returns the unified client registry seeded on first run:
// detection families (UA keywords + render format) each owning the import apps
// shown in the portal. Apps don't repeat the render format — it's the
// family's, served by UA. The deep-link / install strings are the audited
// values carried over from the previous import-client defaults. (v3.3.0)
func defaultSubClients() []ports.SubClientFamily {
	return []ports.SubClientFamily{
		{
			Name: "Clash / mihomo", Keywords: []string{"clash", "mihomo", "meta"}, RenderFormat: "mihomo", Enabled: true,
			Apps: []ports.SubClientApp{
				{
					Name:              "Clash Verge Rev",
					Platforms:         []string{"windows", "macos", "linux"},
					ImportURLTemplate: "clash://install-config?url={{ sub_url_encoded }}&name={{ profile_name_encoded }}",
					InstallURL:        "https://github.com/clash-verge-rev/clash-verge-rev/releases",
					Enabled:           true, Sort: 10, RecommendedFor: []string{"windows", "macos", "linux"},
				},
				{
					Name:              "Clash Meta for Android",
					Platforms:         []string{"android"},
					ImportURLTemplate: "clash://install-config?url={{ sub_url_encoded }}&name={{ profile_name_encoded }}&update-interval={{ sub_update_interval_minutes }}",
					InstallURL:        "https://github.com/MetaCubeX/ClashMetaForAndroid/releases",
					Enabled:           true, Sort: 20, RecommendedFor: []string{"android"},
				},
				{
					Name:              "Clash Mi",
					Platforms:         []string{"windows", "macos", "linux", "android", "ios"},
					ImportURLTemplate: "clashmi://install-config?url={{ sub_url_encoded }}&name={{ profile_name_encoded }}",
					InstallURL:        "https://github.com/KaringX/clashmi/releases",
					Enabled:           true, Sort: 25, RecommendedFor: []string{"ios"},
				},
			},
		},
		{
			// "karing" keyword so the Karing app (sing-box engine) is detected
			// as sing-box rather than falling through to "other".
			Name: "sing-box", Keywords: []string{"sing-box", "karing"}, RenderFormat: "sing-box", Enabled: true,
			Apps: []ports.SubClientApp{
				{
					Name:              "sing-box",
					Platforms:         []string{"ios", "macos", "android"},
					ImportURLTemplate: "sing-box://import-remote-profile?url={{ sub_url_encoded }}#{{ profile_name_encoded }}",
					InstallURL:        "https://sing-box.sagernet.org/clients/",
					Enabled:           true, Sort: 40,
				},
				{
					Name:              "Karing",
					Platforms:         []string{"windows", "macos", "linux", "android", "ios"},
					ImportURLTemplate: "karing://install-config?url={{ sub_url_encoded }}&name={{ profile_name_encoded }}",
					InstallURL:        "https://github.com/KaringX/karing/releases",
					Enabled:           true, Sort: 65,
				},
			},
		},
		// NOTE: Surge / Loon / Surfboard are intentionally NOT seeded. They only
		// consume Surge's proprietary .conf, which the panel doesn't emit, so
		// they can't use our subscription at all (verified against official
		// docs). An unmatched UA falls back to mihomo in Detect and is never
		// blocked, so leaving them out costs those clients nothing.
		{
			Name: "Shadowrocket", Keywords: []string{"shadowrocket"}, RenderFormat: "uri-list", Enabled: true,
			Apps: []ports.SubClientApp{
				{
					Name:              "Shadowrocket",
					Platforms:         []string{"ios"},
					ImportURLTemplate: "shadowrocket://add/sub://{{ sub_url_b64_url_safe }}?remark={{ profile_name_encoded }}",
					InstallURL:        "https://apps.apple.com/app/shadowrocket/id932747118",
					Enabled:           true, Sort: 60,
				},
			},
		},
		// Quantumult X accepts Clash YAML in its [server_remote] block, so
		// mihomo imports cleanly (rules/policies dropped). No bundled importer.
		// Its UA is "Quantumult%20X/..." (the space is %20), so the keyword has
		// to be the bare "quantumult" — "quantumult x" / "quantumultx" never
		// match the encoded UA (verified against subconverter's UA table).
		{Name: "Quantumult X", Keywords: []string{"quantumult"}, RenderFormat: "mihomo", Enabled: true},
		{
			// V2rayNG before V2RayN: the more specific "v2rayng" must win
			// substring matching, else "v2rayn" would eat it.
			Name: "V2rayNG", Keywords: []string{"v2rayng"}, RenderFormat: "uri-list", Enabled: true,
			Apps: []ports.SubClientApp{
				{
					Name:              "V2rayNG",
					Platforms:         []string{"android"},
					ImportURLTemplate: "v2rayng://install-sub?url={{ sub_url_encoded }}#{{ profile_name_encoded }}",
					InstallURL:        "https://github.com/2dust/v2rayNG/releases",
					Enabled:           true, Sort: 55,
				},
			},
		},
		{
			Name: "V2RayN", Keywords: []string{"v2rayn", "v2ray"}, RenderFormat: "uri-list", Enabled: true,
			Apps: []ports.SubClientApp{
				{
					Name:              "V2rayN",
					Platforms:         []string{"windows"},
					ImportURLTemplate: "{{ sub_url }}?remarks={{ profile_name_encoded }}",
					InstallURL:        "https://github.com/2dust/v2rayN/releases",
					Enabled:           true, Sort: 50,
				},
			},
		},
		{Name: "Passwall (OpenWrt)", Keywords: []string{"passwall"}, RenderFormat: "uri-list", Enabled: true},
		{
			Name: "Stash", Keywords: []string{"stash"}, RenderFormat: "mihomo", Enabled: true,
			Apps: []ports.SubClientApp{
				{
					Name:              "Stash",
					Platforms:         []string{"ios"},
					ImportURLTemplate: "stash://install-config?url={{ sub_url_encoded }}",
					InstallURL:        "https://apps.apple.com/app/stash-rule-based-proxy/id1596063349",
					Enabled:           true, Sort: 30,
				},
			},
		},
	}
}
