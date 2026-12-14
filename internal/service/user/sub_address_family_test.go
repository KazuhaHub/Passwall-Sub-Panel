package user

import (
	"context"
	"errors"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// ADR 0045: a user's address-family preference is stored canonical, an empty
// value means "inherit", an unknown one is a validation error, and a change
// (and only a change) drops that user's rendered subscriptions at once.
func TestSetSubAddressFamily(t *testing.T) {
	repo := &memoryUserRepo{byID: map[int64]*domain.User{7: {ID: 7, UPN: "u@example.com", Enabled: true}}}
	svc := New(repo, nil, nil, nil, nil, nil, nil, nil)
	var dropped []int64
	svc.SetSubscriptionUserInvalidator(func(id int64) { dropped = append(dropped, id) })
	ctx := context.Background()

	if err := svc.SetSubAddressFamily(ctx, 7, " Both "); err != nil {
		t.Fatal(err)
	}
	if repo.byID[7].SubAddressFamily != "both" || len(dropped) != 1 || dropped[0] != 7 {
		t.Fatalf("stored %q, dropped %v", repo.byID[7].SubAddressFamily, dropped)
	}
	// The same value again changes nothing, so it drops nothing.
	if err := svc.SetSubAddressFamily(ctx, 7, "both"); err != nil || len(dropped) != 1 {
		t.Fatalf("no-op: %v, dropped %v", err, dropped)
	}
	// "" goes back to inheriting.
	if err := svc.SetSubAddressFamily(ctx, 7, ""); err != nil || repo.byID[7].SubAddressFamily != "" || len(dropped) != 2 {
		t.Fatalf("inherit: %v %q %v", err, repo.byID[7].SubAddressFamily, dropped)
	}
	// An explicit auto is kept: it opts out of a group's "both".
	if err := svc.SetSubAddressFamily(ctx, 7, "auto"); err != nil || repo.byID[7].SubAddressFamily != "auto" {
		t.Fatalf("auto: %v %q", err, repo.byID[7].SubAddressFamily)
	}
	before := len(dropped)
	if err := svc.SetSubAddressFamily(ctx, 7, "ipv6"); !errors.Is(err, domain.ErrValidation) || repo.byID[7].SubAddressFamily != "auto" || len(dropped) != before {
		t.Fatalf("unknown value: %v %q", err, repo.byID[7].SubAddressFamily)
	}
	if err := svc.SetSubAddressFamily(ctx, 99, "v4"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing user: %v", err)
	}
}

// The admin's profile edit carries it too, with patch semantics: nil leaves it.
func TestUpdateProfileSubAddressFamily(t *testing.T) {
	repo := &memoryUserRepo{byID: map[int64]*domain.User{7: {ID: 7, UPN: "u@example.com", Enabled: true, SubAddressFamily: "v6"}}}
	svc := New(repo, nil, nil, nil, nil, nil, nil, nil)
	var dropped []int64
	svc.SetSubscriptionUserInvalidator(func(id int64) { dropped = append(dropped, id) })
	ctx := context.Background()

	remark := "x"
	if err := svc.UpdateProfile(ctx, 7, UpdateInput{Remark: &remark}); err != nil {
		t.Fatal(err)
	}
	if repo.byID[7].SubAddressFamily != "v6" || len(dropped) != 0 {
		t.Fatalf("an edit that omits it must keep it and drop nothing: %q %v", repo.byID[7].SubAddressFamily, dropped)
	}
	both := "both"
	if err := svc.UpdateProfile(ctx, 7, UpdateInput{SubAddressFamily: &both}); err != nil {
		t.Fatal(err)
	}
	if repo.byID[7].SubAddressFamily != "both" || len(dropped) != 1 {
		t.Fatalf("%q %v", repo.byID[7].SubAddressFamily, dropped)
	}
	bad := "dual"
	if err := svc.UpdateProfile(ctx, 7, UpdateInput{SubAddressFamily: &bad}); !errors.Is(err, domain.ErrValidation) || repo.byID[7].SubAddressFamily != "both" {
		t.Fatalf("unknown: %v %q", err, repo.byID[7].SubAddressFamily)
	}
}
