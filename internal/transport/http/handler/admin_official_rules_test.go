package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
	"github.com/KazuhaHub/passwall-sub-panel/internal/seed"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/officialrules"
	"github.com/gin-gonic/gin"
)

type fakeOfficialRules struct {
	status   officialrules.Status
	result   officialrules.UpdateResult
	err      error
	checks   []bool // passive?
	updates  []bool // dry run?
	replaces []bool // dry run?
	expects  []string
	// onStatus runs inside Status.
	onStatus func()
}

func (f *fakeOfficialRules) Status() officialrules.Status {
	if f.onStatus != nil {
		f.onStatus()
	}
	return f.status
}
func (f *fakeOfficialRules) Check(_ context.Context, passive bool) (officialrules.Status, error) {
	f.checks = append(f.checks, passive)
	return f.status, f.err
}
func (f *fakeOfficialRules) Update(_ context.Context, dryRun bool) (officialrules.UpdateResult, error) {
	f.updates = append(f.updates, dryRun)
	return f.result, f.err
}

func (f *fakeOfficialRules) Replace(_ context.Context, dryRun bool, expect string) (officialrules.UpdateResult, error) {
	f.replaces, f.expects = append(f.replaces, dryRun), append(f.expects, expect)
	return f.result, f.err
}

func officialRulesRouter(f *fakeOfficialRules) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := NewAdminOfficialRulesHandler(f, officialRulesSettings)
	r := gin.New()
	r.PUT("/mode", h.SetMode)
	r.GET("/status", h.Status)
	r.POST("/check", h.Check)
	r.GET("/preview", h.Preview)
	r.POST("/update", h.Update)
	r.GET("/replace-preview", h.ReplacePreview)
	r.POST("/replace", h.Replace)
	return r
}

func callOfficialRules(t *testing.T, r *gin.Engine, method, path string) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
	}
	return w.Code, out
}

func TestOfficialRulesStatusShape(t *testing.T) {
	at := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	f := &fakeOfficialRules{status: officialrules.Status{
		Installed:      seed.InstalledOfficialRules{Official: true, Serial: 6},
		EmbeddedSerial: 6,
		Latest:         &officialrules.Release{Serial: 9, ReleasedAt: "2027-01-01T00:00:00Z", Rules: 8500, SHA256: "ab", File: "archive/x", Size: 1},
		CheckedAt:      &at, UpdateAvailable: true,
	}}
	r := officialRulesRouter(f)

	code, out := callOfficialRules(t, r, http.MethodGet, "/status")
	if code != http.StatusOK || len(f.checks) != 0 {
		t.Fatalf("status = %d, checks %v", code, f.checks)
	}
	want := map[string]any{
		"installed":        map[string]any{"official": true, "serial": float64(6), "own_rules": float64(0)},
		"embedded_serial":  float64(6),
		"latest":           map[string]any{"serial": float64(9), "released_at": "2027-01-01T00:00:00Z", "rules": float64(8500)},
		"checked_at":       "2027-01-02T03:04:05Z",
		"update_available": true,
		"last_error":       "",
		"mode":             "manual",
		"auto_skipped":     nil,
	}
	got, _ := json.Marshal(out)
	exp, _ := json.Marshal(want)
	if string(got) != string(exp) {
		t.Fatalf("status body\n got %s\nwant %s", got, exp)
	}

	// Opening the page may check, but only passively, and a failed passive
	// check is still an answer: the page shows what is installed.
	f.err = errors.New("fetch: timeout")
	f.status.LastError = "fetch: timeout"
	code, out = callOfficialRules(t, r, http.MethodGet, "/status?check=1")
	if code != http.StatusOK || len(f.checks) != 1 || !f.checks[0] || out["last_error"] != "fetch: timeout" {
		t.Fatalf("passive = %d %v, checks %v", code, out, f.checks)
	}
	// An asked-for check that fails says so.
	code, out = callOfficialRules(t, r, http.MethodPost, "/check")
	if code != http.StatusBadGateway || f.checks[1] || out["error"] == "" || out["status"] == nil {
		t.Fatalf("check = %d %v", code, out)
	}
}

