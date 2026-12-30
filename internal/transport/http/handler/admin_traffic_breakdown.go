package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/paneltz"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/traffic"
)

// The views that cut node traffic another way than one node at a time: per
// server, a landing with its tunnel lines, and the trend split into its
// busiest series.
//
// One definition holds for all of them, because it is the only one the data
// supports: a listener's traffic is what users sent through THAT listener.
// So a server's traffic is its listeners' — a tunnel line counts on the entry
// server that runs its hidden listener, and a line that is merely forwarded
// (直接转发, an external entry, a CDN) is indistinguishable from direct use of
// the landing's listener and counts there. Nothing is counted twice, and a
// server that only relays (forwards, or is a tunnel's exit) has none of what
// it relays in its own figures.
//
// A managed forward (the entry is a Passwall Node server) is the one forwarded
// line that IS measured: its entry reports the bytes it relayed. That figure is
// a second reading of bytes the landing's listener already counted, so it is
// only ever shown as a part of that listener or beside a server's own figures
// (what the server forwarded), never added to a total. The two readings differ
// a little: the entry counts bytes on the wire, handshakes and refused
// connections included, the landing counts the payload. An external entry and
// a CDN line stay unmeasured. The pages say all this next to the figures.

// nodeTrafficFigures are the three figures every traffic row carries.
type nodeTrafficFigures struct {
	PermanentTotalBytes int64 `json:"permanent_total_bytes"`
	PeriodUsedBytes     int64 `json:"period_used_bytes"`
	TodayUsedBytes      int64 `json:"today_used_bytes"`
}

// forwardTrafficRow is one managed forward line of a landing, as measured on
// its entry server.
type forwardTrafficRow struct {
	LineID         string `json:"line_id"`
	LineName       string `json:"line_name"`
	EntryPanelID   int64  `json:"entry_panel_id"`
	EntryPanelName string `json:"entry_panel_name"`
	nodeTrafficFigures
}

// forwardUsage is what the entries relayed: the counter row of each forward
// (its lifetime totals) and its bytes since today's and this month's start.
type forwardUsage struct {
	rows         []domain.TransitForward
	today, month []domain.ForwardTrafficSum
}

// byForward and byEntry total the sums per line and per entry server. A line
// whose entry was changed has a sum per entry: the line's figure is all of
// them, and each entry keeps what it relayed itself.
func byForward(sums []domain.ForwardTrafficSum) map[int64]int64 {
	out := make(map[int64]int64, len(sums))
	for _, s := range sums {
		out[s.ForwardID] += s.TotalBytes
	}
	return out
}

func byEntry(sums []domain.ForwardTrafficSum) map[int64]int64 {
	out := make(map[int64]int64, len(sums))
	for _, s := range sums {
		out[s.EntryPanelID] += s.TotalBytes
	}
	return out
}

// forwardUsage reads the forward counters of the given nodes' managed lines.
// Today and this month start in the panel's zone, like a listener's.
func (h *AdminTrafficHandler) forwardUsage(ctx context.Context, nodes []*domain.Node) (forwardUsage, error) {
	var usage forwardUsage
	if h.forwards == nil {
		return usage, nil
	}
	var ids []int64
	for _, n := range nodes {
		for _, line := range n.Relays {
			if line.Managed() {
				ids = append(ids, n.ID)
				break
			}
		}
	}
	var err error
	if len(ids) > 0 {
		if usage.rows, err = h.forwards.ListByNodes(ctx, ids); err != nil {
			return usage, err
		}
	}
	// The sums are read even with no managed line left: what an entry relayed
	// this month for a line since deleted is still what it relayed.
	now := time.Now().In(paneltz.Location(ctx, h.settings))
	if usage.today, err = h.forwards.SumForwardTrafficSince(ctx, time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())); err != nil {
		return usage, err
	}
	if usage.month, err = h.forwards.SumForwardTrafficSince(ctx, time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())); err != nil {
		return usage, err
	}
	return usage, nil
}

