package traffic

import (
	"context"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

func nodeHour(at string, total int64) domain.HourlyTraffic { return hbucket(at, 0, total) }

// A server's chart is the sum of its own listeners' hours and nothing else.
func TestNodesHistoryForSetSumsOnlyTheGivenNodes(t *testing.T) {
	repo := &fakeNodeTrafficRepo{hourlyByNode: map[int64][]domain.HourlyTraffic{
		1: {nodeHour("2026-05-10 12:00", 100)},
		2: {nodeHour("2026-05-10 12:00", 30), nodeHour("2026-05-11 12:00", 5)},
		3: {nodeHour("2026-05-10 12:00", 9000)},
	}}
	svc := New(nil, nil, nil, nil, repo, nil, nil)

	rep, err := svc.NodesHistoryForSet(context.Background(), []int64{1, 2}, HistoryDay, day("2026-05-10"), day("2026-05-11"))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Items) != 2 || rep.Items[0].TotalBytes != 130 || rep.Items[1].TotalBytes != 5 {
		t.Fatalf("items = %+v, want 130 then 5", rep.Items)
	}
}

// The split chart: the busiest groups each get a series, everything else —
// the groups past the limit AND hours of nodes that belong to no group (a
// deleted node's history) — is one "other" series, so the series always add up
// to the all-nodes total.
func TestNodesBreakdownHistoryRanksGroupsAndFoldsTheRestIntoOther(t *testing.T) {
	repo := &fakeNodeTrafficRepo{hourlyByNode: map[int64][]domain.HourlyTraffic{
		1:  {nodeHour("2026-05-10 12:00", 100)},
		2:  {nodeHour("2026-05-10 12:00", 30), nodeHour("2026-05-11 12:00", 5)},
		3:  {nodeHour("2026-05-10 12:00", 9000)},
		4:  {nodeHour("2026-05-11 12:00", 7)},
		99: {nodeHour("2026-05-10 12:00", 11)}, // in no group
	}}
	svc := New(nil, nil, nil, nil, repo, nil, nil)
	groups := []HistoryGroup{
		{Key: 10, NodeIDs: []int64{1, 2}}, // 135
		{Key: 20, NodeIDs: []int64{3}},    // 9000
		{Key: 30, NodeIDs: []int64{4}},    // 7
		{Key: 40, NodeIDs: []int64{5}},    // idle
	}

	rep, err := svc.NodesBreakdownHistory(context.Background(), groups, 2, HistoryDay, day("2026-05-10"), day("2026-05-11"))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Series) != 2 || rep.Series[0].Key != 20 || rep.Series[1].Key != 10 {
		t.Fatalf("series = %+v, want group 20 then group 10", rep.Series)
	}
	if rep.Series[0].TotalBytes != 9000 || rep.Series[1].TotalBytes != 135 {
		t.Fatalf("series totals = %d, %d; want 9000, 135", rep.Series[0].TotalBytes, rep.Series[1].TotalBytes)
	}
	if got := rep.Series[1].Items; len(got) != 2 || got[0].TotalBytes != 130 || got[1].TotalBytes != 5 {
		t.Fatalf("group 10 items = %+v, want 130 then 5", got)
	}
	if rep.OtherTotalBytes != 18 || len(rep.Other) != 2 || rep.Other[0].TotalBytes != 11 || rep.Other[1].TotalBytes != 7 {
		t.Fatalf("other = %d %+v, want 18: 11 (ungrouped node) then 7 (group past the limit)", rep.OtherTotalBytes, rep.Other)
	}
}

// With room for every busy group nothing is left over, and an idle group is
// not drawn as an empty series.
func TestNodesBreakdownHistoryOmitsIdleGroups(t *testing.T) {
	repo := &fakeNodeTrafficRepo{hourlyByNode: map[int64][]domain.HourlyTraffic{
		1: {nodeHour("2026-05-10 12:00", 100)},
	}}
	svc := New(nil, nil, nil, nil, repo, nil, nil)
	rep, err := svc.NodesBreakdownHistory(context.Background(),
		[]HistoryGroup{{Key: 10, NodeIDs: []int64{1}}, {Key: 40, NodeIDs: []int64{5}}}, 8, HistoryDay, day("2026-05-10"), day("2026-05-10"))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Series) != 1 || rep.Series[0].Key != 10 || rep.OtherTotalBytes != 0 {
		t.Fatalf("series = %+v other = %d, want only group 10 and no other", rep.Series, rep.OtherTotalBytes)
	}
}
