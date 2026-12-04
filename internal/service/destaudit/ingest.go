// Package destaudit ingests the destination-rule hits a native node reports.
//
// THE SHAPE. A node's report may carry an audit subtree: which rules fired in
// the last hours, for whom, towards what. The sync handler validates it on its
// own (a bad subtree costs the subtree, never the sync) and nodesync hands the
// valid ones to Enqueue AFTER the sync response is built. Enqueue does no
// database work: it de-duplicates the batch id in memory and puts the batch on
// a bounded queue. A worker (Run, started with safego.GoTracked and drained on
// shutdown) maps each batch to stored rows and writes them.
//
// WHY A QUEUE. A sync holds its agent's lock and SQLite has one writer; a batch
// can be thousands of rows. Writing inside Sync would make every node's sync
// wait on it and stall the traffic poll's writes behind it. The price is that
// the node gets its 200 before the rows are stored, so a full queue, a failed
// write or a restart loses the batch. That loss is accepted, bounded and
// counted: the node's own copy is not durable either, and failing the sync to
// retry would block the node's roster and config.
//
// WHAT IS STORED. Hourly aggregates of (rule, account, destination, port) and a
// count, never the client's source address (the protocol has none). On a panel
// set to tier B the batch's per-site usage rows (account, site, count per hour)
// are stored too, in the same write as the hits. Nothing in
// this package may put a destination, an account or an address in a log line or
// a metric label: a counter says that rows were lost, never what they were.
package destaudit

import (
	"container/list"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/KazuhaHub/passwall-protocol/protocol"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/log"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/safego"
)

const (
	// maxQueuedPerAgent and maxQueuedTotal bound the queue: a node cannot make
	// the panel hold more than four of its batches, and the panel holds at most
	// 256 in all (a few MiB of rows at the protocol's size bound).
	maxQueuedPerAgent = 4
	maxQueuedTotal    = 256
	// seenBatches is how many recent batch ids the in-memory de-duplication
	// remembers, queued or stored.
	seenBatches = 10000
	// defaultHourlyRowBudget is the most rows one agent may store per hour. A
	// legitimate node is far under it; a node that is not is flooding the table.
	defaultHourlyRowBudget = 20000
	// defaultHourlyUsageBudget is the same bound for usage rows, kept apart so a
	// flood of one cannot starve the other. A node's own key cap is 50000.
	defaultHourlyUsageBudget = 50000
	// flushEvery is how often the worker writes the loss counts that Enqueue
	// noted in memory (it does no database work itself).
	flushEvery = 15 * time.Second
	// shutdownDrain is how long the final drain may take.
	shutdownDrain = 15 * time.Second

	// The outcomes the row counter is told. They are the metric's label values
	// (metrics.DestRows*), kept equal by a test.
	metricsStored     = "hits_stored"
	metricsUnknown    = "hits_unknown_subject"
	metricsOutOfRange = "hits_out_of_range"
	metricsOverBudget = "hits_over_budget"
	metricsEgressUnk  = "hits_egress_unknown"
	metricsUsageOff   = "usage_collect_off"

	metricsUsageStored     = "usage_stored"
	metricsUsageUnknown    = "usage_unknown_subject"
	metricsUsageOutOfRange = "usage_out_of_range"
	metricsUsageOverBudget = "usage_over_budget"
	reportAccepted         = "accepted"
	reportDuplicate        = "duplicate_batch"
	reportQueueFull        = "queue_full"
	reportIngestError      = "ingest_error"
	userIDLookupMaxIDs     = 4096
)

// Store is the write side (sqlstore.DestHitRepo).
type Store interface {
	StoreBatchWithUsage(ctx context.Context, agentID, batchID string, receivedAt time.Time, rows []domain.DestHit, usage []domain.DestUsage) (domain.DestBatchResult, error)
	AddDrops(ctx context.Context, hourMS, panelID int64, kind string, n int64) error
	ExistingUserIDs(ctx context.Context, ids []int64) (map[int64]bool, error)
}