// forwardLinesByLanding turns the counters into each landing's forward lines,
// busiest this month first. A counter row whose line is gone, or is no longer a
// managed forward (it became a tunnel line), is not a line; a managed line
// without a counter row (never synced) is left out rather than shown as zero.
func forwardLinesByLanding(nodes []*domain.Node, usage forwardUsage, panelNames map[int64]string) map[int64][]forwardTrafficRow {
	type lineKey struct {
		node  int64
		relay string
	}
	counters := make(map[lineKey]domain.TransitForward, len(usage.rows))
	for _, row := range usage.rows {
		counters[lineKey{row.NodeID, row.RelayID}] = row
	}
	today, month := byForward(usage.today), byForward(usage.month)
	out := map[int64][]forwardTrafficRow{}
	for _, n := range nodes {
		if n.IsTunnelChild() {
			continue
		}
		for _, line := range n.Relays {
			counter, counted := counters[lineKey{n.ID, line.ID}]
			if !line.Managed() || !counted {
				continue
			}
			out[n.ID] = append(out[n.ID], forwardTrafficRow{
				LineID: line.ID, LineName: firstNonEmptyText(line.Name, line.Address, line.ID),
				EntryPanelID: line.EntryPanelID, EntryPanelName: panelNames[line.EntryPanelID],
				nodeTrafficFigures: nodeTrafficFigures{
					PermanentTotalBytes: counter.UpBytes + counter.DownBytes,
					PeriodUsedBytes:     month[counter.ID],
					TodayUsedBytes:      today[counter.ID],
				},
			})
		}
		lines := out[n.ID]
		sort.SliceStable(lines, func(a, b int) bool { return lines[a].PeriodUsedBytes > lines[b].PeriodUsedBytes })
	}
	return out
}

// groupNodeRowsByLanding folds each tunnel line's row under its landing's. The
// landing's figures become the sum (what users of that node used, however they
// reached it), Own keeps its own listener's, Lines the tunnel lines' busiest
// first. forwards are each landing's measured forward lines: they split Own
// into themselves and Direct (what is left, never below zero) and add nothing
// to the sum. A landing with neither kind of line is left as it is, and a
// tunnel line whose landing is not among the rows stays a row of its own rather
// than vanish.
func groupNodeRowsByLanding(rows []nodeTrafficRow, forwards map[int64][]forwardTrafficRow) []nodeTrafficRow {
	lines := map[int64][]nodeTrafficRow{}
	landings := map[int64]bool{}
	for _, r := range rows {
		if !r.TunnelLine {
			landings[r.NodeID] = true
		}
	}
	out := make([]nodeTrafficRow, 0, len(rows))
	for _, r := range rows {
		if r.TunnelLine && landings[r.ParentNodeID] {
			lines[r.ParentNodeID] = append(lines[r.ParentNodeID], r)
			continue
		}
		out = append(out, r)
	}
	for i := range out {
		mine, forwarded := lines[out[i].NodeID], forwards[out[i].NodeID]
		if out[i].TunnelLine || len(mine)+len(forwarded) == 0 {
			continue
		}
		sort.SliceStable(mine, func(a, b int) bool { return mine[a].PeriodUsedBytes > mine[b].PeriodUsedBytes })
		out[i].Own = &nodeTrafficFigures{
			PermanentTotalBytes: out[i].PermanentTotalBytes,
			PeriodUsedBytes:     out[i].PeriodUsedBytes,
			TodayUsedBytes:      out[i].TodayUsedBytes,
		}
		for _, l := range mine {
			out[i].PermanentTotalBytes += l.PermanentTotalBytes
			out[i].PeriodUsedBytes += l.PeriodUsedBytes
			out[i].TodayUsedBytes += l.TodayUsedBytes
		}
		out[i].Lines = mine
		if len(forwarded) > 0 {
			direct := *out[i].Own
			for _, f := range forwarded {
				direct.PermanentTotalBytes -= f.PermanentTotalBytes
				direct.PeriodUsedBytes -= f.PeriodUsedBytes
				direct.TodayUsedBytes -= f.TodayUsedBytes
			}
			direct.PermanentTotalBytes = max(direct.PermanentTotalBytes, 0)
			direct.PeriodUsedBytes = max(direct.PeriodUsedBytes, 0)
			direct.TodayUsedBytes = max(direct.TodayUsedBytes, 0)
			out[i].Forwards, out[i].Direct = forwarded, &direct
		}
	}
	return out
}

