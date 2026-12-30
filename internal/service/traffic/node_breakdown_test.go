package traffic

import (
	"context"
	"testing"
	"time"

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

// A node's month must not depend on a raw sample from before the month began:
// raw samples are pruned after a week, so from the 8th that baseline is gone
// and the month used to read as the node's whole lifetime. The older part of
// the month comes from the hourly rows, which are kept.
func TestNodeReportForNodesMonthSurvivesTheRawPrune(t *testing.T) {
	now := time.Now().UTC()
	// The service reads the month in the panel's zone, which this test does not
	// set: the margins below (days, not hours) hold in any zone.
	if now.Day() <= 5 {
		t.Skip("the month is younger than the raw window: the hourly part is not used yet")
	}
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	repo := &fakeNodeTrafficRepo{
		// Everything older than a week is pruned: no sample before the month.
		snapshots: []*domain.NodeTrafficSnapshot{
			{NodeID: 1, TotalBytes: 1000, CapturedAt: now.Add(-72 * time.Hour)},
			{NodeID: 1, TotalBytes: 1100, CapturedAt: now},
			// Node 2's server was unreachable for two weeks and is back since an
			// hour ago: no raw sample before the split to start a delta from.
			{NodeID: 2, TotalBytes: 5000, CapturedAt: now.Add(-time.Hour)},
			{NodeID: 2, TotalBytes: 5005, CapturedAt: now},
		},
		hourlyByNode: map[int64][]domain.HourlyTraffic{1: {
			{BucketStart: monthStart.Add(24 * time.Hour), TotalBytes: 40},
			{BucketStart: monthStart.Add(-48 * time.Hour), TotalBytes: 7000}, // last month
		}, 2: {
			{BucketStart: monthStart.Add(24 * time.Hour), TotalBytes: 100},
			{BucketStart: now.Truncate(time.Hour).Add(-time.Hour), TotalBytes: 5},
		}, 3: {
			// No raw sample left at all, and its hours of the month are kept.
			{BucketStart: monthStart.Add(24 * time.Hour), TotalBytes: 60},
		}},
	}
	svc := New(nil, nil, nil, nil, repo, nil, nil)

	all := svc.NodeReportForNodes(context.Background(), []*domain.Node{{ID: 1, LifetimeTotalBytes: 9000}, {ID: 2, LifetimeTotalBytes: 5005}, {ID: 3, LifetimeTotalBytes: 800}, {ID: 4}})
	got := all[1]
	if all[2].PeriodUsedBytes != 105 || all[3].PeriodUsedBytes != 60 || all[4].PeriodUsedBytes != 0 {
		t.Fatalf("months = %d / %d / %d, want 105 (kept hours, not its 5005 lifetime), 60 and 0", all[2].PeriodUsedBytes, all[3].PeriodUsedBytes, all[4].PeriodUsedBytes)
	}

	if got.PeriodUsedBytes != 140 {
		t.Fatalf("month = %d, want 140 (40 from the kept hours + 100 since the last raw sample before them)", got.PeriodUsedBytes)
	}
	if got.PermanentTotalBytes != 9000 {
		t.Fatalf("lifetime = %d", got.PermanentTotalBytes)
	}
}
