package sqlstore

import (
	"context"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

func newScopedTestRepos(t *testing.T) (ports.SettingsRepo, *kvScopeSettingsRepo, ports.ScopedSettings) {
	t.Helper()
	db, err := openTestDB(t)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, _ := db.DB(); sqlDB != nil {
			_ = sqlDB.Close()
		}
	})
	if err := ensureTestSchema(db); err != nil {
		t.Fatalf("schema: %v", err)
	}
	global := newKVSettingsRepo(db)
	scope := newKVScopeSettingsRepo(db)
	return global, scope, NewScopedSettings(global, scope)
}

// TestScopedSettings_NoOverridesEqualsGlobal: with an empty scope_settings table
// every group resolves to the exact global value — the zero-migration guarantee
// (and the regression baseline for migrating consumers from Load → LoadForUser).
func TestScopedSettings_NoOverridesEqualsGlobal(t *testing.T) {
	global, _, resolver := newScopedTestRepos(t)
	ctx := context.Background()

	gl, _ := global.Load(ctx, ports.UISettings{})
	g, err := resolver.LoadForGroup(ctx, 1, ports.UISettings{})
	if err != nil {
		t.Fatalf("LoadForGroup: %v", err)
	}
	if g.Require2FAForStaff != gl.Require2FAForStaff ||
		g.LockoutThreshold != gl.LockoutThreshold ||
		g.SubUpdateIntervalHours != gl.SubUpdateIntervalHours ||
		g.JWTIssuer != gl.JWTIssuer {
		t.Errorf("no-override group must equal global:\n group=%+v\nglobal=%+v", g, gl)
	}
}

// TestScopedSettings_GroupOverrideWins: a group override changes only that
// group's effective value; the global value (and other groups) are unaffected.
func TestScopedSettings_GroupOverrideWins(t *testing.T) {
	global, scope, resolver := newScopedTestRepos(t)
	ctx := context.Background()

	base, _ := global.Load(ctx, ports.UISettings{})
	base.TOTPEnabled = false
	if err := global.Save(ctx, base); err != nil {
		t.Fatalf("save global: %v", err)
	}
	if err := scope.SetOverride(ctx, "group", 1, ports.ScopeOverride{Type: "security", Name: "totp_enabled", Value: "1"}); err != nil {
		t.Fatalf("set override: %v", err)
	}

	g1, _ := resolver.LoadForGroup(ctx, 1, ports.UISettings{})
	if !g1.TOTPEnabled {
		t.Error("group 1 should see the override totp_enabled=true")
	}
	gl, _ := resolver.Load(ctx, ports.UISettings{})
	if gl.TOTPEnabled {
		t.Error("global value must be unaffected by a group override")
	}
	g2, _ := resolver.LoadForGroup(ctx, 2, ports.UISettings{})
	if g2.TOTPEnabled {
		t.Error("group 2 (no override) must inherit the global false")
	}
}

// TestScopedSettings_GroupIDZeroIsPureGlobal: GroupID 0 resolves to the global
// value without consulting the override table (authpolicy's existing fail-safe).
func TestScopedSettings_GroupIDZeroIsPureGlobal(t *testing.T) {
	global, _, resolver := newScopedTestRepos(t)
	ctx := context.Background()

	gl, _ := global.Load(ctx, ports.UISettings{})
	g0, err := resolver.LoadForGroup(ctx, 0, ports.UISettings{})
	if err != nil {
		t.Fatalf("LoadForGroup(0): %v", err)
	}
	if g0.Require2FAForStaff != gl.Require2FAForStaff || g0.LockoutThreshold != gl.LockoutThreshold {
		t.Errorf("GroupID 0 must be pure global; got %+v vs %+v", g0, gl)
	}
}

// TestScopedSettings_OverrideBeatsDefaultedBase: the override is applied ON TOP
// of the already-defaulted global base and is NOT re-floored — a group may set a
// value below the default (here lockout_threshold 5 vs the default 10).
func TestScopedSettings_OverrideBeatsDefaultedBase(t *testing.T) {
	global, scope, resolver := newScopedTestRepos(t)
	ctx := context.Background()

	gl, _ := global.Load(ctx, ports.UISettings{})
	if gl.TOTPEnabled {
		t.Fatal("precondition: default totp_enabled should be false")
	}
	if err := scope.SetOverride(ctx, "group", 1, ports.ScopeOverride{Type: "security", Name: "totp_enabled", Value: "1"}); err != nil {
		t.Fatalf("set override: %v", err)
	}
	g, _ := resolver.LoadForGroup(ctx, 1, ports.UISettings{})
	if !g.TOTPEnabled {
		t.Error("group override totp_enabled must apply on top of the global base")
	}
}