// rankNodeRows orders the node rows busiest this month first and keeps the top
// n. With grouped, tunnel lines are folded under their landings BEFORE the cut,
// so a landing ranks by everything its users used and its lines cannot be cut
// away from it; without, every listener is a row of its own (the endpoint's
// shape before grouping existed, kept for API callers).
func rankNodeRows(rows []nodeTrafficRow, forwards map[int64][]forwardTrafficRow, grouped bool, n int) []nodeTrafficRow {
	if grouped {
		rows = groupNodeRowsByLanding(rows, forwards)
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].PeriodUsedBytes > rows[j].PeriodUsedBytes })
	if len(rows) > n {
		rows = rows[:n]
	}
	return rows
}

// breakdownHourMaxDays is the longest range the split may be read by the hour:
// the page offers hour buckets up to 7 days. Past it the response is
// series x hours items (a hundred series over a year is ~880k) built in memory
// behind limit+2 queries, which no view draws.
const breakdownHourMaxDays = 7

func breakdownWindowAllowed(period traffic.HistoryPeriod, since, until time.Time) error {
	if period == traffic.HistoryHour && until.Sub(since) >= breakdownHourMaxDays*24*time.Hour {
		return fmt.Errorf("hourly breakdown is limited to %d days", breakdownHourMaxDays)
	}
	return nil
}

type serverTrafficRow struct {
	PanelID int64  `json:"panel_id"`
	Name    string `json:"name"`
	// NodesCount is the server's own nodes, LinesCount the tunnel lines of other
	// nodes it is the entry of. Both are listeners here and both are in the sum.
	NodesCount int `json:"nodes_count"`
	LinesCount int `json:"lines_count"`
	nodeTrafficFigures
	// ForwardsCount is the forward lines of other servers' nodes this server is
	// now the entry of, Forwarded what it relayed for forward lines this month
	// and today (a line since moved or deleted included). Those bytes are in the
	// landing servers' figures already, so they are beside this server's own,
	// never in them. There is no all-time figure: a line's lifetime total is not
	// kept per entry.
	ForwardsCount int              `json:"forwards_count"`
	Forwarded     forwardedFigures `json:"forwarded"`
}

type forwardedFigures struct {
	PeriodUsedBytes int64 `json:"period_used_bytes"`
	TodayUsedBytes  int64 `json:"today_used_bytes"`
}

// serverTrafficRows sums the node reports per server, busiest this month
// first. Every server in names gets a row, an idle one with zeros: the page
// lists servers, and a missing row would read as "not a server".
func serverTrafficRows(nodes []*domain.Node, reports map[int64]*traffic.NodeReport, names map[int64]string, forwards map[int64][]forwardTrafficRow, usage forwardUsage) []serverTrafficRow {
	byPanel := map[int64]*serverTrafficRow{}
	row := func(id int64) *serverTrafficRow {
		r := byPanel[id]
		if r == nil {
			r = &serverTrafficRow{PanelID: id, Name: names[id]}
			byPanel[id] = r
		}
		return r
	}
	for id := range names {
		row(id)
	}
	for _, n := range nodes {
		if n.IsSeparator() || n.PanelID == 0 {
			continue
		}
		r := row(n.PanelID)
		if n.IsTunnelChild() {
			r.LinesCount++
		} else {
			r.NodesCount++
		}
		if rep := reports[n.ID]; rep != nil {
			r.PermanentTotalBytes += rep.PermanentTotalBytes
			r.PeriodUsedBytes += rep.PeriodUsedBytes
			r.TodayUsedBytes += rep.TodayUsedBytes
		}
	}
	for _, lines := range forwards {
		for _, f := range lines {
			// An entry that is no longer a server gets no row of its own.
			if _, known := names[f.EntryPanelID]; !known {
				continue
			}
			row(f.EntryPanelID).ForwardsCount++
		}
	}
	for id, bytes := range byEntry(usage.month) {
		if _, known := names[id]; known {
			row(id).Forwarded.PeriodUsedBytes = bytes
		}
	}
	for id, bytes := range byEntry(usage.today) {
		if _, known := names[id]; known {
			row(id).Forwarded.TodayUsedBytes = bytes
		}
	}
	out := make([]serverTrafficRow, 0, len(byPanel))
	for _, r := range byPanel {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PeriodUsedBytes != out[j].PeriodUsedBytes {
			return out[i].PeriodUsedBytes > out[j].PeriodUsedBytes
		}
		return out[i].PanelID < out[j].PanelID
	})
	return out
}

