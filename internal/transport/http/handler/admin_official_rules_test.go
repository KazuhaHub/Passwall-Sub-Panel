package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/seed"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/officialrules"
	"github.com/gin-gonic/gin"
)

type fakeOfficialRules struct {
	status  officialrules.Status
	result  officialrules.UpdateResult
	err     error
	checks  []bool // passive?
	updates []bool // dry run?
}

func (f *fakeOfficialRules) Status() officialrules.Status { return f.status }
func (f *fakeOfficialRules) Check(_ context.Context, passive bool) (officialrules.Status, error) {
	f.checks = append(f.checks, passive)
	return f.status, f.err
}
func (f *fakeOfficialRules) Update(_ context.Context, dryRun bool) (officialrules.UpdateResult, error) {
	f.updates = append(f.updates, dryRun)
	return f.result, f.err
}

func officialRulesRouter(f *fakeOfficialRules) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := NewAdminOfficialRulesHandler(f)
	r := gin.New()
	r.GET("/status", h.Status)
	r.POST("/check", h.Check)
	r.GET("/preview", h.Preview)
	r.POST("/update", h.Update)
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
		"installed":        map[string]any{"official": true, "serial": float64(6)},
		"embedded_serial":  float64(6),
		"latest":           map[string]any{"serial": float64(9), "released_at": "2027-01-01T00:00:00Z", "rules": float64(8500)},
		"checked_at":       "2027-01-02T03:04:05Z",
		"update_available": true,
		"last_error":       "",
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
