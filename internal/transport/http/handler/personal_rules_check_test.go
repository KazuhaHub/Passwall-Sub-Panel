package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/jwtutil"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/rulematch"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/render"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/user"
	"github.com/KazuhaHub/passwall-sub-panel/internal/transport/http/middleware"
)

// fakePreviewer answers the three previewer calls from fields, and records
// what it was asked to check.
type fakePreviewer struct {
	issues         []render.PersonalRuleIssue
	err            error
	allow          bool
	retry          time.Duration
	checked        []string
	allowed        int
	explainedFor   *domain.User
	explainedDraft *string
	explainedProbe rulematch.ProbeInput
	explained      int
	degraded       *render.PersonalDegradation
}

func (f *fakePreviewer) PersonalRulesContext(context.Context, *domain.User) (*render.PersonalRulesContext, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &render.PersonalRulesContext{Groups: []string{"G1"}, Builtins: []string{"DIRECT"}, Lines: []string{"L1"}, Placement: render.PlacementBeforeCommon, Degraded: f.degraded}, nil
}

func (f *fakePreviewer) CheckPersonalRules(_ context.Context, _ *domain.User, draft string) ([]render.PersonalRuleIssue, error) {
	f.checked = append(f.checked, draft)
	return f.issues, f.err
}

func (f *fakePreviewer) ExplainOwnRoute(_ context.Context, u *domain.User, draft *string, probe rulematch.ProbeInput) (*render.UserExplainResponse, error) {
	f.explained++
	f.explainedFor, f.explainedDraft, f.explainedProbe = u, draft, probe
	if f.err != nil {
		return nil, f.err
	}
	return &render.UserExplainResponse{ClientType: "mihomo", PersonalRules: "included", DefaultOutbound: "DIRECT"}, nil
}

func (f *fakePreviewer) AllowPreview(int64) (time.Duration, bool) {
	f.allowed++
	return f.retry, f.allow
}

var badRule = []render.PersonalRuleIssue{{Client: "mihomo", Line: 2, Code: "not_string", Message: "subscription rule must be a string"}}

func meRulesRouter(repo *oneUserRepo, p rulesPreviewer, on bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := NewUserMeHandler(user.New(repo, nil, nil, nil, nil, nil, nil, nil), nil, fixedScopedSettings{s: ports.UISettings{AllowUserPersonalRules: on}}, nil, nil, nil, nil, nil).WithRulesPreviewer(p)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.CtxClaims, &jwtutil.Claims{UserID: repo.u.ID, Role: repo.u.Role})
	})
	r.PUT("/rules", h.PutRules)
	r.GET("/rules/context", h.RulesContext)
	r.POST("/rules/check", h.CheckRules)
	r.POST("/rules/explain", h.ExplainRules)
	return r
}

func do(r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewBufferString(body)))
	return w
}

