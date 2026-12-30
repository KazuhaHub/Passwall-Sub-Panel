package sqlstore

import (
	"strings"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// ADR 0046 §3: a line written before FollowNode follows its node exactly when
// it carries the node's labels, and its labels are not touched either way.
func TestFollowNodeUpgrade(t *testing.T) {
	r, ctx := newNodeTestRepo(t)
	n := &domain.Node{PanelID: 1, InboundID: 1, DisplayName: "n", Region: "TW", Tags: []string{"Premium", "Starter"}}
	if err := r.Create(ctx, n); err != nil {
		t.Fatal(err)
	}
	old := `[{"ID":"same","Address":"a","Enabled":true,"Region":"TW","Tags":["Starter","Premium"]},` +
		`{"ID":"region","Address":"b","Enabled":true,"Region":"CN","Tags":["Premium","Starter"]},` +
		`{"ID":"tags","Address":"c","Enabled":true,"Region":"TW","Tags":["Premium"]},` +
		`{"ID":"kept","Address":"d","Enabled":true,"Region":"TW","Tags":["Premium","Starter"],"FollowNode":false},` +
		`{"ID":"nolabels","Address":"e","Enabled":true}]`
	if err := r.db.Table("nodes").Where("id = ?", n.ID).Update("relays", old).Error; err != nil {
		t.Fatal(err)
	}
	// Through EnsureSchema, so an earlier step's rewrite of the column cannot
	// settle the flag before this one looks at it. Twice: repeatable.
	for range 2 {
		if err := EnsureSchema(r.db); err != nil {
			t.Fatal(err)
		}
		got, err := r.GetByID(ctx, n.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]bool{"same": true, "region": false, "tags": false, "kept": false, "nolabels": true}
		if len(got.Relays) != len(want) {
			t.Fatalf("lines lost: %+v", got.Relays)
		}
		for _, l := range got.Relays {
			if l.FollowNode == nil || *l.FollowNode != want[l.ID] {
				t.Errorf("line %s: follow = %v, want %v", l.ID, l.FollowNode, want[l.ID])
			}
		}
		if l := got.Relays[0]; strings.Join(l.Tags, ",") != "Starter,Premium" {
			t.Errorf("the upgrade rewrote a line's tags: %v", l.Tags)
		}
	}
}

// ADR 0046 §3: a group whose empty condition used to match every node becomes
// match-all. One that already matched nothing, and one saved empty by this
// version, stay as they are, however often the panel starts.
func TestEmptyConditionUpgrade(t *testing.T) {
	r, ctx := newNodeTestRepo(t)
	db := r.db
	repo := NewRepos(db).Group
	stored := map[string]string{
		"all-mode": `{"All":false,"Tags":[],"Mode":"all"}`,
		"no-mode":  `{"All":false,"Tags":null,"Mode":""}`,
		"any-mode": `{"All":false,"Tags":[],"Mode":"any"}`,
		"tagged":   `{"All":false,"Tags":["x"],"Mode":""}`,
	}
	ids := map[string]int64{}
	for slug, raw := range stored {
		g := &domain.Group{Slug: slug, Name: slug, TagFilter: domain.TagFilter{Tags: []string{"y"}}}
		if err := repo.Create(ctx, g); err != nil {
			t.Fatal(err)
		}
		ids[slug] = g.ID
		if err := db.Table("groups_").Where("id = ?", g.ID).Update("tag_filter", raw).Error; err != nil {
			t.Fatal(err)
		}
	}
	null := &domain.Group{Slug: "null", Name: "null"}
	if err := repo.Create(ctx, null); err != nil {
		t.Fatal(err)
	}
	ids["null"] = null.ID
	if err := db.Table("groups_").Where("id = ?", null.ID).Update("tag_filter", nil).Error; err != nil {
		t.Fatal(err)
	}
	fresh := &domain.Group{Slug: "fresh", Name: "fresh", TagFilter: domain.TagFilter{Mode: "all"}}
	if err := repo.Create(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	ids["fresh"] = fresh.ID
	want := map[string]bool{"all-mode": true, "no-mode": true, "null": true, "any-mode": false, "tagged": false, "fresh": false}
	for range 2 {
		if err := EnsureSchema(db); err != nil {
			t.Fatal(err)
		}
		for slug, all := range want {
			g, err := NewRepos(db).Group.GetByID(ctx, ids[slug])
			if err != nil {
				t.Fatal(err)
			}
			if g.TagFilter.All != all {
				t.Errorf("%s: All = %v, want %v", slug, g.TagFilter.All, all)
			}
		}
	}
	// What an older version reads after a downgrade: OR over nothing, which it
	// matches to no node. Under any other mode it would hand out every node.
	g, err := repo.GetByID(ctx, fresh.ID)
	if err != nil {
		t.Fatal(err)
	}
	if g.TagFilter.Mode != "any" {
		t.Fatalf("an empty condition is stored with mode %q", g.TagFilter.Mode)
	}
}