// LinkResolver resolves transit link ids to the two servers they join
// (sqlstore's transit link repo). A link's pair never changes and links are
// never deleted, so an answer stays true.
type LinkResolver interface {
	LinkEnds(ctx context.Context, ids []int64) (map[int64]domain.TransitLinkEnds, error)
}

// Metrics are the counters the service moves. Every field is optional.
type Metrics struct {
	// Report counts a report's audit subtree once, by outcome.
	Report func(outcome string)
	// Rows counts rows by outcome.
	Rows func(outcome string, n int)
	// NodeDropped and NodeUnmatched add what the node itself reported losing.
	NodeDropped   func(n uint64)
	NodeUnmatched func(n uint64)
}

// Deps are the service's collaborators.
type Deps struct {
	Store   Store
	Metrics Metrics
	// Links resolves the link a hit says it left through. Nil: no link is
	// known, so every hit that names one is dropped as egress_unknown.
	Links LinkResolver
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// HourlyRowBudget overrides the per-agent hourly row budget (0: 20000).
	HourlyRowBudget int
	// HourlyUsageBudget is the same for usage rows (0: 50000).
	HourlyUsageBudget int
	// UsageTier says whether a panel is on tier B (per-site usage). Nil: no
	// panel is, and every usage row is dropped and counted as such. It is asked
	// only for a batch that carries usage rows (and, when the queue lost one, once
	// per panel when the loss is written). An error is an ingest error, never "not
	// on tier B".
	UsageTier func(ctx context.Context, panelID int64) (bool, error)
}

type queued struct {
	agentID string
	panelID int64
	// egress: the agent declared protocol.CapabilityAuditHitsEgress, the only
	// way a hit's Egress is believed.
	egress     bool
	obs        *protocol.AuditObservation
	receivedAt time.Time
}

type lostKey struct {
	hour, panel int64
	kind        string
}

type budget struct {
	hour      int64
	used      int
	usageUsed int
}

// Service is the ingest queue and its worker.
type Service struct {
	store       Store
	metrics     Metrics
	links       LinkResolver
	now         func() time.Time
	budget      int
	usageBudget int
	usageTier   func(ctx context.Context, panelID int64) (bool, error)

	mu       sync.Mutex
	queue    []queued
	perAgent map[string]int
	lost     map[lostKey]int64
	budgets  map[string]*budget

	seenMu sync.Mutex
	seen   map[string]*list.Element
	order  *list.List

	wake chan struct{}
}

// New builds the service. A nil store makes Enqueue a no-op, which is what a
// build without hit recording is.
func New(d Deps) *Service {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	b := d.HourlyRowBudget
	if b <= 0 {
		b = defaultHourlyRowBudget
	}
	ub := d.HourlyUsageBudget
	if ub <= 0 {
		ub = defaultHourlyUsageBudget
	}
	return &Service{
		store: d.Store, metrics: d.Metrics, links: d.Links, now: now, budget: b, usageBudget: ub, usageTier: d.UsageTier,
		perAgent: map[string]int{}, lost: map[lostKey]int64{}, budgets: map[string]*budget{},
		seen: map[string]*list.Element{}, order: list.New(), wake: make(chan struct{}, 1),
	}
}

func (s *Service) report(outcome string) {
	if s.metrics.Report != nil {
		s.metrics.Report(outcome)
	}
}

func (s *Service) rows(outcome string, n int) {
	if n > 0 && s.metrics.Rows != nil {
		s.metrics.Rows(outcome, n)
	}
}

// remember records a batch id and reports whether it was already known. The
// least recently used id is forgotten past seenBatches.
func (s *Service) remember(key string) (known bool) {
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	if el, ok := s.seen[key]; ok {
		s.order.MoveToFront(el)
		return true
	}
	s.seen[key] = s.order.PushFront(key)
	for s.order.Len() > seenBatches {
		oldest := s.order.Back()
		s.order.Remove(oldest)
		delete(s.seen, oldest.Value.(string))
	}
	return false
}