func TestUserPutRulesRefusesATextThatDoesNotRenderAndWritesNothing(t *testing.T) {
	repo := &oneUserRepo{u: &domain.User{ID: 5, Role: domain.RoleUser, PersonalRules: "- DOMAIN,old.example,DIRECT"}}
	p := &fakePreviewer{issues: badRule, allow: true}
	w := do(meRulesRouter(repo, p, true), http.MethodPut, "/rules", `{"personal_rules":"\n  - DOMAIN,a,DIRECT\n- {a: b}  \n"}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var body struct {
		Code   string                     `json:"code"`
		Errors []render.PersonalRuleIssue `json:"errors"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Code != "personal_rules_invalid" || len(body.Errors) != 1 || body.Errors[0].Line != 2 {
		t.Fatalf("body %s (%v)", w.Body, err)
	}
	if repo.u.PersonalRules != "- DOMAIN,old.example,DIRECT" {
		t.Fatalf("a refused save wrote %q", repo.u.PersonalRules)
	}
	// The check saw the text as it would have been stored, so its line numbers
	// are the stored text's.
	if len(p.checked) != 1 || p.checked[0] != "- DOMAIN,a,DIRECT\n- {a: b}" {
		t.Fatalf("checked %q", p.checked)
	}
}

func TestUserPutRulesSavesWhenTheCheckPasses(t *testing.T) {
	repo := &oneUserRepo{u: &domain.User{ID: 5, Role: domain.RoleUser}}
	p := &fakePreviewer{allow: true}
	w := do(meRulesRouter(repo, p, true), http.MethodPut, "/rules", `{"personal_rules":"- DOMAIN,a,DIRECT"}`)
	if w.Code != http.StatusNoContent || repo.u.PersonalRules != "- DOMAIN,a,DIRECT" {
		t.Fatalf("status %d stored %q", w.Code, repo.u.PersonalRules)
	}
	// A clear needs no render.
	p.checked = nil
	if w := do(meRulesRouter(repo, p, true), http.MethodPut, "/rules", `{"personal_rules":"  "}`); w.Code != http.StatusNoContent || len(p.checked) != 0 {
		t.Fatalf("clear: %d, checked %v", w.Code, p.checked)
	}
}

func TestUserRulesEndpointsAnswer429WithRetryAfter(t *testing.T) {
	repo := &oneUserRepo{u: &domain.User{ID: 5, Role: domain.RoleUser, PersonalRules: "- DOMAIN,old.example,DIRECT"}}
	over := &fakePreviewer{allow: false, retry: 4200 * time.Millisecond}
	busy := &fakePreviewer{allow: true, err: render.ErrPreviewBusy}
	for name, tc := range map[string]struct {
		p      *fakePreviewer
		method string
		path   string
		body   string
		retry  string
	}{
		"put over budget":     {over, http.MethodPut, "/rules", `{"personal_rules":"- DOMAIN,a,DIRECT"}`, "5"},
		"check over budget":   {over, http.MethodPost, "/rules/check", `{"personal_rules":"- DOMAIN,a,DIRECT"}`, "5"},
		"context over budget": {over, http.MethodGet, "/rules/context", "", "5"},
		"put busy":            {busy, http.MethodPut, "/rules", `{"personal_rules":"- DOMAIN,a,DIRECT"}`, "3"},
		"check busy":          {busy, http.MethodPost, "/rules/check", `{"personal_rules":"- DOMAIN,a,DIRECT"}`, "3"},
		"context busy":        {busy, http.MethodGet, "/rules/context", "", "3"},
	} {
		t.Run(name, func(t *testing.T) {
			w := do(meRulesRouter(repo, tc.p, true), tc.method, tc.path, tc.body)
			if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != tc.retry {
				t.Fatalf("status %d Retry-After %q: %s", w.Code, w.Header().Get("Retry-After"), w.Body)
			}
			if repo.u.PersonalRules != "- DOMAIN,old.example,DIRECT" {
				t.Fatalf("a throttled save wrote %q", repo.u.PersonalRules)
			}
		})
	}
}

func TestRulesContextAndCheck(t *testing.T) {
	repo := &oneUserRepo{u: &domain.User{ID: 5, Role: domain.RoleUser, PersonalRules: "- DOMAIN,a,DIRECT"}}
	p := &fakePreviewer{allow: true}
	w := do(meRulesRouter(repo, p, false), http.MethodGet, "/rules/context", "")
	var ctxBody map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &ctxBody); err != nil || w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if ctxBody["can_edit"] != false || ctxBody["placement"] != "before_common" || ctxBody["personal_rules"] != "- DOMAIN,a,DIRECT" {
		t.Fatalf("context %v", ctxBody)
	}
	for _, k := range []string{"groups", "builtins", "lines"} {
		if _, ok := ctxBody[k].([]any); !ok {
			t.Errorf("%s missing: %v", k, ctxBody)
		}
	}
	// A read-only account may not use the check as a renderer.
	if w := do(meRulesRouter(repo, p, false), http.MethodPost, "/rules/check", `{"personal_rules":"- A"}`); w.Code != http.StatusForbidden {
		t.Fatalf("read-only check: %d", w.Code)
	}
	p.issues = badRule
	w = do(meRulesRouter(repo, p, true), http.MethodPost, "/rules/check", `{"personal_rules":" - x"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":false`) || !strings.Contains(w.Body.String(), `"line":2`) {
		t.Fatalf("check: %d %s", w.Code, w.Body)
	}
}

