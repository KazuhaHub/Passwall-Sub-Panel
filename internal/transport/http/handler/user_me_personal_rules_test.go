package handler

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/jwtutil"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/user"
	"github.com/KazuhaHub/passwall-sub-panel/internal/transport/http/middleware"
)

type fixedScopedSettings struct {
	ports.ScopedSettings
	s   ports.UISettings
	err error
}

func (f fixedScopedSettings) LoadForUser(context.Context, *domain.User, ports.UISettings) (ports.UISettings, error) {
	return f.s, f.err
}

func putSelfRules(t *testing.T, repo *oneUserRepo, settings ports.ScopedSettings, body string) int {
	t.Helper()
	gin.SetMode(gin.TestMode)
	h := NewUserMeHandler(user.New(repo, nil, nil, nil, nil, nil, nil, nil), nil, settings, nil, nil, nil, nil, nil)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.CtxClaims, &jwtutil.Claims{UserID: repo.u.ID, Role: repo.u.Role})
	})
	r.PUT("/api/user/me/rules", h.PutRules)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/user/me/rules", bytes.NewBufferString(body)))
	return w.Code
}

// The portal's can_edit_personal_rules and the PUT that saves the rules must
// give the same answer. They used to differ twice: an administrator was shown
// an editable dialog (admins always can) and then got 403 when the switch was
// off, and a settings load error locked a user's dialog read-only while the
// PUT went through. Both now use canEditPersonalRules, which keeps the admin
// exemption and refuses when the setting cannot be read.
func TestPutRulesFollowsCanEditPersonalRules(t *testing.T) {
	off := fixedScopedSettings{s: ports.UISettings{AllowUserPersonalRules: false}}
	on := fixedScopedSettings{s: ports.UISettings{AllowUserPersonalRules: true}}
	broken := fixedScopedSettings{err: errors.New("settings unavailable")}
	body := `{"personal_rules":"- DOMAIN-SUFFIX,example.com,DIRECT"}`

	cases := []struct {
		name     string
		role     domain.Role
		settings fixedScopedSettings
		want     int
	}{
		{"admin with the switch off", domain.RoleAdmin, off, http.StatusNoContent},
		{"admin when settings cannot be read", domain.RoleAdmin, broken, http.StatusNoContent},
		{"user with the switch on", domain.RoleUser, on, http.StatusNoContent},
		{"user with the switch off", domain.RoleUser, off, http.StatusForbidden},
		{"user when settings cannot be read", domain.RoleUser, broken, http.StatusForbidden},
		{"operator with the switch off", domain.RoleOperator, off, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &oneUserRepo{u: &domain.User{ID: 5, UPN: "me@example.com", Enabled: true, Role: tc.role}}
			code := putSelfRules(t, repo, tc.settings, body)
			if code != tc.want {
				t.Fatalf("PUT answered %d, want %d", code, tc.want)
			}
			saved := repo.u.PersonalRules != ""
			if saved != (tc.want == http.StatusNoContent) {
				t.Fatalf("stored %q after %d", repo.u.PersonalRules, code)
			}
			// The profile flag the dialog reads is the same decision.
			if got := canEditPersonalRules(repo.u, tc.settings.s, tc.settings.err); got != (tc.want == http.StatusNoContent) {
				t.Fatalf("can_edit_personal_rules = %v, PUT answered %d", got, code)
			}
		})
	}
}

// has_personal_rules decides whether the portal shows the rules button when
// self-service is off, so a row holding only whitespace (written before the
// save trimmed) counts as none: there is nothing to read in it.
func TestHasPersonalRules(t *testing.T) {
	for rules, want := range map[string]bool{
		"":                                   false,
		" \n\t":                              false,
		"- DOMAIN-SUFFIX,example.com,DIRECT": true,
	} {
		if got := hasPersonalRules(&domain.User{PersonalRules: rules}); got != want {
			t.Fatalf("hasPersonalRules(%q) = %v, want %v", rules, got, want)
		}
	}
}
