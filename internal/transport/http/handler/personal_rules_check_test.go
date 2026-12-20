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
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/render"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/user"
	"github.com/KazuhaHub/passwall-sub-panel/internal/transport/http/middleware"
)

// fakePreviewer answers the three previewer calls from fields, and records
// what it was asked to check.
type fakePreviewer struct {
	issues  []render.PersonalRuleIssue
	err     error
	allow   bool
	retry   time.Duration
	checked []string
	allowed int
}

func (f *fakePreviewer) PersonalRulesContext(context.Context, *domain.User) (*render.PersonalRulesContext, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &render.PersonalRulesContext{Groups: []string{"G1"}, Builtins: []string{"DIRECT"}, Lines: []string{"L1"}, Placement: render.PlacementBeforeCommon}, nil
}

func (f *fakePreviewer) CheckPersonalRules(_ context.Context, _ *domain.User, draft string) ([]render.PersonalRuleIssue, error) {
	f.checked = append(f.checked, draft)
	return f.issues, f.err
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