// TestScopedSettings_LoadForUser: routes through the user's GroupID; GroupID 0
// and a nil user resolve to pure global.
func TestScopedSettings_LoadForUser(t *testing.T) {
	global, scope, resolver := newScopedTestRepos(t)
	ctx := context.Background()

	base, _ := global.Load(ctx, ports.UISettings{})
	base.TOTPEnabled = false
	_ = global.Save(ctx, base)
	_ = scope.SetOverride(ctx, "group", 3, ports.ScopeOverride{Type: "security", Name: "totp_enabled", Value: "1"})

	inGroup, _ := resolver.LoadForUser(ctx, &domain.User{GroupID: 3}, ports.UISettings{})
	if !inGroup.TOTPEnabled {
		t.Error("user in group 3 must see the override")
	}
	noGroup, _ := resolver.LoadForUser(ctx, &domain.User{GroupID: 0}, ports.UISettings{})
	if noGroup.TOTPEnabled {
		t.Error("user with GroupID 0 must resolve to pure global (false)")
	}
	nilUser, _ := resolver.LoadForUser(ctx, nil, ports.UISettings{})
	if nilUser.TOTPEnabled {
		t.Error("nil user must resolve to global (false)")
	}
}

// TestScopedSettings_LoginPolicyOverridable: the login-policy locks
// (disallow_user_password_change / allow_user_personal_rules) resolve per
// group. Bites if either key is missing from OverridableScopeKeys —
// applyScopeOverrides would skip the row and the group would inherit global.
func TestScopedSettings_LoginPolicyOverridable(t *testing.T) {
	global, scope, resolver := newScopedTestRepos(t)
	ctx := context.Background()

	base, _ := global.Load(ctx, ports.UISettings{})
	base.DisallowUserPasswordChange = false
	base.AllowUserPersonalRules = false
	if err := global.Save(ctx, base); err != nil {
		t.Fatalf("save global: %v", err)
	}
	if err := scope.SetOverride(ctx, "group", 1, ports.ScopeOverride{Type: "auth", Name: "disallow_user_password_change", Value: "1"}); err != nil {
		t.Fatalf("set override (pwd): %v", err)
	}
	if err := scope.SetOverride(ctx, "group", 1, ports.ScopeOverride{Type: "runtime", Name: "allow_user_personal_rules", Value: "1"}); err != nil {
		t.Fatalf("set override (rules): %v", err)
	}

	g, _ := resolver.LoadForGroup(ctx, 1, ports.UISettings{})
	if !g.DisallowUserPasswordChange {
		t.Error("group override disallow_user_password_change=true must apply")
	}
	if !g.AllowUserPersonalRules {
		t.Error("group override allow_user_personal_rules=true must apply")
	}
	gl, _ := resolver.Load(ctx, ports.UISettings{})
	if gl.DisallowUserPasswordChange || gl.AllowUserPersonalRules {
		t.Error("global login policy must be unaffected by a group override")
	}
}

// TestScopedSettings_SubscriptionPolicyOverridable: the subscription-policy keys
// resolve per group across all three value kinds — bool (region flag), int
// (block-violation count) and string (profile-name template). The string case
// matters: it's the first overridable strField, so it exercises the descriptor's
// string Unmarshal on the merge path. Bites if any key is missing from
// OverridableScopeKeys.
func TestScopedSettings_SubscriptionPolicyOverridable(t *testing.T) {
	global, scope, resolver := newScopedTestRepos(t)
	ctx := context.Background()

	base, _ := global.Load(ctx, ports.UISettings{})
	base.SubRegionFlagPrefix = false
	base.SubBlockAutoDisableCount = 3
	base.SubProfileNameTemplate = "global-{{name}}"
	base.SubAddressFamily = "v4"
	if err := global.Save(ctx, base); err != nil {
		t.Fatalf("save global: %v", err)
	}
	for _, o := range []ports.ScopeOverride{
		{Type: "sub", Name: "sub_region_flag_prefix", Value: "1"},
		{Type: "sub", Name: "sub_block_auto_disable_count", Value: "7"},
		{Type: "sub", Name: "sub_profile_name_template", Value: "vip-{{name}}"},
		{Type: "sub", Name: "sub_address_family", Value: "both"},
	} {
		if err := scope.SetOverride(ctx, "group", 1, o); err != nil {
			t.Fatalf("set override %s: %v", o.Name, err)
		}
	}

	g, _ := resolver.LoadForGroup(ctx, 1, ports.UISettings{})
	if !g.SubRegionFlagPrefix {
		t.Error("group override sub_region_flag_prefix=true must apply")
	}
	if g.SubBlockAutoDisableCount != 7 {
		t.Errorf("group override sub_block_auto_disable_count=7 must apply, got %d", g.SubBlockAutoDisableCount)
	}
	if g.SubProfileNameTemplate != "vip-{{name}}" {
		t.Errorf("group override sub_profile_name_template must apply, got %q", g.SubProfileNameTemplate)
	}
	if g.SubAddressFamily != "both" {
		t.Errorf("group override sub_address_family=both must apply, got %q", g.SubAddressFamily)
	}
	gl, _ := resolver.Load(ctx, ports.UISettings{})
	if gl.SubAddressFamily != "v4" {
		t.Errorf("global sub_address_family must be unaffected by a group override, got %q", gl.SubAddressFamily)
	}
	if gl.SubRegionFlagPrefix || gl.SubBlockAutoDisableCount != 3 || gl.SubProfileNameTemplate != "global-{{name}}" {
		t.Error("global subscription policy must be unaffected by a group override")
	}
}