func TestAdminPutRulesRefusesATextThatDoesNotRenderAndWritesNothing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &oneUserRepo{u: &domain.User{ID: 9, Role: domain.RoleUser, PersonalRules: "- DOMAIN,old.example,DIRECT"}}
	p := &fakePreviewer{issues: badRule}
	h := NewAdminUserHandler(user.New(repo, nil, nil, nil, nil, nil, nil, nil), nil, nil, nil, nil, nil).WithRulesPreviewer(p)
	r := gin.New()
	r.PUT("/users/:id/rules", h.PutRules)
	w := do(r, http.MethodPut, "/users/9/rules", `{"personal_rules":"- {a: b}"}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"errors"`) {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if repo.u.PersonalRules != "- DOMAIN,old.example,DIRECT" {
		t.Fatalf("wrote %q", repo.u.PersonalRules)
	}
	p.issues = nil
	if w := do(r, http.MethodPut, "/users/9/rules", `{"personal_rules":"- DOMAIN,new.example,DIRECT"}`); w.Code != http.StatusNoContent || repo.u.PersonalRules != "- DOMAIN,new.example,DIRECT" {
		t.Fatalf("clean save %d, stored %q", w.Code, repo.u.PersonalRules)
	}
	// Staff saves are not bucketed: only the slot cap applies (busy -> 429).
	p.err = render.ErrPreviewBusy
	if w := do(r, http.MethodPut, "/users/9/rules", `{"personal_rules":"- DOMAIN,z.example,DIRECT"}`); w.Code != http.StatusTooManyRequests {
		t.Fatalf("busy: %d", w.Code)
	}
}

// A text over the size limit is refused before it costs a token or a render, on
// all three entry points.
func TestOversizedRulesAreRefusedBeforeAnyRender(t *testing.T) {
	big, _ := json.Marshal(map[string]string{"personal_rules": "- DOMAIN,a.example,DIRECT\n" + strings.Repeat("# x\n", 20000)})
	repo := &oneUserRepo{u: &domain.User{ID: 5, Role: domain.RoleUser}}
	p := &fakePreviewer{allow: true}
	r := meRulesRouter(repo, p, true)
	for _, c := range []struct{ method, path string }{{http.MethodPut, "/rules"}, {http.MethodPost, "/rules/check"}} {
		if w := do(r, c.method, c.path, string(big)); w.Code != http.StatusBadRequest {
			t.Fatalf("%s %s: %d %s", c.method, c.path, w.Code, w.Body)
		}
	}
	gin.SetMode(gin.TestMode)
	h := NewAdminUserHandler(user.New(&oneUserRepo{u: &domain.User{ID: 9, Role: domain.RoleUser}}, nil, nil, nil, nil, nil, nil, nil), nil, nil, nil, nil, nil).WithRulesPreviewer(p)
	ar := gin.New()
	ar.PUT("/users/:id/rules", h.PutRules)
	if w := do(ar, http.MethodPut, "/users/9/rules", string(big)); w.Code != http.StatusBadRequest {
		t.Fatalf("admin: %d %s", w.Code, w.Body)
	}
	if p.allowed != 0 || len(p.checked) != 0 {
		t.Fatalf("a refused text was rendered or spent a token: allowed=%d checked=%d", p.allowed, len(p.checked))
	}
}

const explainBody = `{"personal_rules":"\n  - DOMAIN,a.example,DIRECT  \n","probe":{"host":"a.example","port":443},"user_id":99,"group_id":7,"template_slug":"other"}`

