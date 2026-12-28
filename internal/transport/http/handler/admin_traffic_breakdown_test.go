package handler

import (
	"testing"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/traffic"
)

// The grouped node rank: a landing and the tunnel lines users reach it by are
// one row ranked by their sum, with the parts underneath. A tunnel line's
// traffic never passes the landing's own listener, so the sum counts nothing
// twice.
func TestGroupNodeRowsByLandingFoldsTunnelLinesUnderTheirLanding(t *testing.T) {
	rows := []nodeTrafficRow{
		{NodeID: 1, DisplayName: "Tokyo", PermanentTotalBytes: 1000, PeriodUsedBytes: 100, TodayUsedBytes: 10},
		{NodeID: 2, DisplayName: "Osaka", PermanentTotalBytes: 9000, PeriodUsedBytes: 250, TodayUsedBytes: 1},
		{NodeID: 11, TunnelLine: true, ParentNodeID: 1, ParentName: "Tokyo", LineName: "广州", PermanentTotalBytes: 500, PeriodUsedBytes: 120, TodayUsedBytes: 5},
		{NodeID: 12, TunnelLine: true, ParentNodeID: 1, ParentName: "Tokyo", LineName: "上海", PermanentTotalBytes: 700, PeriodUsedBytes: 200, TodayUsedBytes: 7},
		{NodeID: 13, TunnelLine: true, ParentNodeID: 404, LineName: "orphan", PeriodUsedBytes: 3},
	}

	got := groupNodeRowsByLanding(rows)

	if len(got) != 3 {
		t.Fatalf("rows = %d, want 3 (two landings and the line whose landing is gone)", len(got))
	}
	var tokyo, osaka *nodeTrafficRow
	for i := range got {
		switch got[i].NodeID {
		case 1:
			tokyo = &got[i]
		case 2:
			osaka = &got[i]
		}
	}
	if tokyo == nil || osaka == nil {
		t.Fatalf("landings missing from %+v", got)
	}
	if tokyo.PeriodUsedBytes != 420 || tokyo.TodayUsedBytes != 22 || tokyo.PermanentTotalBytes != 2200 {
		t.Fatalf("Tokyo totals = %d/%d/%d, want 420/22/2200 (own + both lines)", tokyo.PeriodUsedBytes, tokyo.TodayUsedBytes, tokyo.PermanentTotalBytes)
	}
	if tokyo.Own == nil || tokyo.Own.PeriodUsedBytes != 100 || tokyo.Own.TodayUsedBytes != 10 || tokyo.Own.PermanentTotalBytes != 1000 {
		t.Fatalf("Tokyo own = %+v, want its own listener's 100/10/1000", tokyo.Own)
	}
	if len(tokyo.Lines) != 2 || tokyo.Lines[0].NodeID != 12 || tokyo.Lines[1].NodeID != 11 {
		t.Fatalf("Tokyo lines = %+v, want 上海 (200) then 广州 (120)", tokyo.Lines)
	}
	// A landing with no tunnel line is just itself: no parts to expand.
	if osaka.Own != nil || len(osaka.Lines) != 0 || osaka.PeriodUsedBytes != 250 {
		t.Fatalf("Osaka = %+v, want an ungrouped row", *osaka)
	}
}

// A server's traffic is its listeners' summed, hidden tunnel listeners
// included (they are on the entry server), separators never.
func TestServerTrafficRowsSumListenersPerServer(t *testing.T) {
	nodes := []*domain.Node{
		{ID: 1, PanelID: 10},
		{ID: 2, PanelID: 10},
		{ID: 3, PanelID: 20},
		{ID: 4, PanelID: 10, ParentNodeID: 3, ParentLineID: "l1"}, // tunnel listener on server 10 for a landing on 20
	}
	reports := map[int64]*traffic.NodeReport{
		1: {PermanentTotalBytes: 100, PeriodUsedBytes: 10, TodayUsedBytes: 1},
		2: {PermanentTotalBytes: 200, PeriodUsedBytes: 20, TodayUsedBytes: 2},
		3: {PermanentTotalBytes: 400, PeriodUsedBytes: 40, TodayUsedBytes: 4},
		4: {PermanentTotalBytes: 800, PeriodUsedBytes: 80, TodayUsedBytes: 8},
	}
	names := map[int64]string{10: "entry", 20: "landing", 30: "idle"}

	got := serverTrafficRows(nodes, reports, names)

	if len(got) != 3 || got[0].PanelID != 10 || got[1].PanelID != 20 || got[2].PanelID != 30 {
		t.Fatalf("rows = %+v, want servers 10, 20, 30 by period usage", got)
	}
	if got[0].PeriodUsedBytes != 110 || got[0].TodayUsedBytes != 11 || got[0].PermanentTotalBytes != 1100 {
		t.Fatalf("server 10 = %+v, want 110/11/1100 (nodes 1, 2 and the tunnel listener)", got[0])
	}
	if got[0].NodesCount != 2 || got[0].LinesCount != 1 {
		t.Fatalf("server 10 counts = %d nodes / %d lines, want 2 / 1", got[0].NodesCount, got[0].LinesCount)
	}
	if got[2].Name != "idle" || got[2].PeriodUsedBytes != 0 {
		t.Fatalf("server 30 = %+v, want the idle server listed with zero", got[2])
	}
}

