package user

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// Personal rules are rendered into the subscription at request time, so a
// change must drop that user's rendered subscriptions at once; otherwise the
// 60 s render cache keeps serving the old rules. Only a change drops: saving
// the same text again (after trimming) leaves the cache alone, and a rejected
// value neither stores nor drops.
func TestSetPersonalRulesDropsRenderedSubscription(t *testing.T) {
	repo := &memoryUserRepo{byID: map[int64]*domain.User{7: {ID: 7, UPN: "u@example.com", Enabled: true}}}
	svc := New(repo, nil, nil, nil, nil, nil, nil, nil)
	var dropped []int64
	svc.SetSubscriptionUserInvalidator(func(id int64) { dropped = append(dropped, id) })
	ctx := context.Background()

	if err := svc.SetPersonalRules(ctx, 7, "  - DOMAIN-SUFFIX,example.com,DIRECT\n"); err != nil {
		t.Fatal(err)
	}
	if repo.byID[7].PersonalRules != "- DOMAIN-SUFFIX,example.com,DIRECT" || len(dropped) != 1 || dropped[0] != 7 {
		t.Fatalf("stored %q, dropped %v", repo.byID[7].PersonalRules, dropped)
	}
	if err := svc.SetPersonalRules(ctx, 7, "- DOMAIN-SUFFIX,example.com,DIRECT\n"); err != nil || len(dropped) != 1 {
		t.Fatalf("no-op: %v, dropped %v", err, dropped)
	}
	if err := svc.SetPersonalRules(ctx, 7, ""); err != nil || repo.byID[7].PersonalRules != "" || len(dropped) != 2 {
		t.Fatalf("clear: %v %q %v", err, repo.byID[7].PersonalRules, dropped)
	}
	tooLarge := strings.Repeat("x", maxPersonalRulesBytes+1)
	if err := svc.SetPersonalRules(ctx, 7, tooLarge); !errors.Is(err, domain.ErrValidation) || repo.byID[7].PersonalRules != "" || len(dropped) != 2 {
		t.Fatalf("too large: %v, dropped %v", err, dropped)
	}
	if err := svc.SetPersonalRules(ctx, 99, "x"); !errors.Is(err, domain.ErrNotFound) || len(dropped) != 2 {
		t.Fatalf("missing user: %v, dropped %v", err, dropped)
	}
}
