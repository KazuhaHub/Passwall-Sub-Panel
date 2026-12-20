package render

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/log"
)

// Personal rules are an enhancement and the subscription is the main service: a
// personal rule that stops being valid AFTER it was saved (the line it names was
// taken offline, the group it used is gone) must never turn /sub into a 500.
// The save-time check (CheckPersonalRules) is what keeps invalid rules from being
// stored; this is what protects the rest of the time.
//
//   - a rule that fails on its own line is dropped, as if it had never been
//     written, and every other personal rule stays;
//   - a failure with no line to blame (the text is not YAML, or the render fails
//     for some other reason once personal rules are in it) renders without any
//     personal rules.
//
// Site-rule failures are untouched. Previews that ask "does this render" (the
// save-time check, explain) are not degraded: they must see the error.

// DroppedLine is one personal rule left out of a render. Line counts from the
// first line of the user's own text.
type DroppedLine struct {
	Line   int    `json:"line"`
	Code   string `json:"code"`
	Client string `json:"client"`
}

// PersonalDegradation says what a render left out of the user's personal rules.
type PersonalDegradation struct {
	// All: no personal rules were rendered; AllCode is why (yaml, or render for
	// any other failure).
	All     bool          `json:"all"`
	AllCode string        `json:"code,omitempty"`
	Lines   []DroppedLine `json:"lines"`
}

func (d *PersonalDegradation) any() bool { return d != nil && (d.All || len(d.Lines) > 0) }

// personalDegradation collects what one render of one client dropped. A nil
// pointer is "not armed": the render fails as it always did.
type personalDegradation struct {
	client string
	// offset is the number of generated lines (node-address rules) in front of
	// the user's text in the combined text a failure is numbered in.
	offset int
	PersonalDegradation
}

func newPersonalDegradation(client string) *personalDegradation {
	return &personalDegradation{client: client, PersonalDegradation: PersonalDegradation{Lines: []DroppedLine{}}}
}

func (d *personalDegradation) armed() bool { return d != nil }

// drop records a personal rule that cannot be prepared and says whether it may
// be left out: only when the failure names a line of the user's own text.
func (d *personalDegradation) drop(te *RuleTextError) bool {
	line := te.Line - d.offset
	if te.Line <= 0 || line < 1 {
		return false
	}
	for _, have := range d.Lines {
		if have.Line == line && have.Code == te.Code {
			return true // the same rule seen again by the second assembly of one render
		}
	}
	d.Lines = append(d.Lines, DroppedLine{Line: line, Code: te.Code, Client: d.client})
	return true
}

// degradeLogWindow is how long one user's identical degradation is not logged
// again. The 60 s render cache already bounds how often one user renders; this
// bounds the log across cache misses (a node change drops every cached render at
// once) to one line per user per window.
// maxLoggedDropped bounds the list in one log line; the rest is a count.
const maxLoggedDropped = 20

const degradeLogWindow = 10 * time.Minute

type degradeRecord struct {
	byClient map[string]*PersonalDegradation
	sig      string
	loggedAt time.Time
}

type degradeBook struct {
	mu sync.Mutex
	m  map[int64]*degradeRecord
}

// merged is what the portal is told: every client's drops together.
func (r *degradeRecord) merged() *PersonalDegradation {
	out := &PersonalDegradation{Lines: []DroppedLine{}}
	clients := make([]string, 0, len(r.byClient))
	for c := range r.byClient {
		clients = append(clients, c)
	}
	sort.Strings(clients)
	for _, c := range clients {
		d := r.byClient[c]
		if d.All {
			out.All, out.AllCode = true, d.AllCode
		}
		out.Lines = append(out.Lines, d.Lines...)
	}
	return out
}

func signature(d *PersonalDegradation) string {
	if d.All {
		return "all:" + d.AllCode
	}
	parts := make([]string, len(d.Lines))
	for i, l := range d.Lines {
		parts[i] = fmt.Sprintf("%s/%d/%s", l.Client, l.Line, l.Code)
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// book is made on first use so a Service built without New (test fixtures) works too.
func (s *Service) book() *degradeBook {
	s.degradedOnce.Do(func() { s.degraded = &degradeBook{m: map[int64]*degradeRecord{}} })
	return s.degraded
}

// noteDegradation is called after a subscription render (not a preview): it
// remembers what this client's render dropped, for the portal, and logs it at
// most once per window for an unchanged result. A render that dropped nothing
// clears that client's entry.
func (s *Service) noteDegradation(userID int64, client string, d *PersonalDegradation, version uint64) {
	book := s.book()
	book.mu.Lock()
	defer book.mu.Unlock()
	// The cache version moves (before the flag is cleared) whenever the user's
	// rules or lines change, so a render that began earlier is stale: checked
	// under the lock, so an invalidation either lands first and is seen here, or
	// lands after and clears what is written now.
	if version != s.cacheVersion() {
		return
	}
	rec := book.m[userID]
	if !d.any() {
		if rec != nil {
			delete(rec.byClient, client)
			if len(rec.byClient) == 0 {
				delete(book.m, userID)
			}
		}
		return
	}
	if rec == nil {
		rec = &degradeRecord{byClient: map[string]*PersonalDegradation{}}
		book.m[userID] = rec
	}
	rec.byClient[client] = d
	merged := rec.merged()
	sig := signature(merged)
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	if sig == rec.sig && now.Sub(rec.loggedAt) < degradeLogWindow {
		return
	}
	rec.sig, rec.loggedAt = sig, now
	logf := s.degradeLog
	if logf == nil {
		logf = log.Warn
	}
	msg := "render: personal rules degraded, some personal rules left out of the subscription"
	what := ""
	if merged.All {
		msg = "render: personal rules degraded, subscription served without them"
		what = "all"
	} else {
		items := make([]string, 0, maxLoggedDropped)
		for i, l := range merged.Lines {
			if i == maxLoggedDropped {
				items = append(items, fmt.Sprintf("+%d more", len(merged.Lines)-maxLoggedDropped))
				break
			}
			items = append(items, fmt.Sprintf("%s:%d:%s", l.Client, l.Line, l.Code))
		}
		what = strings.Join(items, ",")
	}
	logf(msg, "user_id", userID, "client", client, "dropped", what, "all_code", merged.AllCode)
}

// PersonalDegradationOf is what the last subscription renders of the user left
// out of their personal rules, or nil. It is read from memory (set by /sub
// renders, cleared when the user's rules are saved), so the portal can show it
// on every visit without rendering anything.
func (s *Service) PersonalDegradationOf(userID int64) *PersonalDegradation {
	if s == nil {
		return nil
	}
	book := s.book()
	book.mu.Lock()
	defer book.mu.Unlock()
	if rec := book.m[userID]; rec != nil {
		return rec.merged()
	}
	return nil
}

func (s *Service) forgetDegradation(userID int64) {
	book := s.book()
	book.mu.Lock()
	delete(book.m, userID)
	book.mu.Unlock()
}

func (s *Service) forgetAllDegradation() {
	book := s.book()
	book.mu.Lock()
	book.m = map[int64]*degradeRecord{}
	book.mu.Unlock()
}

func (s *Service) cacheVersion() uint64 {
	if s == nil || s.cache == nil {
		return 0
	}
	return s.cache.currentVersion()
}
