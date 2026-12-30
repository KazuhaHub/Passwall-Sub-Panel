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

	got := groupNodeRowsByLanding(rows, nil)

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

	got := serverTrafficRows(nodes, reports, names, nil, forwardUsage{})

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
	got := rankNodeRows(rows, nil, true, 2)
	if len(got) != 2 || got[0].NodeID != 1 || got[0].PeriodUsedBytes != 501 || len(got[0].Lines) != 1 || got[1].NodeID != 2 {
		t.Fatalf("grouped top 2 = %+v, want the landing (501, with its line) then busy", got)
	}
	// Ungrouped, every listener is a row and the line ranks by itself.
	flat := rankNodeRows(rows, nil, false, 2)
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

// A managed forward is measured on its entry server, so it can be shown as a
// line of its landing. Only a line that is still a managed forward of that node
// and has a counter row is one; a tunnel line (its listener is a row already)
// and an external entry (nothing measures it) are not.
func TestForwardLinesByLanding(t *testing.T) {
	nodes := []*domain.Node{
		{ID: 1, PanelID: 10, Relays: []domain.RelayLine{
			{ID: "a", Name: "via 广州", EntryPanelID: 20},
			{ID: "b", Address: "b.example.com", EntryPanelID: 30},
			{ID: "t", Name: "tunnel", EntryPanelID: 20, Mode: domain.RelayModeTunnel},
			{ID: "x", Name: "external"},
			{ID: "new", Name: "never confirmed", EntryPanelID: 20},
		}},
		{ID: 2, PanelID: 10},
	}
	usage := forwardUsage{
		rows: []domain.TransitForward{
			{ID: 101, NodeID: 1, RelayID: "a", UpBytes: 400, DownBytes: 600},
			{ID: 102, NodeID: 1, RelayID: "b", UpBytes: 1, DownBytes: 2},
			{ID: 103, NodeID: 1, RelayID: "deleted-line", UpBytes: 9, DownBytes: 9},
			{ID: 104, NodeID: 1, RelayID: "t", UpBytes: 9, DownBytes: 9},
		},
		// 101 was moved from entry 30 to 20 this month: the line's figure is both.
		today: []domain.ForwardTrafficSum{{ForwardID: 101, EntryPanelID: 20, TotalBytes: 10}},
		month: []domain.ForwardTrafficSum{{ForwardID: 101, EntryPanelID: 20, TotalBytes: 60}, {ForwardID: 101, EntryPanelID: 30, TotalBytes: 40}, {ForwardID: 102, EntryPanelID: 30, TotalBytes: 3}},
	}

	got := forwardLinesByLanding(nodes, usage, map[int64]string{20: "广州入口"})

	lines := got[1]
	if len(got) != 1 || len(lines) != 2 {
		t.Fatalf("got %+v, want two forward lines under node 1 only", got)
	}
	if lines[0].LineID != "a" || lines[0].LineName != "via 广州" || lines[0].EntryPanelID != 20 || lines[0].EntryPanelName != "广州入口" ||
		lines[0].PermanentTotalBytes != 1000 || lines[0].PeriodUsedBytes != 100 || lines[0].TodayUsedBytes != 10 {
		t.Fatalf("first line = %+v", lines[0])
	}
	if lines[1].LineID != "b" || lines[1].LineName != "b.example.com" || lines[1].EntryPanelName != "" || lines[1].PeriodUsedBytes != 3 {
		t.Fatalf("second line = %+v", lines[1])
	}
}