func (s *Service) forget(key string) {
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	if el, ok := s.seen[key]; ok {
		s.order.Remove(el)
		delete(s.seen, key)
	}
}

// Enqueue offers one validated observation. It does no database work and
// never blocks, so the sync that calls it is not slowed by the store.
//
// A batch id already seen (queued or stored) counts as duplicate_batch and is
// dropped: the node sends a batch again until it gets a 200, and counting its
// rows twice would double every hit of a flaky link. The id is remembered BEFORE
// the batch is queued, so a re-send that arrives while the first is still
// waiting is not queued a second time either.
//
// capabilities are what the agent declared in the report that carried the
// batch: a hit's egress is only believed from an agent that declared
// protocol.CapabilityAuditHitsEgress (the protocol leaves that check to the
// panel).
func (s *Service) Enqueue(agentID string, panelID int64, capabilities []string, o *protocol.AuditObservation) {
	if s == nil || s.store == nil || o == nil {
		return
	}
	key := agentID + "/" + o.BatchID
	if s.remember(key) {
		s.report(reportDuplicate)
		return
	}
	s.mu.Lock()
	if s.perAgent[agentID] >= maxQueuedPerAgent || len(s.queue) >= maxQueuedTotal {
		s.mu.Unlock()
		// Lost for good: forget the id, so a re-send (should there be one) is
		// not mistaken for a stored batch, and count the rows for the range
		// question ("this hour has N rows missing").
		s.forget(key)
		s.report(reportQueueFull)
		s.noteLost(panelID, o.Hits, domain.DestDropQueueFull)
		s.noteLostUsage(panelID, o.Usage, domain.DestDropUsageQueueFull)
		s.signal()
		return
	}
	s.queue = append(s.queue, queued{agentID: agentID, panelID: panelID, egress: slices.Contains(capabilities, protocol.CapabilityAuditHitsEgress), obs: o, receivedAt: s.now().UTC()})
	s.perAgent[agentID]++
	s.mu.Unlock()
	s.report(reportAccepted)
	s.signal()
}

func (s *Service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// noteLost counts rows that did not become stored rows, in memory, against the
// hour each belongs to. The worker writes the counts; Enqueue must not.
func (s *Service) noteLost(panelID int64, hits []protocol.AuditHit, kind string) {
	if len(hits) == 0 {
		return
	}
	lo, hi := s.window()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range hits {
		if h.Hour < lo || h.Hour > hi {
			continue
		}
		s.lost[lostKey{h.Hour, panelID, kind}]++
	}
}

// noteLostUsage is noteLost for usage rows. Whether the panel is on tier B is
// not known here (Enqueue does no database work), so the count is kept only if
// the panel is when the worker writes it (flushLost).
func (s *Service) noteLostUsage(panelID int64, usage []protocol.AuditUsage, kind string) {
	if len(usage) == 0 {
		return
	}
	lo, hi := s.window()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range usage {
		if u.Hour < lo || u.Hour > hi {
			continue
		}
		s.lost[lostKey{u.Hour, panelID, kind}]++
	}
}

func (s *Service) window() (lo, hi int64) {
	now := s.now()
	return now.Add(-domain.AuditHourPastWindow).UnixMilli(), now.Add(domain.AuditHourFutureWindow).UnixMilli()
}

func (s *Service) pop() (queued, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		return queued{}, false
	}
	q := s.queue[0]
	s.queue = s.queue[1:]
	if s.perAgent[q.agentID]--; s.perAgent[q.agentID] <= 0 {
		delete(s.perAgent, q.agentID)
	}
	return q, true
}

// Drain processes everything queued now, then writes the noted loss counts.
func (s *Service) Drain(ctx context.Context) {
	if s == nil || s.store == nil {
		return
	}
	for {
		q, ok := s.pop()
		if !ok {
			break
		}
		s.process(ctx, q)
	}
	s.flushLost(ctx)
}