// panelNames is loadPanelNames that reports a failed read instead of swallowing
// it. These views name their rows and series by server, and ServersTop's rows
// exist by this map: a failed read must be an error, not a list with the idle
// servers missing and the rest unnamed.
func (h *AdminTrafficHandler) panelNames(c *gin.Context) (map[int64]string, error) {
	names := map[int64]string{}
	if h.panels == nil {
		return names, nil
	}
	panels, err := h.panels.List(c.Request.Context())
	if err != nil {
		return nil, err
	}
	for _, p := range panels {
		names[p.ID] = p.Name
	}
	return names, nil
}

// ServersTop returns every server's traffic, busiest this month first. There
// is no limit: the list is the servers, a handful to a few dozen.
func (h *AdminTrafficHandler) ServersTop(c *gin.Context) {
	nodes, err := h.nodes.List(c.Request.Context())
	if err != nil {
		respondError(c, err)
		return
	}
	real := make([]*domain.Node, 0, len(nodes))
	for _, n := range nodes {
		if !n.IsSeparator() {
			real = append(real, n)
		}
	}
	names, err := h.panelNames(c)
	if err != nil {
		respondError(c, err)
		return
	}
	usage, err := h.forwardUsage(c.Request.Context(), real)
	if err != nil {
		respondError(c, err)
		return
	}
	reports := h.traffic.NodeReportForNodes(c.Request.Context(), real)
	c.JSON(http.StatusOK, gin.H{"items": serverTrafficRows(real, reports, names, forwardLinesByLanding(real, usage, names), usage)})
}

// ServersHistory is one server's traffic over time: its listeners' hours
// summed. panel_id is required — every server together is the all-nodes
// history, which /traffic/nodes/history already answers.
func (h *AdminTrafficHandler) ServersHistory(c *gin.Context) {
	period, since, until, err := parseTrafficHistoryQuery(c, paneltz.Location(c.Request.Context(), h.settings))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	panelID, err := strconv.ParseInt(c.Query("panel_id"), 10, 64)
	if err != nil || panelID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid panel_id"})
		return
	}
	nodes, err := h.nodes.List(c.Request.Context())
	if err != nil {
		respondError(c, err)
		return
	}
	var ids []int64
	for _, n := range nodes {
		if !n.IsSeparator() && n.PanelID == panelID {
			ids = append(ids, n.ID)
		}
	}
	report, err := h.traffic.NodesHistoryForSet(c.Request.Context(), ids, period, since, until)
	if err != nil {
		if errors.Is(err, domain.ErrValidation) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"scope":       "server",
		"panel_id":    panelID,
		"period":      report.Period,
		"since":       report.Since,
		"until":       report.Until,
		"nodes_count": len(ids),
		"items":       historyItems(report.Items),
	})
}

// breakdownLabel names one series of the split chart.
type breakdownLabel struct {
	Name       string
	PanelName  string
	TunnelLine bool
}