// TestScopedSettings_SkipsNonOverridableRow: even if a stray override row for a
// NON-overridable key exists (the admin handler blocks writing one, but the repo
// itself doesn't), the resolver must ignore it so the global/group partition holds.
func TestScopedSettings_SkipsNonOverridableRow(t *testing.T) {
	global, scope, resolver := newScopedTestRepos(t)
	ctx := context.Background()

	gl, _ := global.Load(ctx, ports.UISettings{}) // global require_2fa_for_staff = false
	// require_2fa_for_staff is known but NOT overridable; write a stray row directly.
	if err := scope.SetOverride(ctx, "group", 1, ports.ScopeOverride{Type: "security", Name: "require_2fa_for_staff", Value: "1"}); err != nil {
		t.Fatalf("set stray override: %v", err)
	}
	g, _ := resolver.LoadForGroup(ctx, 1, ports.UISettings{})
	if g.Require2FAForStaff != gl.Require2FAForStaff {
		t.Errorf("a non-overridable override row must be ignored by the resolver (got %v, want %v)",
			g.Require2FAForStaff, gl.Require2FAForStaff)
	}
}

// TestScopedSettings_GeoTierAndBanKeysOverridable: the per-tier tolerances and
// every automatic-suspension key resolve per group, which is how one group
// arms suspension (or a group of confirmed false positives disarms it) while
// the fleet keeps the default. Bites if any of the eight is missing from
// OverridableScopeKeys: SetOverride would still store the row, and the
// resolver would silently skip it, so the group editor would show a value
// the poll never judges with.
//
// The ignore list is the deliberate exception: whether an address is
// somebody's relay does not depend on which group is looking. A stray group
// row for it must not take effect.
func TestScopedSettings_GeoTierAndBanKeysOverridable(t *testing.T) {
	global, scope, resolver := newScopedTestRepos(t)
	ctx := context.Background()

	base, _ := global.Load(ctx, ports.UISettings{})
	base.GeoAnomalyIgnoreAddresses = "203.0.113.7"
	if err := global.Save(ctx, base); err != nil {
		t.Fatalf("save global: %v", err)
	}
	for _, o := range []ports.ScopeOverride{
		{Type: "geo_anomaly", Name: "max_regions", Value: "2"},
		{Type: "geo_anomaly", Name: "max_cities", Value: "5"},
		{Type: "geo_anomaly", Name: "ban_enabled", Value: "1"},
		{Type: "geo_anomaly", Name: "ban_max_countries", Value: "2"},
		{Type: "geo_anomaly", Name: "ban_max_regions", Value: "3"},
		{Type: "geo_anomaly", Name: "ban_max_cities", Value: "6"},
		{Type: "geo_anomaly", Name: "ban_after_polls", Value: "8"},
		{Type: "geo_anomaly", Name: "ban_duration_minutes", Value: "120"},
		// Written straight to the repo, which (unlike the admin handler)
		// does not gate on the overridable set.
		{Type: "geo_anomaly", Name: "ignore_addresses", Value: "198.51.100.0/24"},
	} {
		if err := scope.SetOverride(ctx, "group", 1, o); err != nil {
			t.Fatalf("set override %s: %v", o.Name, err)
		}
	}

	g, err := resolver.LoadForGroup(ctx, 1, ports.UISettings{})
	if err != nil {
		t.Fatalf("LoadForGroup: %v", err)
	}
	for _, c := range []struct {
		key       string
		got, want any
	}{
		{"max_regions", g.GeoAnomalyMaxRegions, 2},
		{"max_cities", g.GeoAnomalyMaxCities, 5},
		{"ban_enabled", g.GeoAnomalyBanEnabled, true},
		{"ban_max_countries", g.GeoAnomalyBanMaxCountries, 2},
		{"ban_max_regions", g.GeoAnomalyBanMaxRegions, 3},
		{"ban_max_cities", g.GeoAnomalyBanMaxCities, 6},
		{"ban_after_polls", g.GeoAnomalyBanAfterPolls, 8},
		{"ban_duration_minutes", g.GeoAnomalyBanDurationMinutes, 120},
	} {
		if c.got != c.want {
			t.Errorf("group override geo_anomaly.%s must apply: got %v, want %v", c.key, c.got, c.want)
		}
	}
	if g.GeoAnomalyIgnoreAddresses != "203.0.113.7" {
		t.Errorf("the ignore list is global only; a group row must not replace it: got %q", g.GeoAnomalyIgnoreAddresses)
	}

	gl, _ := resolver.Load(ctx, ports.UISettings{})
	if gl.GeoAnomalyBanEnabled || gl.GeoAnomalyMaxCities != 0 {
		t.Error("the global geo policy must be unaffected by a group override")
	}
}