// With forward lines known, the landing's own listener splits into them and
// what is left (direct use, external and CDN lines). The landing's total is
// still its listener plus its tunnel lines: a forward's bytes ARE the
// listener's, so adding them would count them twice. What is left never goes
// below zero: the entry counts the bytes on the wire, the landing the payload.
func TestGroupNodeRowsByLandingSplitsTheListenerByForwardLine(t *testing.T) {
	rows := []nodeTrafficRow{
		{NodeID: 1, PermanentTotalBytes: 1000, PeriodUsedBytes: 100, TodayUsedBytes: 10},
		{NodeID: 11, TunnelLine: true, ParentNodeID: 1, PermanentTotalBytes: 500, PeriodUsedBytes: 50, TodayUsedBytes: 5},
		{NodeID: 2, PermanentTotalBytes: 80, PeriodUsedBytes: 8, TodayUsedBytes: 1},
	}
	forwards := map[int64][]forwardTrafficRow{
		1: {{LineID: "a", nodeTrafficFigures: nodeTrafficFigures{PermanentTotalBytes: 300, PeriodUsedBytes: 30, TodayUsedBytes: 12}}},
		2: {{LineID: "b", nodeTrafficFigures: nodeTrafficFigures{PermanentTotalBytes: 10, PeriodUsedBytes: 1}}},
	}

	got := groupNodeRowsByLanding(rows, forwards)

	if len(got) != 2 {
		t.Fatalf("rows = %+v", got)
	}
	one, two := got[0], got[1]
	if one.PeriodUsedBytes != 150 || one.PermanentTotalBytes != 1500 || one.TodayUsedBytes != 15 {
		t.Fatalf("node 1 totals = %+v, want listener + tunnel line, forwards not added", one)
	}
	if one.Own == nil || one.Own.PeriodUsedBytes != 100 || len(one.Forwards) != 1 || len(one.Lines) != 1 {
		t.Fatalf("node 1 parts = %+v", one)
	}
	if one.Direct == nil || one.Direct.PermanentTotalBytes != 700 || one.Direct.PeriodUsedBytes != 70 || one.Direct.TodayUsedBytes != 0 {
		t.Fatalf("node 1 direct = %+v, want 700/70/0 (today clamped: 10 - 12)", one.Direct)
	}
	// A landing with forward lines and no tunnel line is expandable too.
	if two.Own == nil || two.Direct == nil || two.Direct.PeriodUsedBytes != 7 || len(two.Forwards) != 1 || two.PeriodUsedBytes != 8 {
		t.Fatalf("node 2 = %+v", two)
	}
}

// What an entry server forwards is shown beside its own traffic, never inside
// it: those bytes are already counted on the landing's server.
func TestServerTrafficRowsCarryWhatTheServerForwards(t *testing.T) {
	nodes := []*domain.Node{{ID: 1, PanelID: 10}}
	reports := map[int64]*traffic.NodeReport{1: {NodeID: 1, PermanentTotalBytes: 1000, PeriodUsedBytes: 100, TodayUsedBytes: 10}}
	forwards := map[int64][]forwardTrafficRow{1: {
		{LineID: "a", EntryPanelID: 20},
		{LineID: "b", EntryPanelID: 20},
		{LineID: "gone", EntryPanelID: 99},
	}}
	// Booked by the entry that relayed them: line 7 has since moved to entry 20,
	// and what entry 10 relayed for it before stays entry 10's.
	usage := forwardUsage{
		month: []domain.ForwardTrafficSum{{ForwardID: 5, EntryPanelID: 20, TotalBytes: 30}, {ForwardID: 7, EntryPanelID: 20, TotalBytes: 10}, {ForwardID: 7, EntryPanelID: 10, TotalBytes: 2}, {ForwardID: 9, EntryPanelID: 99, TotalBytes: 5}},
		today: []domain.ForwardTrafficSum{{ForwardID: 5, EntryPanelID: 20, TotalBytes: 4}},
	}

	got := serverTrafficRows(nodes, reports, map[int64]string{10: "landing", 20: "entry"}, forwards, usage)

	if len(got) != 2 {
		t.Fatalf("rows = %+v, want the two known servers (a forward's deleted entry is no row)", got)
	}
	landing, entry := got[0], got[1]
	if landing.PanelID != 10 || landing.PeriodUsedBytes != 100 || landing.ForwardsCount != 0 || landing.Forwarded.PeriodUsedBytes != 2 {
		t.Fatalf("landing = %+v, want its own 100 and the 2 it relayed before the line moved", landing)
	}
	if entry.PanelID != 20 || entry.PeriodUsedBytes != 0 || entry.ForwardsCount != 2 ||
		entry.Forwarded.PeriodUsedBytes != 40 || entry.Forwarded.TodayUsedBytes != 4 {
		t.Fatalf("entry = %+v, want 2 forwards carrying 40/4 outside its own zeros", entry)
	}
}