// The caller is always the signed-in account and the template is the default
// one: whatever the body names is not read. The draft is trimmed as a save
// would trim it, and a read-only account may still test.
func TestExplainRulesIsAlwaysAboutTheCaller(t *testing.T) {
	repo := &oneUserRepo{u: &domain.User{ID: 5, Role: domain.RoleUser, PersonalRules: "- stored"}}
	p := &fakePreviewer{allow: true}
	for _, canEdit := range []bool{true, false} {
		p.explained = 0
		w := do(meRulesRouter(repo, p, canEdit), http.MethodPost, "/rules/explain", explainBody)
		if w.Code != http.StatusOK || p.explained != 1 {
			t.Fatalf("canEdit=%v: %d %s", canEdit, w.Code, w.Body)
		}
		if p.explainedFor.ID != 5 {
			t.Fatalf("explained user %d, not the caller", p.explainedFor.ID)
		}
		if p.explainedDraft == nil || *p.explainedDraft != "- DOMAIN,a.example,DIRECT" {
			t.Fatalf("draft %v", p.explainedDraft)
		}
		if p.explainedProbe.Host != "a.example" || p.explainedProbe.Port != 443 {
			t.Fatalf("probe %+v", p.explainedProbe)
		}
		if strings.Contains(w.Body.String(), "template_slug") || strings.Contains(w.Body.String(), "group_id") {
			t.Fatalf("answer names a template or group: %s", w.Body)
		}
	}
	// No draft means the stored text.
	w := do(meRulesRouter(repo, p, true), http.MethodPost, "/rules/explain", `{"probe":{"host":"a.example"}}`)
	if w.Code != http.StatusOK || p.explainedDraft != nil {
		t.Fatalf("no draft: %d, draft %v", w.Code, p.explainedDraft)
	}
}

func TestExplainRulesLimits(t *testing.T) {
	repo := &oneUserRepo{u: &domain.User{ID: 5, Role: domain.RoleUser}}
	over := &fakePreviewer{allow: false, retry: 2 * time.Second}
	if w := do(meRulesRouter(repo, over, true), http.MethodPost, "/rules/explain", explainBody); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "2" || over.explained != 0 {
		t.Fatalf("over budget: %d %q", w.Code, w.Header().Get("Retry-After"))
	}
	busy := &fakePreviewer{allow: true, err: render.ErrPreviewBusy}
	if w := do(meRulesRouter(repo, busy, true), http.MethodPost, "/rules/explain", explainBody); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "3" {
		t.Fatalf("busy: %d %q", w.Code, w.Header().Get("Retry-After"))
	}
	big, _ := json.Marshal(map[string]any{"personal_rules": "- a\n" + strings.Repeat("# x\n", 20000), "probe": map[string]any{"host": "a.example"}})
	ok := &fakePreviewer{allow: true}
	if w := do(meRulesRouter(repo, ok, true), http.MethodPost, "/rules/explain", string(big)); w.Code != http.StatusBadRequest || ok.allowed != 0 || ok.explained != 0 {
		t.Fatalf("oversized: %d allowed=%d explained=%d", w.Code, ok.allowed, ok.explained)
	}
}

func TestExplainRulesMapsErrors(t *testing.T) {
	repo := &oneUserRepo{u: &domain.User{ID: 5, Role: domain.RoleUser}}
	unsupported := &fakePreviewer{allow: true, err: render.ErrExplainUnsupportedClient}
	w := do(meRulesRouter(repo, unsupported, true), http.MethodPost, "/rules/explain", explainBody)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "explain_unsupported_client") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	bad := &fakePreviewer{allow: true, err: &domain.CodedValidationError{Code: "explain_host_required", Msg: "host required"}}
	if w := do(meRulesRouter(repo, bad, true), http.MethodPost, "/rules/explain", explainBody); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "explain_host_required") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// The context tells the page what the stored rules lose today, in the shape the