func TestBreakdownGroupsByNodeAndByServer(t *testing.T) {
	nodes := []*domain.Node{
		{ID: 1, PanelID: 10, DisplayName: "Tokyo", Relays: []domain.RelayLine{{ID: "l1", Name: "广州"}}},
		{ID: 2, PanelID: 20, DisplayName: "Osaka"},
		{ID: 4, PanelID: 20, ParentNodeID: 1, ParentLineID: "l1"},
	}
	names := map[int64]string{10: "landing", 20: "entry"}

	groups, labels := breakdownGroups("node", nodes, names)
	if len(groups) != 3 {
		t.Fatalf("node groups = %+v, want one per listener", groups)
	}
	if l := labels[4]; l.Name != "Tokyo · 广州" || !l.TunnelLine {
		t.Fatalf("tunnel listener label = %+v, want the landing and line names", l)
	}
	if l := labels[1]; l.Name != "Tokyo" || l.PanelName != "landing" {
		t.Fatalf("node label = %+v", l)
	}

	groups, labels = breakdownGroups("server", nodes, names)
	if len(groups) != 2 {
		t.Fatalf("server groups = %+v, want one per server", groups)
	}
	byKey := map[int64][]int64{}
	for _, g := range groups {
		byKey[g.Key] = g.NodeIDs
	}
	if len(byKey[10]) != 1 || len(byKey[20]) != 2 {
		t.Fatalf("server groups = %v, want server 10: node 1; server 20: node 2 and the tunnel listener", byKey)
	}
	if labels[20].Name != "entry" {
		t.Fatalf("server label = %+v", labels[20])
	}
}

// The grouping happens before the cut: a landing whose own listener is quiet
// but whose tunnel lines are busy must rank by the sum, and must not lose its
// lines to the limit.
func TestRankNodeRowsGroupsBeforeTheCut(t *testing.T) {
	rows := []nodeTrafficRow{
		{NodeID: 1, DisplayName: "quiet landing", PeriodUsedBytes: 1},
		{NodeID: 2, DisplayName: "busy", PeriodUsedBytes: 100},
		{NodeID: 3, DisplayName: "middle", PeriodUsedBytes: 50},
		{NodeID: 11, TunnelLine: true, ParentNodeID: 1, PeriodUsedBytes: 500},
	}
	got := rankNodeRows(rows, true, 2)
	if len(got) != 2 || got[0].NodeID != 1 || got[0].PeriodUsedBytes != 501 || len(got[0].Lines) != 1 || got[1].NodeID != 2 {
		t.Fatalf("grouped top 2 = %+v, want the landing (501, with its line) then busy", got)
	}
	// Ungrouped, every listener is a row and the line ranks by itself.
	flat := rankNodeRows(rows, false, 2)
	if len(flat) != 2 || flat[0].NodeID != 11 || flat[1].NodeID != 2 {
		t.Fatalf("flat top 2 = %+v, want the line then busy", flat)
	}
}

// Hour buckets over a long range, times a series per node, is a response of
// hundreds of thousands of items; the page never asks for it, so the endpoint
// refuses it.
func TestBreakdownWindowAllowed(t *testing.T) {
	day := func(s string) time.Time {
		d, err := time.Parse("2006-01-02", s)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if err := breakdownWindowAllowed(traffic.HistoryHour, day("2026-05-01"), day("2026-05-07")); err != nil {
		t.Fatalf("7 days by hour refused: %v", err)
	}
	if err := breakdownWindowAllowed(traffic.HistoryHour, day("2026-05-01"), day("2026-05-08")); err == nil {
		t.Fatal("8 days by hour allowed")
	}
	if err := breakdownWindowAllowed(traffic.HistoryDay, day("2026-01-01"), day("2026-12-31")); err != nil {
		t.Fatalf("a year by day refused: %v", err)
	}
}
