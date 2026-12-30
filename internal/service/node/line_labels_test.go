package node

import (
	"context"
	"reflect"
	"sort"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

func TestDecodeNodeCreateTaskPreservesRelayLabelPresence(t *testing.T) {
	p, err := decodeNodeCreateTask(`{"node":{"PanelID":3,"Region":"HK","Tags":["edge"],"Relays":[{"Address":"legacy.example"},{"Address":"clear.example","Region":"","Tags":[]},{"Address":"partial.example","Region":"JP"}]},"spec":{"Port":443}}`)
	if err != nil {
		t.Fatal(err)
	}
	yes, no := true, false
	want := []domain.RelayLine{
		{Address: "legacy.example", Region: "HK", Tags: []string{"edge"}, FollowNode: &yes},
		{Address: "clear.example", Tags: []string{}, FollowNode: &no},
		{Address: "partial.example", Region: "JP", Tags: []string{"edge"}, FollowNode: &no},
	}
	if p.Node.PanelID != 3 || p.Spec.Port != 443 || !reflect.DeepEqual(p.Node.Relays, want) {
		t.Fatalf("decoded task: %+v, relays: %+v", p, p.Node.Relays)
	}
}

type labelNodeRepo struct {
	fakeNodeRepo
	stored  domain.Node
	written *domain.Node
}

func (r *labelNodeRepo) GetByID(context.Context, int64) (*domain.Node, error) {
	n := r.stored
	return &n, nil
}

func (r *labelNodeRepo) UpdateMetadata(_ context.Context, n *domain.Node) error {
	if err := domain.CheckRelayLabelsResolved(n.Relays); err != nil {
		return err
	}
	copy := *n
	r.written = &copy
	return nil
}

// ADR 0040: an omitted label keeps the saved line value even when the node's
// labels change in the same save; a new line takes the node's new value.
func TestUpdateMetadataResolvesOmittedRelayLabels(t *testing.T) {
	repo := &labelNodeRepo{stored: domain.Node{ID: 1, Region: "HK", Tags: []string{"old"},
		Relays: []domain.RelayLine{{ID: "a", Address: "a.example", Region: "JP", Tags: []string{"cmcc"}}}}}
	svc := &Service{nodes: repo}
	next := &domain.Node{ID: 1, Region: "US", Tags: []string{"edge"}, Relays: []domain.RelayLine{
		{ID: "a", Address: "a.example", RegionUnresolved: true, TagsUnresolved: true},
		{Address: "new.example", RegionUnresolved: true, TagsUnresolved: true},
	}}
	if err := svc.UpdateMetadata(context.Background(), next); err != nil {
		t.Fatal(err)
	}
	got := repo.written.Relays
	if got[0].Region != "JP" || !reflect.DeepEqual(got[0].Tags, []string{"cmcc"}) {
		t.Fatalf("existing line followed the node: %+v", got[0])
	}
	if got[1].Region != "US" || !reflect.DeepEqual(got[1].Tags, []string{"edge"}) {
		t.Fatalf("new line did not take the node's saved value: %+v", got[1])
	}
}

// A legacy client that omits relay IDs is matched by endpoint; its omitted
// labels must still resolve against the matched saved line.
func TestUpdateMetadataResolvesLabelsAfterLegacyIDMatching(t *testing.T) {
	repo := &labelNodeRepo{stored: domain.Node{ID: 1, Region: "HK",
		Relays: []domain.RelayLine{{ID: "a", Address: "a.example", Port: 1, Region: "JP", Tags: []string{"cmcc"}}}}}
	svc := &Service{nodes: repo}
	next := &domain.Node{ID: 1, Region: "US", Relays: []domain.RelayLine{{Address: "a.example", Port: 1, RegionUnresolved: true, TagsUnresolved: true}}}
	if err := svc.UpdateMetadata(context.Background(), next); err != nil {
		t.Fatal(err)
	}
	if got := repo.written.Relays[0]; got.ID != "a" || got.Region != "JP" || !reflect.DeepEqual(got.Tags, []string{"cmcc"}) {
		t.Fatalf("legacy save cleared or replaced labels: %+v", got)
	}
}

// ADR 0046: saving the node alone carries its new labels to the lines that
// follow it and to no other, and that is a change of the line set, so members
// are re-planned.
func TestUpdateMetadataCarriesLabelsToFollowingLines(t *testing.T) {
	yes, no := true, false
	stored := []domain.RelayLine{
		{ID: "f", Address: "f.example", Region: "HK", Tags: []string{"old"}, FollowNode: &yes},
		{ID: "s", Address: "s.example", Region: "HK", Tags: []string{"old"}, FollowNode: &no},
	}
	repo := &labelNodeRepo{stored: domain.Node{ID: 1, Region: "HK", Tags: []string{"old"}, Relays: stored}}
	svc := &Service{nodes: repo}
	// The General tab sends no lines at all: the handler passes the stored ones.
	next := &domain.Node{ID: 1, Region: "US", Tags: []string{"new"}, Relays: append([]domain.RelayLine(nil), stored...)}
	if err := svc.UpdateMetadata(context.Background(), next); err != nil {
		t.Fatal(err)
	}
	got := repo.written.Relays
	if got[0].Region != "US" || !reflect.DeepEqual(got[0].Tags, []string{"new"}) {
		t.Fatalf("the following line kept old labels: %+v", got[0])
	}
	if got[1].Region != "HK" || !reflect.DeepEqual(got[1].Tags, []string{"old"}) {
		t.Fatalf("the separate line followed the node: %+v", got[1])
	}
	if !domain.LineSetChanged(stored, got) {
		t.Fatal("members would not be re-planned")
	}
}

// New labels on a node move groups both ways: the one that gains the node needs
// clients there and the one that loses it has clients to take away. Neither may
// wait for the next heal.
func TestUpdateMetadataReplansGroupsThatGainOrLoseTheNode(t *testing.T) {
	yes, no := true, false
	group := func(id int64, tag string) *domain.Group {
		return &domain.Group{ID: id, TagFilter: domain.TagFilter{Tags: []string{tag}}}
	}
	for _, c := range []struct {
		name   string
		relays []domain.RelayLine
		tags   []string
		want   []int64
	}{
		{"gains", []domain.RelayLine{{ID: "f", Address: "f.example", Region: "HK", Tags: []string{"old"}, FollowNode: &yes}}, []string{"old", "new"}, []int64{70, 80}},
		{"gains and loses", []domain.RelayLine{{ID: "f", Address: "f.example", Region: "HK", Tags: []string{"old"}, FollowNode: &yes}}, []string{"new"}, []int64{70, 80}},
		{"only the node's own line", nil, []string{"new"}, []int64{70, 80}},
		{"a separate line", []domain.RelayLine{{ID: "s", Address: "s.example", Region: "HK", Tags: []string{"old"}, FollowNode: &no}}, []string{"old", "new"}, []int64{70, 80}},
		{"address, which node: conditions read", nil, nil, []int64{60, 70}},
		{"nothing changed", []domain.RelayLine{{ID: "f", Address: "f.example", Region: "HK", Tags: []string{"old"}, FollowNode: &yes}}, []string{"old"}, nil},
	} {
		resync := &recreateResyncer{}
		svc := &Service{
			nodes:    &labelNodeRepo{stored: domain.Node{ID: 1, Region: "HK", Tags: []string{"old"}, Relays: c.relays}},
			resyncer: resync,
			groups:   recreateGroupsList{groups: []*domain.Group{group(7, "old"), group(8, "new"), group(9, "other"), group(6, "node:b.example")}},
			users: recreateUsers{byGroup: map[int64][]*domain.User{
				7: {{ID: 70, Enabled: true}}, 8: {{ID: 80, Enabled: true}}, 9: {{ID: 90, Enabled: true}}, 6: {{ID: 60, Enabled: true}},
			}},
		}
		svc.SetBackgroundRunner(func(_ string, fn func(context.Context)) { fn(context.Background()) })
		next := &domain.Node{ID: 1, Region: "HK", Tags: c.tags, Relays: append([]domain.RelayLine(nil), c.relays...)}
		if c.tags == nil {
			next.Tags, next.ServerAddress = []string{"old"}, "b.example"
		}
		if err := svc.UpdateMetadata(context.Background(), next); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got := append([]int64(nil), resync.ids...)
		sort.Slice(got, func(i, j int) bool { return got[i] < got[j] })
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: resynced %v, want %v", c.name, got, c.want)
		}
	}
}