// notice reads: all, and the lines with their code and client.
func TestRulesContextCarriesWhatTheSubscriptionDrops(t *testing.T) {
	repo := &oneUserRepo{u: &domain.User{ID: 5, Role: domain.RoleUser, PersonalRules: "- a"}}
	p := &fakePreviewer{allow: true, degraded: &render.PersonalDegradation{Lines: []render.DroppedLine{{Line: 2, Code: "line_unavailable", Client: "mihomo"}}}}
	w := do(meRulesRouter(repo, p, true), http.MethodGet, "/rules/context", "")
	var body struct {
		Degraded *struct {
			All   bool `json:"all"`
			Lines []struct {
				Line   int    `json:"line"`
				Code   string `json:"code"`
				Client string `json:"client"`
			} `json:"lines"`
		} `json:"degraded"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Degraded == nil || body.Degraded.All || len(body.Degraded.Lines) != 1 || body.Degraded.Lines[0].Line != 2 || body.Degraded.Lines[0].Client != "mihomo" {
		t.Fatalf("%s (%v)", w.Body, err)
	}
	p.degraded = nil
	w = do(meRulesRouter(repo, p, true), http.MethodGet, "/rules/context", "")
	if !strings.Contains(w.Body.String(), `"degraded":null`) {
		t.Fatalf("no degradation should read null: %s", w.Body)
	}
}

type fakeDegradations struct{ d *render.PersonalDegradation }

func (f fakeDegradations) PersonalDegradationOf(int64) *render.PersonalDegradation { return f.d }

// The profile (read on every portal visit) carries only whether the last
// subscription renders dropped something, read from memory: no render.
func TestProfileDegradedFlag(t *testing.T) {
	if got := degradedFlag(fakeDegradations{}, 5); got != nil {
		t.Fatalf("nothing dropped: %v", got)
	}
	got := degradedFlag(fakeDegradations{&render.PersonalDegradation{Lines: []render.DroppedLine{{Line: 3, Code: "line_unavailable", Client: "mihomo"}, {Line: 3, Code: "line_unavailable", Client: "sing-box"}}}}, 5)
	if got == nil || got.All || len(got.Lines) != 1 || got.Lines[0] != 3 {
		t.Fatalf("%+v", got)
	}
	if got := degradedFlag(fakeDegradations{&render.PersonalDegradation{All: true, AllCode: "yaml"}}, 5); got == nil || !got.All || got.Code != "yaml" {
		t.Fatalf("all: %+v", got)
	}
	if got := degradedFlag(nil, 5); got != nil {
		t.Fatalf("no reader: %v", got)
	}
}

func (f *fakePreviewer) PersonalDegradationOf(int64) *render.PersonalDegradation { return f.degraded }

// Diagnostics has no per-user surface (it is a process-wide metrics snapshot), so
// the admin sees a user's degradation where they read that user's rules: the
// dialog's GET carries the same in-memory flag, with no render.
func TestAdminGetRulesCarriesTheDegradation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &oneUserRepo{u: &domain.User{ID: 9, Role: domain.RoleUser, PersonalRules: "- a"}}
	p := &fakePreviewer{degraded: &render.PersonalDegradation{All: true, AllCode: "yaml", Lines: []render.DroppedLine{}}}
	h := NewAdminUserHandler(user.New(repo, nil, nil, nil, nil, nil, nil, nil), nil, nil, nil, nil, nil).WithRulesPreviewer(p)
	r := gin.New()
	r.GET("/users/:id/rules", h.GetRules)
	w := do(r, http.MethodGet, "/users/9/rules", "")
	if !strings.Contains(w.Body.String(), `"personal_rules_degraded":{"all":true,"code":"yaml","lines":[]}`) {
		t.Fatalf("%s", w.Body)
	}
	p.degraded = nil
	if w := do(r, http.MethodGet, "/users/9/rules", ""); !strings.Contains(w.Body.String(), `"personal_rules_degraded":null`) {
		t.Fatalf("%s", w.Body)
	}
}