func TestOfficialRulesPreviewAndUpdate(t *testing.T) {
	f := &fakeOfficialRules{result: officialrules.UpdateResult{OfficialRulesResult: seed.OfficialRulesResult{
		Outcome: seed.OfficialRulesUpdate, From: 6, To: 9, AddedRules: 12, RemovedRules: 3, AddedGroups: []string{"G"},
	}}}
	r := officialRulesRouter(f)
	code, out := callOfficialRules(t, r, http.MethodGet, "/preview")
	if code != http.StatusOK || len(f.updates) != 1 || !f.updates[0] {
		t.Fatalf("preview = %d, updates %v", code, f.updates)
	}
	if out["outcome"] != "update" || out["written"] != false || out["from"] != float64(6) || out["to"] != float64(9) ||
		out["added_rules"] != float64(12) || out["removed_rules"] != float64(3) || len(out["added_groups"].([]any)) != 1 ||
		len(out["removed_groups"].([]any)) != 0 || out["status"] == nil {
		t.Fatalf("preview body = %v", out)
	}
	f.result.Written = true
	code, out = callOfficialRules(t, r, http.MethodPost, "/update")
	if code != http.StatusOK || len(f.updates) != 2 || f.updates[1] || out["written"] != true {
		t.Fatalf("update = %d %v, updates %v", code, out, f.updates)
	}
	f.err = errors.New("release 9 hashes to x")
	if code, out = callOfficialRules(t, r, http.MethodPost, "/update"); code != http.StatusBadGateway || out["error"] != "release 9 hashes to x" {
		t.Fatalf("failed update = %d %v", code, out)
	}
}

// officialRulesSettings is the settings record the handler reads the mode
// from and writes it to.
var officialRulesSettings = &officialRulesSettingsRepo{}

type officialRulesSettingsRepo struct {
	saved ports.UISettings
	saves int
}

func (r *officialRulesSettingsRepo) Load(_ context.Context, defaults ports.UISettings) (ports.UISettings, error) {
	out := defaults
	out.RuleSetUpdateMode = r.saved.RuleSetUpdateMode
	out.SiteTitle = "kept"
	return out, nil
}

func (r *officialRulesSettingsRepo) Save(_ context.Context, s ports.UISettings) error {
	r.saved, r.saves = s, r.saves+1
	return nil
}

func TestOfficialRulesModeIsStoredAndShown(t *testing.T) {
	*officialRulesSettings = officialRulesSettingsRepo{}
	f := &fakeOfficialRules{status: officialrules.Status{AutoSkipped: &officialrules.Skipped{Serial: 9, Reason: "it keeps members"}}}
	r := officialRulesRouter(f)
	put := func(body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/mode", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	code, out := put(`{"mode":"auto"}`)
	if code != http.StatusOK || out["mode"] != "auto" || officialRulesSettings.saved.RuleSetUpdateMode != "auto" {
		t.Fatalf("set auto = %d %v, saved %q", code, out, officialRulesSettings.saved.RuleSetUpdateMode)
	}
	// The save writes the whole record: nothing else of it may be lost.
	if officialRulesSettings.saved.SiteTitle != "kept" {
		t.Fatal("setting the mode dropped other settings")
	}
	if _, out = callOfficialRules(t, r, http.MethodGet, "/status"); out["mode"] != "auto" {
		t.Fatalf("status = %v", out)
	}
	if skipped, _ := out["auto_skipped"].(map[string]any); skipped["serial"] != float64(9) || skipped["reason"] != "it keeps members" {
		t.Fatalf("auto_skipped = %v", out["auto_skipped"])
	}
	if code, _ = put(`{"mode":"sometimes"}`); code != http.StatusBadRequest || officialRulesSettings.saves != 1 {
		t.Fatalf("an unknown mode = %d after %d saves", code, officialRulesSettings.saves)
	}
	if code, out = put(`{"mode":"manual"}`); code != http.StatusOK || out["mode"] != "manual" || officialRulesSettings.saved.RuleSetUpdateMode != "manual" {
		t.Fatalf("set manual = %d %v", code, out)
	}
}

// The system settings page writes the whole record and does not show this
// key: a save there must not turn automatic updates off.
func TestSettingsPut_PreservesTheRuleSetUpdateMode(t *testing.T) {
	stored := storedEverywhere()
	stored.RuleSetUpdateMode = "auto"
	repo := &policySettingsRepo{settings: stored}
	body := sentDestOtherThan(stored.AccessControlSettings())
	body["login_mode"] = "local_only"
	body["site_title"] = "after"
	payload, _ := json.Marshal(body)
	rec := requestRiskPolicy(destSettingsRouter(repo), http.MethodPut, "/api/admin/settings/ui", string(payload))
	if rec.Code != http.StatusOK {
		t.Fatalf("settings PUT = %d: %s", rec.Code, rec.Body.String())
	}
	if got, _, _ := repo.snapshot(); got.SiteTitle != "after" || got.RuleSetUpdateMode != "auto" {
		t.Fatalf("site_title %q, ruleset_update_mode %q", got.SiteTitle, got.RuleSetUpdateMode)
	}
}

func TestSettingsDTOCarriesNoRuleSetField(t *testing.T) {
	if got := jsonTagsWithPrefix(reflect.TypeOf(settingsDTO{}), "ruleset_"); len(got) != 0 {
		t.Errorf("the system settings DTO carries %v: they belong to /rules/official/mode", got)
	}
}

// The settings lock is shared with every other settings save. The status in
// the answer may wait for the rules service; the lock must not wait with it.
func TestSetModeAnswersOutsideTheSettingsLock(t *testing.T) {
	*officialRulesSettings = officialRulesSettingsRepo{}
	f := &fakeOfficialRules{}
	f.onStatus = func() {
		if !uiSettingsWriteMu.TryLock() {
			t.Error("the settings lock is held while the status is read")
			return
		}
		uiSettingsWriteMu.Unlock()
	}
	r := officialRulesRouter(f)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/mode", bytes.NewBufferString(`{"mode":"auto"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("set mode = %d", w.Code)
	}
}

