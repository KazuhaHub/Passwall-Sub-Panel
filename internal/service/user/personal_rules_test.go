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

// columnOnlyRepo fails the test if the full-row Update is used: the personal
// rules are written by a column-scoped writer so a save cannot clobber what a
// concurrent writer changed in the same row (CLAUDE.md, column-scoped writers).
type columnOnlyRepo struct {
	*memoryUserRepo
	t         *testing.T
	columnHit int
	// afterRead runs once the service has read the row and before it writes,
	// standing in for another request that changes a different field in between.
	afterRead func()
}

func (r *columnOnlyRepo) GetByID(ctx context.Context, id int64) (*domain.User, error) {
	u, err := r.memoryUserRepo.GetByID(ctx, id)
	if r.afterRead != nil {
		r.afterRead()
	}
	return u, err
}

func (r *columnOnlyRepo) Update(ctx context.Context, u *domain.User) error {
	r.t.Errorf("SetPersonalRules used the full-row Update")
	return r.memoryUserRepo.Update(ctx, u)
}

func (r *columnOnlyRepo) UpdatePersonalRules(ctx context.Context, userID int64, rules string) error {
	r.columnHit++
	return r.memoryUserRepo.UpdatePersonalRules(ctx, userID, rules)
}

func TestSetPersonalRulesWritesOnlyItsColumn(t *testing.T) {
	mem := &memoryUserRepo{byID: map[int64]*domain.User{7: {ID: 7, UPN: "u@example.com", DisplayName: "before", Enabled: true}}}
	repo := &columnOnlyRepo{memoryUserRepo: mem, t: t}
	repo.afterRead = func() { mem.byID[7].DisplayName = "changed meanwhile" }
	svc := New(repo, nil, nil, nil, nil, nil, nil, nil)
	var authDropped, subDropped []int64
	svc.SetAuthInvalidator(func(id int64) { authDropped = append(authDropped, id) })
	svc.SetSubscriptionUserInvalidator(func(id int64) { subDropped = append(subDropped, id) })

	if err := svc.SetPersonalRules(context.Background(), 7, "- DOMAIN,a.example,DIRECT"); err != nil {
		t.Fatal(err)
	}
	got := mem.byID[7]
	if repo.columnHit != 1 || got.PersonalRules != "- DOMAIN,a.example,DIRECT" {
		t.Fatalf("column writer hits %d, rules %q", repo.columnHit, got.PersonalRules)
	}
	if got.DisplayName != "changed meanwhile" {
		t.Fatalf("a concurrent write to another column was clobbered: %q", got.DisplayName)
	}
	// The 60 s auth cache holds the user row, so it is dropped too.
	if len(authDropped) != 1 || authDropped[0] != 7 || len(subDropped) != 1 {
		t.Fatalf("auth dropped %v, subscription dropped %v", authDropped, subDropped)
	}
}

// The text is a YAML list whose first item fixes the indent, so trimming must not eat the first line's own spaces:
// "  - A\n  - B" would otherwise come back as "- A\n  - B" and every later line would read as indented differently.
func TestSetPersonalRulesKeepsTheFirstLinesIndent(t *testing.T) {
	repo := &memoryUserRepo{byID: map[int64]*domain.User{7: {ID: 7, UPN: "u@example.com", Enabled: true}}}
	svc := New(repo, nil, nil, nil, nil, nil, nil, nil)
	ctx := context.Background()
	if err := svc.SetPersonalRules(ctx, 7, " \n\r\n  - A\n  - B \r\n\n \t"); err != nil {
		t.Fatal(err)
	}
	if got := repo.byID[7].PersonalRules; got != "  - A\n  - B" {
		t.Fatalf("stored %q", got)
	}
}

// The same table is in web-react/src/views/user/rules/rulesIssues.test.ts (trimRules): the page and the server must agree on
// what the stored text is, and on what counts as whitespace (Go's unicode.IsSpace set; U+FEFF is not in it).
var trimPersonalRulesCases = []struct{ name, in, want string }{
	{"tab indent is stripped", "\t- x", "- x"},
	{"full-width space is stripped", "\u3000- x\n- y", "- x\n- y"},
	{"spaces then a tab are stripped", "  \t- x", "- x"},
	{"a plain space indent is kept", "  - x\n  - y", "  - x\n  - y"},
	{"next-line trailing is stripped", "- x\u0085", "- x"},
	{"a byte order mark is not whitespace", "- x\ufeff", "- x\ufeff"},
	{"crlf and blank edges", "\r\n  - a\r\n  - b \r\n\r\n", "  - a\r\n  - b"},
	{"all blank", "  \n\t\n\u3000", ""},
	{"only spaces", "   ", ""},
	{"no-break space first", "\u00a0 - x", "- x"},
	{"space then full-width space", " \u3000- x", "- x"},
	{"a stray first-line space is stripped", " - a\n- b", "- a\n- b"},
	{"a first-line indent the next line lacks is stripped", "  - a\n- b", "- a\n- b"},
	{"a consistent indent is kept", "  - a\n  - b", "  - a\n  - b"},
	{"a comment line may sit anywhere", "  - a\n# c\n  - b", "  - a\n# c\n  - b"},
	{"a single line has no indent to keep", "  - a", "- a"},
	{"deeper continuation lines count as starting with the indent", "  - a\n    cont\n  - b", "  - a\n    cont\n  - b"},
	{"a later line with less indent than the first", "  - a\n - b", "- a\n - b"},
}

func TestTrimPersonalRulesCases(t *testing.T) {
	for _, c := range trimPersonalRulesCases {
		if got := trimPersonalRules(c.in); got != c.want {
			t.Errorf("%s: trimPersonalRules(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}