// Run is the worker: it processes batches as they arrive and, when ctx is
// cancelled, drains what is left on a context that is not, so a shutdown does
// not throw away the last batches. It returns when that is done.
func (s *Service) Run(ctx context.Context) {
	if s == nil || s.store == nil {
		<-ctx.Done()
		return
	}
	tick := time.NewTicker(flushEvery)
	defer tick.Stop()
	// THE WORK RUNS ON A CONTEXT THAT IS NOT CANCELLED WITH THE WORKER's. A batch
	// popped while the panel is shutting down must still be written: cancelling
	// its context would make the write fail and the batch, already off the queue,
	// would be lost. The worker stops by finishing the queue, then returning.
	work := context.WithoutCancel(ctx)
	// A panic inside one batch is already recovered per batch by process(), which
	// accounts for the rows and logs only the panic's type. This outer guard
	// covers what process() does not: pop() and flushLost() (the queue and the
	// loss counters), so a panic there is logged and the worker keeps ingesting
	// instead of ending and letting the queue fill and drop every later hit.
	// What it logs is the panic value and a stack from those paths, which handle
	// queue bookkeeping and counts keyed by hour/panel/kind and never a batch's
	// rows, so the package rule that nothing from a batch is logged still holds.
	guard := safego.NewGuard("dest-audit-ingest")
	for {
		guard.Run(func() { s.Drain(work) })
		select {
		case <-ctx.Done():
			final, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownDrain)
			guard.Run(func() { s.Drain(final) })
			cancel()
			return
		case <-s.wake:
		case <-tick.C:
		}
	}
}

func (s *Service) flushLost(ctx context.Context) {
	s.mu.Lock()
	if len(s.lost) == 0 {
		s.mu.Unlock()
		return
	}
	pending := s.lost
	s.lost = map[lostKey]int64{}
	s.mu.Unlock()
	usageKinds := map[string]bool{}
	for _, k := range domain.DestUsageDropKinds() {
		usageKinds[k] = true
	}
	tier := map[int64]bool{}
	for k, n := range pending {
		if usageKinds[k.kind] {
			// A usage loss is a loss only where usage is collected.
			on, known := tier[k.panel]
			if !known {
				if s.usageTier != nil {
					var err error
					// A failing lookup keeps the count: an understated gap is worse.
					if on, err = s.usageTier(ctx, k.panel); err != nil {
						on = true
					}
				}
				tier[k.panel] = on
			}
			if !on {
				continue
			}
		}
		if err := s.store.AddDrops(ctx, k.hour, k.panel, k.kind, n); err != nil {
			// Put it back: a lost count must not be lost twice.
			s.mu.Lock()
			s.lost[k] += n
			s.mu.Unlock()
			log.Warn("destination hit loss counts not written", "rows", n, "err", err)
		}
	}
}

// sourceOf maps a rule id to the stored source: the x<k> suffix of a split
// policy is dropped, so p12x1 and p12x2 are both p12. It is a syntactic map
// only: the protocol has already checked the id's form.
func sourceOf(ruleID string) string {
	if i := strings.IndexByte(ruleID, 'x'); i > 0 {
		return ruleID[:i]
	}
	return ruleID
}

// process stores one batch. A panic in it costs the batch, never the worker: it
// is recovered, counted as an ingest error, recorded as dropped rows, and the
// budget the batch had reserved is given back.
func (s *Service) process(ctx context.Context, q queued) {
	reserved, usageReserved := 0, 0
	defer func() {
		if r := recover(); r != nil {
			// Nothing of the batch is logged: only its size and the panic's type.
			log.Error("destination hit batch panicked; dropped", "agent_id", q.agentID, "rows", len(q.obs.Hits), "panic", fmt.Sprintf("%T", r))
			s.refund(q.agentID, reserved, usageReserved)
			s.failBatch(q, domain.DestDropIngest)
		}
	}()
	s.processBatch(ctx, q, &reserved, &usageReserved)
}