func TestOfficialRulesReplaceIsPreviewedThenDone(t *testing.T) {
	f := &fakeOfficialRules{result: officialrules.UpdateResult{OfficialRulesResult: seed.OfficialRulesResult{
		Outcome: seed.OfficialRulesUpdate, To: 6, RemovedRules: 1, ReplacesEdited: true, KeptRules: 2,
		KeptRuleLines: []string{"- DOMAIN,mine.example,DIRECT", "- DOMAIN,other.example,DIRECT"}, RemovedRuleLines: []string{"- MATCH,DIRECT"}, InstalledSHA256: "abc",
	}}}
	r := officialRulesRouter(f)
	code, out := callOfficialRules(t, r, http.MethodGet, "/replace-preview")
	lines, _ := out["kept_rule_lines"].([]any)
	if gone, _ := out["removed_rule_lines"].([]any); out["kept_rules"] != float64(2) || len(gone) != 1 || gone[0] != "- MATCH,DIRECT" {
		t.Fatalf("preview = %v", out)
	}
	if code != http.StatusOK || out["replaces_edited"] != true || out["installed_sha256"] != "abc" || len(lines) != 2 || lines[0] != "- DOMAIN,mine.example,DIRECT" {
		t.Fatalf("preview = %d %v", code, out)
	}
	// The write names the file that was previewed; without it nothing is written.
	if code, _ = callOfficialRules(t, r, http.MethodPost, "/replace"); code != http.StatusBadRequest {
		t.Fatalf("replace without the previewed file = %d", code)
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/replace", bytes.NewBufferString(`{"expect":"abc"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("replace = %d", w.Code)
	}
	if len(f.replaces) != 2 || !f.replaces[0] || f.replaces[1] || f.expects[1] != "abc" || len(f.updates) != 0 {
		t.Fatalf("replaces %v %v, updates %v", f.replaces, f.expects, f.updates)
	}
	f.err = officialrules.ErrBusy
	if code, _ = callOfficialRules(t, r, http.MethodGet, "/replace-preview"); code != http.StatusConflict {
		t.Fatalf("busy = %d", code)
	}
	f.err = nil
	// An ordinary update answers with the same shape: an empty list, not null.
	if _, out = callOfficialRules(t, officialRulesRouter(&fakeOfficialRules{}), http.MethodGet, "/preview"); out["kept_rule_lines"] == nil || out["replaces_edited"] != false {
		t.Fatalf("update preview = %v", out)
	}
}