// breakdownGroups turns the node list into the split chart's candidate series:
// one per listener (a tunnel line's hidden listener named "<landing> · <line>",
// as the rank words it) or one per server.
func breakdownGroups(by string, nodes []*domain.Node, panelNames map[int64]string) ([]traffic.HistoryGroup, map[int64]breakdownLabel) {
	labels := map[int64]breakdownLabel{}
	if by == "server" {
		byPanel := map[int64][]int64{}
		order := []int64{}
		for _, n := range nodes {
			if n.IsSeparator() || n.PanelID == 0 {
				continue
			}
			if _, seen := byPanel[n.PanelID]; !seen {
				order = append(order, n.PanelID)
			}
			byPanel[n.PanelID] = append(byPanel[n.PanelID], n.ID)
		}
		groups := make([]traffic.HistoryGroup, 0, len(order))
		for _, id := range order {
			groups = append(groups, traffic.HistoryGroup{Key: id, NodeIDs: byPanel[id]})
			labels[id] = breakdownLabel{Name: panelNames[id]}
		}
		return groups, labels
	}
	byID := make(map[int64]*domain.Node, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	groups := make([]traffic.HistoryGroup, 0, len(nodes))
	for _, n := range nodes {
		if n.IsSeparator() {
			continue
		}
		label := breakdownLabel{Name: n.DisplayName, PanelName: panelNames[n.PanelID]}
		if n.IsTunnelChild() {
			label.TunnelLine = true
			label.Name = n.ParentLineID
			if parent := byID[n.ParentNodeID]; parent != nil {
				line := n.ParentLineID
				for _, l := range parent.Relays {
					if l.ID == n.ParentLineID {
						line = firstNonEmptyText(l.Name, l.Address, l.ID)
					}
				}
				label.Name = parent.DisplayName + " · " + line
			}
		}
		groups = append(groups, traffic.HistoryGroup{Key: n.ID, NodeIDs: []int64{n.ID}})
		labels[n.ID] = label
	}
	return groups, labels
}

// breakdownMaxSeries caps how many series one read may ask for. The split
// chart draws 8; the servers list asks for every server's sparkline in one
// call, so the cap is "more servers than a panel has", and it bounds the
// queries one request can cost (one per series).
const breakdownMaxSeries = 100

type breakdownSeries struct {
	ID         int64                `json:"id"`
	Name       string               `json:"name"`
	PanelName  string               `json:"panel_name,omitempty"`
	TunnelLine bool                 `json:"tunnel_line,omitempty"`
	TotalBytes int64                `json:"total_bytes"`
	Items      []trafficHistoryItem `json:"items"`
}

// Breakdown is the node traffic trend split by=node or by=server into its
// busiest series plus "other", which always add up to the all-nodes trend.
func (h *AdminTrafficHandler) Breakdown(c *gin.Context) {
	period, since, until, err := parseTrafficHistoryQuery(c, paneltz.Location(c.Request.Context(), h.settings))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := breakdownWindowAllowed(period, since, until); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	by := c.DefaultQuery("by", "node")
	if by != "node" && by != "server" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "by must be node or server"})
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "8"))
	if limit <= 0 {
		limit = 8
	}
	limit = min(limit, breakdownMaxSeries)
	nodes, err := h.nodes.List(c.Request.Context())
	if err != nil {
		respondError(c, err)
		return
	}
	names, err := h.panelNames(c)
	if err != nil {
		respondError(c, err)
		return
	}
	groups, labels := breakdownGroups(by, nodes, names)
	report, err := h.traffic.NodesBreakdownHistory(c.Request.Context(), groups, limit, period, since, until)
	if err != nil {
		if errors.Is(err, domain.ErrValidation) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		respondError(c, err)
		return
	}
	series := make([]breakdownSeries, len(report.Series))
	for i, s := range report.Series {
		l := labels[s.Key]
		series[i] = breakdownSeries{
			ID: s.Key, Name: l.Name, PanelName: l.PanelName, TunnelLine: l.TunnelLine,
			TotalBytes: s.TotalBytes, Items: historyItems(s.Items),
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"by":     by,
		"period": report.Period,
		"since":  report.Since,
		"until":  report.Until,
		"series": series,
		"other":  gin.H{"total_bytes": report.OtherTotalBytes, "items": historyItems(report.Other)},
	})
}
