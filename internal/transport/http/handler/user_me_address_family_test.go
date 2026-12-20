package handler

import (
	"bytes"
	"context"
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

type oneUserRepo struct {
	ports.UserRepo
	u *domain.User
}

func (r *oneUserRepo) GetByID(_ context.Context, id int64) (*domain.User, error) {
	if r.u == nil || r.u.ID != id {
		return nil, domain.ErrNotFound
	}
	c := *r.u
	return &c, nil
}

func (r *oneUserRepo) Update(_ context.Context, u *domain.User) error {
	c := *u
	r.u = &c
	return nil
}

func (r *oneUserRepo) UpdatePersonalRules(_ context.Context, id int64, rules string) error {
	if r.u == nil || r.u.ID != id {
		return domain.ErrNotFound
	}
	r.u.PersonalRules = rules
	return nil
}

func putSelfFamily(t *testing.T, repo *oneUserRepo, claims *jwtutil.Claims, body string) (int, []int64) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc := user.New(repo, nil, nil, nil, nil, nil, nil, nil)
	var dropped []int64
	svc.SetSubscriptionUserInvalidator(func(id int64) { dropped = append(dropped, id) })
	h := NewUserMeHandler(svc, nil, nil, nil, nil, nil, nil, nil)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if claims != nil {
			c.Set(middleware.CtxClaims, claims)
		}
	})
	r.PUT("/api/user/me/sub-address-family", h.PutSubAddressFamily)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/user/me/sub-address-family", bytes.NewBufferString(body)))
	return w.Code, dropped
}

// ADR 0045: a user chooses their own preference; it is validated, only ever
// written to the caller's own row, and drops their rendered subscriptions.
func TestUserMePutSubAddressFamily(t *testing.T) {
	repo := &oneUserRepo{u: &domain.User{ID: 5, UPN: "me@example.com", Enabled: true, Role: domain.RoleUser}}
	me := &jwtutil.Claims{UserID: 5, Role: domain.RoleUser}

	if code, dropped := putSelfFamily(t, repo, me, `{"sub_address_family":"both"}`); code != http.StatusNoContent || repo.u.SubAddressFamily != "both" || len(dropped) != 1 || dropped[0] != 5 {
		t.Fatalf("set: %d %q %v", code, repo.u.SubAddressFamily, dropped)
	}
	if code, _ := putSelfFamily(t, repo, me, `{"sub_address_family":""}`); code != http.StatusNoContent || repo.u.SubAddressFamily != "" {
		t.Fatalf("inherit: %d %q", code, repo.u.SubAddressFamily)
	}
	if code, _ := putSelfFamily(t, repo, me, `{"sub_address_family":"ipv6"}`); code != http.StatusBadRequest || repo.u.SubAddressFamily != "" {
		t.Fatalf("bad value: %d %q", code, repo.u.SubAddressFamily)
	}
	// A body without the field is not "inherit": it is a bad request.
	if code, _ := putSelfFamily(t, repo, me, `{}`); code != http.StatusBadRequest {
		t.Fatalf("missing field: %d", code)
	}
	if code, _ := putSelfFamily(t, repo, nil, `{"sub_address_family":"v4"}`); code != http.StatusUnauthorized || repo.u.SubAddressFamily != "" {
		t.Fatalf("no auth: %d", code)
	}
}

// When the scoped settings cannot be loaded the effective preference is not
// known: the profile says so ("") instead of claiming "auto".
func TestEffectiveSubAddressFamily(t *testing.T) {
	if got := effectiveSubAddressFamily("", ports.UISettings{SubAddressFamily: "v6"}, nil); got != "v6" {
		t.Fatalf("inherit: %q", got)
	}
	if got := effectiveSubAddressFamily("v4", ports.UISettings{SubAddressFamily: "v6"}, nil); got != "v4" {
		t.Fatalf("own: %q", got)
	}
	if got := effectiveSubAddressFamily("", ports.UISettings{}, context.DeadlineExceeded); got != "" {
		t.Fatalf("unknown default must be empty, got %q", got)
	}
}

// "Follow default" must name what the user would get without their own
// choice (group > global), never their own choice echoed back.
func TestDefaultSubAddressFamily(t *testing.T) {
	if got := defaultSubAddressFamily(ports.UISettings{SubAddressFamily: "v6"}, nil); got != "v6" {
		t.Fatalf("scoped default: %q", got)
	}
	if got := defaultSubAddressFamily(ports.UISettings{}, nil); got != "auto" {
		t.Fatalf("unset default is auto: %q", got)
	}
	if got := defaultSubAddressFamily(ports.UISettings{SubAddressFamily: "v6"}, context.DeadlineExceeded); got != "" {
		t.Fatalf("unknown default must be empty, got %q", got)
	}
}