// failBatch accounts for a batch that was lost whole: an ingest error, its rows
// in the hours they belong to, and its id forgotten so a re-send is not taken
// for a stored batch.
func (s *Service) failBatch(q queued, kind string) {
	s.report(reportIngestError)
	s.noteLost(q.panelID, q.obs.Hits, kind)
	s.noteLostUsage(q.panelID, q.obs.Usage, domain.DestDropUsageIngest)
	s.forget(q.agentID + "/" + q.obs.BatchID)
}

func (s *Service) processBatch(ctx context.Context, q queued, reserved, usageReserved *int) {
	o := q.obs
	now := s.now()
	lo, hi := s.window()
	nowHour := now.Truncate(time.Hour).UnixMilli()

	// Per-row dispositions are tallied and reported only once the batch is known
	// not to be a duplicate, or a re-send would count its rejects twice.
	var outOfRange, unknown, overBudget, egressUnknown int
	lostRows := map[lostKey]int64{}
	lose := func(hour int64, kind string) { lostRows[lostKey{hour, q.panelID, kind}]++ }

	var ids, linkIDs []int64
	idSeen, linkSeen := map[int64]bool{}, map[int64]bool{}
	// Per-site usage rows count only on a panel that is on tier B; anywhere else
	// they are dropped unread and counted (the node may still send a batch that
	// was in flight when the admin switched the level down).
	collectUsage, tierUnknown := false, false
	if len(o.Usage) > 0 && s.usageTier != nil {
		on, err := s.usageTier(ctx, q.panelID)
		if err != nil {
			// Not "off": the panel could not be read, so nothing is known. The
			// batch's hits do not wait on it; its usage is lost, and counted as
			// that (once the batch is known not to be a duplicate). The loss is
			// counted per submitted row, before rows are mapped to accounts and
			// merged, so it is an upper bound on the usage rows that would have
			// been written: a gap is never understated.
			log.Warn("destination usage rows not stored: panel lookup failed", "agent_id", q.agentID, "rows", len(o.Usage), "err", err)
			for _, u := range o.Usage {
				if u.Hour >= lo && u.Hour <= hi {
					lose(u.Hour, domain.DestDropUsageIngest)
				}
			}
		}
		collectUsage, tierUnknown = on && err == nil, err != nil
	}
	var usageOutOfRange, usageUnknown, usageOverBudget int
	type prepared struct {
		hit    protocol.AuditHit
		user   int64
		egress int64
		ok     bool
	}
	cands := make([]prepared, 0, len(o.Hits))
	for _, h := range o.Hits {
		if h.Hour < lo || h.Hour > hi {
			outOfRange++
			continue
		}
		p := prepared{hit: h, ok: true}
		if h.Subject != "" {
			id, err := h.Subject.RowID()
			if err != nil || id <= 0 {
				unknown++
				continue
			}
			p.user = id
			if !idSeen[id] && len(ids) < userIDLookupMaxIDs {
				idSeen[id] = true
				ids = append(ids, id)
			}
		}
		if h.Egress != "" {
			// Without the capability the field is not believed (a producer bug the
			// protocol leaves to the panel); a malformed id cannot name a link.
			id, err := h.Egress.RowID()
			if !q.egress || err != nil || id <= 0 {
				egressUnknown++
				lose(h.Hour, domain.DestDropEgressUnknown)
				continue
			}
			p.egress = id
			if !linkSeen[id] {
				linkSeen[id] = true
				linkIDs = append(linkIDs, id)
			}
		}
		cands = append(cands, p)
	}
	// The usage rows' accounts come AFTER the hits' and have a bound of their own,
	// so a batch full of usage cannot crowd a hit's account out of the lookup.
	type preparedUsage struct {
		u    protocol.AuditUsage
		user int64
	}
	usageCands := make([]preparedUsage, 0, len(o.Usage))
	if collectUsage {
		usageIDs := 0
		for _, u := range o.Usage {
			if u.Hour < lo || u.Hour > hi {
				usageOutOfRange++
				continue
			}
			id, err := u.Subject.RowID()
			if err != nil || id <= 0 {
				usageUnknown++
				continue
			}
			if !idSeen[id] && usageIDs < userIDLookupMaxIDs {
				idSeen[id] = true
				ids = append(ids, id)
				usageIDs++
			}
			usageCands = append(usageCands, preparedUsage{u: u, user: id})
		}
	}
	var existing map[int64]bool
	if len(ids) > 0 {
		var err error
		if existing, err = s.store.ExistingUserIDs(ctx, ids); err != nil {
			// Nothing was reserved yet, so there is no budget to give back.
			s.failBatch(q, domain.DestDropIngest)
			log.Warn("destination hit batch not stored: account lookup failed", "agent_id", q.agentID, "rows", len(o.Hits), "err", err)
			return
		}
	}
	var links map[int64]domain.TransitLinkEnds
	if len(linkIDs) > 0 && s.links != nil {
		var err error
		if links, err = s.links.LinkEnds(ctx, linkIDs); err != nil {
			s.failBatch(q, domain.DestDropIngest)
			log.Warn("destination hit batch not stored: link lookup failed", "agent_id", q.agentID, "rows", len(o.Hits), "err", err)
			return
		}
	}
	mapped := make([]domain.DestHit, 0, len(cands))
	for _, c := range cands {
		if c.egress != 0 {
			// The link must exist and must start at the reporting server: a hit
			// naming someone else's link would book another server's exit.
			if ends, ok := links[c.egress]; !ok || ends.EntryPanelID != q.panelID {
				egressUnknown++
				lose(c.hit.Hour, domain.DestDropEgressUnknown)
				continue
			}
		}
		if c.user != 0 && !existing[c.user] {
			unknown++
			continue
		}
		h := c.hit
		mapped = append(mapped, domain.DestHit{
			HourMS: h.Hour, PanelID: q.panelID, EgressPanelID: egressExit(links, c.egress), UserID: c.user, Source: sourceOf(h.RuleID), Action: h.Action,
			Dest: h.Dest, Port: int(h.Port), Count: int64(h.Count), FirstMS: h.FirstMS, LastMS: h.LastMS,
		})
	}
	merged := domain.MergeDestHits(mapped)
	usageMapped := make([]domain.DestUsage, 0, len(usageCands))
	for _, c := range usageCands {
		if !existing[c.user] {
			usageUnknown++
			continue
		}
		usageMapped = append(usageMapped, domain.DestUsage{HourMS: c.u.Hour, PanelID: q.panelID, UserID: c.user, Site: c.u.Site, Count: int64(c.u.Count)})
	}
	usageMerged := domain.MergeDestUsage(usageMapped)

	// The agent's hourly budget, in stored rows. Counted per wall-clock hour of
	// ingestion: what it protects is the write rate, not the data's own hour.
	s.mu.Lock()
	b := s.budgets[q.agentID]
	if b == nil || b.hour != nowHour {
		b = &budget{hour: nowHour}
		s.budgets[q.agentID] = b
	}
	room := max(s.budget-b.used, 0)
	if len(merged) > room {
		for _, r := range merged[room:] {
			lose(r.HourMS, domain.DestDropOverBudget)
		}
		overBudget = len(merged) - room
		merged = merged[:room]
	}
	b.used += len(merged)
	*reserved = len(merged)
	usageRoom := max(s.usageBudget-b.usageUsed, 0)
	if len(usageMerged) > usageRoom {
		usageOverBudget = len(usageMerged) - usageRoom
		usageMerged = usageMerged[:usageRoom]
		lostRows[lostKey{nowHour, q.panelID, domain.DestDropUsageOverBudget}] += int64(usageOverBudget)
	}
	b.usageUsed += len(usageMerged)
	*usageReserved = len(usageMerged)
	if len(s.budgets) > 4096 {
		for k, v := range s.budgets {
			if v.hour != nowHour {
				delete(s.budgets, k)
			}
		}
	}
	s.mu.Unlock()

	res, err := s.store.StoreBatchWithUsage(ctx, q.agentID, o.BatchID, q.receivedAt, merged, usageMerged)
	if res.Duplicate {
		// A batch the store already holds (the process restarted since it was
		// first sent, so the in-memory id was gone). Nothing is counted again.
		s.refund(q.agentID, len(merged), len(usageMerged))
		*reserved, *usageReserved = 0, 0
		s.report(reportDuplicate)
		return
	}
	s.rows(metricsStored, res.Stored)
	s.rows(metricsUsageStored, res.UsageStored)
	s.rows(metricsUsageUnknown, usageUnknown)
	s.rows(metricsUsageOutOfRange, usageOutOfRange)
	s.rows(metricsUsageOverBudget, usageOverBudget)
	s.rows(metricsOutOfRange, outOfRange)
	s.rows(metricsUnknown, unknown)
	s.rows(metricsOverBudget, overBudget)
	s.rows(metricsEgressUnk, egressUnknown)
	if !collectUsage && !tierUnknown {
		s.rows(metricsUsageOff, len(o.Usage))
	}
	if err != nil {
		s.report(reportIngestError)
		log.Warn("destination hits not (fully) stored", "agent_id", q.agentID, "rows", len(merged)-res.Stored, "err", redactErr(err, merged))
		// What was not stored, by hour, for the range question.
		for _, r := range merged[res.Stored:] {
			lose(r.HourMS, domain.DestDropIngest)
		}
		// The usage rows not stored are given back to the budget they reserved and
		// counted as lost, by the hour they belong to.
		s.refundUsage(q.agentID, len(usageMerged)-res.UsageStored)
		for _, r := range usageMerged[res.UsageStored:] {
			lose(r.HourMS, domain.DestDropUsageIngest)
		}
	}
	// What the node itself lost, attributed to the hour it was noticed in: the
	// node's counters carry no hour. A lost BLOCK hit is a gap in the record;
	// trial overflow is recorded apart (it is expected on a busy node).
	if o.DroppedHits > 0 {
		lostRows[lostKey{nowHour, q.panelID, domain.DestDropNodeHits}] += int64(o.DroppedHits)
	}
	if o.DroppedTrial > 0 {
		lostRows[lostKey{nowHour, q.panelID, domain.DestDropNodeTrial}] += int64(o.DroppedTrial)
	}
	if o.DroppedUsage > 0 {
		lostRows[lostKey{nowHour, q.panelID, domain.DestDropNodeUsage}] += int64(o.DroppedUsage)
	}
	if s.metrics.NodeDropped != nil && o.DroppedHits+o.DroppedTrial+o.DroppedUsage > 0 {
		s.metrics.NodeDropped(o.DroppedHits + o.DroppedTrial + o.DroppedUsage)
	}
	if s.metrics.NodeUnmatched != nil && o.Unmatched > 0 {
		s.metrics.NodeUnmatched(o.Unmatched)
	}
	s.mu.Lock()
	for k, n := range lostRows {
		s.lost[k] += n
	}
	s.mu.Unlock()
}

// refund gives back the budgets a duplicate or failed batch reserved.
func (s *Service) refund(agentID string, n, usage int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b := s.budgets[agentID]; b != nil {
		b.used = max(b.used-n, 0)
		b.usageUsed = max(b.usageUsed-usage, 0)
	}
}

func (s *Service) refundUsage(agentID string, n int) {
	if n > 0 {
		s.refund(agentID, 0, n)
	}
}

// redactErr is an error's text for a log line, withheld when it names any
// destination of the batch: a database error may quote the key it refused, and
// a destination must not reach a log.
func redactErr(err error, rows []domain.DestHit) string {
	msg := err.Error()
	for _, r := range rows {
		if r.Dest != "" && strings.Contains(msg, r.Dest) {
			return fmt.Sprintf("(error text withheld: it names a destination; %T)", err)
		}
	}
	return msg
}

// egressExit is the exit server of a resolved link; 0 for a hit with none.
func egressExit(links map[int64]domain.TransitLinkEnds, link int64) int64 {
	if link == 0 {
		return 0
	}
	return links[link].ExitPanelID
}