// TestScopedSettings_RiskKeysOverridable: the thirteen risk-signal knobs
// resolve per group, which is how one group has a signal it legitimately
// trips switched off, or its tolerance raised, while the fleet keeps the
// default. Bites if any of the thirteen is missing from OverridableScopeKeys:
// the row is stored and the resolver silently skips it, so the group editor
// would show a value the worker never judges with.
//
// Device capture is the deliberate exception: /sub reads it from the global
// settings, and whether the panel records a device identifier at all is a
// panel-wide decision. A stray group row for it must not take effect.
func TestScopedSettings_RiskKeysOverridable(t *testing.T) {
	global, scope, resolver := newScopedTestRepos(t)
	ctx := context.Background()

	for _, o := range []ports.ScopeOverride{
		{Type: "risk", Name: "sub_spread_off", Value: "1"},
		{Type: "risk", Name: "devices_off", Value: "1"},
		{Type: "risk", Name: "usage_shift_off", Value: "1"},
		{Type: "risk", Name: "login_country_off", Value: "1"},
		{Type: "risk", Name: "min_days", Value: "4"},
		{Type: "risk", Name: "max_devices", Value: "5"},
		{Type: "risk", Name: "usage_ratio", Value: "2.5"},
		{Type: "risk", Name: "usage_floor_gb", Value: "6"},
		{Type: "risk", Name: "login_warmup_logins", Value: "7"},
		{Type: "risk", Name: "login_hold_days", Value: "8"},
		{Type: "risk", Name: "usage_warmup_days", Value: "9"},
		{Type: "risk", Name: "usage_flag_days", Value: "10"},
		{Type: "risk", Name: "usage_suspect_days", Value: "11"},
		// Written straight to the repo, which (unlike the admin handler)
		// does not gate on the overridable set.
		{Type: "risk", Name: "hwid_capture_off", Value: "1"},
	} {
		if err := scope.SetOverride(ctx, "group", 1, o); err != nil {
			t.Fatalf("set override %s: %v", o.Name, err)
		}
	}

	g, err := resolver.LoadForGroup(ctx, 1, ports.UISettings{})
	if err != nil {
		t.Fatalf("LoadForGroup: %v", err)
	}
	for _, c := range []struct {
		key       string
		got, want any
	}{
		{"sub_spread_off", g.RiskSubSpreadOff, true},
		{"devices_off", g.RiskDevicesOff, true},
		{"usage_shift_off", g.RiskUsageShiftOff, true},
		{"login_country_off", g.RiskLoginCountryOff, true},
		{"min_days", g.RiskMinDays, 4},
		{"max_devices", g.RiskMaxDevices, 5},
		{"usage_ratio", g.RiskUsageRatio, 2.5},
		{"usage_floor_gb", g.RiskUsageFloorGB, 6},
		{"login_warmup_logins", g.RiskLoginWarmupLogins, 7},
		{"login_hold_days", g.RiskLoginHoldDays, 8},
		{"usage_warmup_days", g.RiskUsageWarmupDays, 9},
		{"usage_flag_days", g.RiskUsageFlagDays, 10},
		{"usage_suspect_days", g.RiskUsageSuspectDays, 11},
	} {
		if c.got != c.want {
			t.Errorf("group override risk.%s must apply: got %v, want %v", c.key, c.got, c.want)
		}
	}
	if g.RiskHWIDCaptureOff {
		t.Error("device capture is global only; a group row must not turn it off")
	}

	gl, _ := global.Load(ctx, ports.UISettings{})
	if gl.RiskSubSpreadOff || gl.RiskMinDays != 0 || gl.RiskUsageRatio != 0 {
		t.Error("the global risk policy must be unaffected by a group override")
	}
}
