// Package ports defines the abstract interfaces that service-layer code
// depends on (the "ports" in hexagonal architecture).
//
// The service layer imports only this package; the concrete implementations
// live in adapters/{mysql,yaml,xui}. This separation keeps business logic
// decoupled from storage choices and external systems, and makes services
// trivially mockable in unit tests.
package ports

import (
	"context"
	"strings"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/config"
	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// ---- Common filter types ----

// Pagination is the common slice + sort + keyword parameters carried by
// every list endpoint. Embedded into per-resource Filter structs so each
// repo can layer its own typed predicates (Role, Status, etc.) on top
// without redefining the slice/sort fields. Empty values mean "no
// constraint" — SortBy="" defers to each repo's default order
// (typically id ASC or captured_at DESC). SortDir is lower-case
// "asc"/"desc"; any other value is treated as "asc".
//
// PageSize <= 0 means "no slice; return everything within the keyword
// + sort scope" — used by internal callers (reconcile, traffic poll)
// that want every row. Admin API handlers always clamp to a finite
// page_size before constructing the filter, so the unbounded path is
// never reachable through HTTP.
type Pagination struct {
	Page     int
	PageSize int
	// Keyword is a case-insensitive substring matched per repo. Each
	// repo's implementation documents which columns participate. Empty
	// = no filter.
	Keyword string
	// SortBy names a column or virtual sort key the repo recognizes.
	// Unrecognized values fall back to the repo's default order so a
	// stale frontend can't force an "ORDER BY <admin input>" injection.
	SortBy  string
	SortDir string // "asc" | "desc"
}

type UserFilter struct {
	Pagination
	Search  string
	GroupID *int64
	Role    *domain.Role
	Enabled *bool
}

type AuditFilter struct {
	Pagination
	Actor  string
	Action string
	// Search is a case-insensitive substring matched across actor / action /
	// target. When set it's the only text filter the UI sends (Actor/Action
	// stay for API back-compat / programmatic callers).
	Search string
	Since  *time.Time
	Until  *time.Time
	// ExcludeTargetPrefixes leaves out every row whose target starts with
	// one of these (literally: no wildcards), from the page and from the
	// total alike. The audit read sets it for any caller who is not an
	// administrator, so the rows only an administrator may read never
	// reach an operator; empty = no exclusion.
	ExcludeTargetPrefixes []string
}

// AuthEventFilter scopes a query over the authentication-event log.
type AuthEventFilter struct {
	Pagination
	UserID  *int64
	Method  string // "local" / "saml" / "oidc"; empty = any
	Outcome string // "success" / "failure"; empty = any
	Since   *time.Time
	Until   *time.Time
	// Search is a case-insensitive substring matched across upn / ip / ua / reason.
	Search string
	// AfterID, when positive, keeps only the events with id > AfterID. With
	// SortBy "id" ascending and Page 1 it is a keyset cursor: pass the last
	// id of the previous page. Offset paging (Page n) is not stable while
	// the hourly retention prune deletes the oldest rows between two pages
	// — every later row moves up past the page boundary and is never read —
	// and a cursor on the primary key is. Internal readers only; the admin
	// API does not expose it.
	AfterID int64
}

type SubLogFilter struct {
	Pagination
	UserID *int64
	// Search: case-insensitive substring across ip / ua / client_type and the
	// joined user's upn / display_name.
	Search string
	Since  *time.Time
	Until  *time.Time
}

// ConnectionHistoryFilter narrows the admin's connection_history read. Every
// field is optional; the zero value lists every visible row, newest last
// sighting first. Sortable by last_seen (the default, newest first),
// first_seen, count, ip and user_id; an unknown sort falls back to the
// default.
type ConnectionHistoryFilter struct {
	Pagination
	UserID, PanelID *int64
	// Exclusion: "" any source; ConnExclusionKept the sources the detector
	// judged; ConnExclusionExcluded the ones it set aside; or one reason
	// (domain.AddressExcludedInternal, Listed, Infra or Shared). Anything
	// else is a domain.ErrValidation, never an empty answer.
	Exclusion string
	// Since and Until bound the LAST sighting, both inclusive.
	Since, Until *time.Time
	// Search: case-insensitive substring across the address, the source,
	// the country code, the region, the city and the account's upn.
	Search string
}

// The two exclusion filters that are not a reason: every judged source, and
// every source set aside for any reason.
const (
	ConnExclusionKept     = "kept"
	ConnExclusionExcluded = "excluded"
)

// FlagRecordFilter narrows the admin's flag_records read. Every field is
// optional; the zero value lists every visible record, newest first. The
// order is fixed (at_ms, then id, both descending): a history reads in time
// order, and the id breaks a tie in the order the records were written.
// Pagination's SortBy, SortDir and Keyword are not consulted. A source, level
// or event the store does not know is a domain.ErrValidation, never an empty
// answer: a typo must not read as "nothing ever happened".
type FlagRecordFilter struct {
	Pagination
	UserID *int64
	// Source: "" any, or one of domain.FlagSources().
	Source string
	// Level: "" any; "flagged", "suspect" or "suspended", the level a
	// record moved TO; or FlagLevelCleared, the records that moved to no
	// attention at all (every leave and every lift — never a review record,
	// whose level is "" because an admin's action moves no level).
	Level string
	// Event: "" any, or one of domain.FlagEvents().
	Event string
	// Since and Until bound the record's time, both inclusive.
	Since, Until *time.Time
}

// FlagLevelCleared is the level filter for records whose new level is none:
// domain.FlagLevelNone is the empty string, which as a filter means "any".
const FlagLevelCleared = "cleared"

type SyncTaskFilter struct {
	Pagination
	Status *domain.SyncTaskStatus
	Type   *domain.SyncTaskType
}

// ---- Repository interfaces ----

// UserStatusCounts holds the admin-dashboard summary counters, computed via
// COUNT queries instead of materialising the whole users table.
type UserStatusCounts struct {
	Total     int64
	Enabled   int64
	Disabled  int64
	Emergency int64 // users with an emergency window still active at the query time
}

type UserRepo interface {
	Create(ctx context.Context, u *domain.User) error
	Update(ctx context.Context, u *domain.User) error
	// CountEnabledAdmins returns how many ENABLED admin accounts exist. Used to
	// block demoting / removing the last admin (an enabled admin is the only
	// one who can manage the panel, so the count gates self-lockout).
	CountEnabledAdmins(ctx context.Context) (int64, error)
	// CountByStatus returns total / enabled / disabled / active-emergency user
	// counts via COUNT queries — the admin dashboard's summary tiles, which used
	// to page the entire users table just to tally these.
	CountByStatus(ctx context.Context, now time.Time) (UserStatusCounts, error)
	// ListExpiringBetween returns up to limit users whose ExpireAt falls in
	// [from, to], soonest first — the dashboard's "expiring soon" list, replacing
	// a full-table scan + in-memory sort/slice.
	ListExpiringBetween(ctx context.Context, from, to time.Time, limit int) ([]*domain.User, error)
	// UpdateTrafficState persists ONLY the traffic-poll-owned columns
	// (lifetime counters, period baseline/start). The traffic poll loads every
	// user at cycle start and writes them back many seconds later; a full-row
	// Update would clobber any concurrent admin / self-service edit (password,
	// group, role, expiry, sub_token) made in that window. This narrow write
	// touches only the columns the poll owns.
	//
	// Deliberately does NOT write the emergency-access columns: those are owned
	// by the emergency subsystem (UseEmergencyAccess grants, ClearEmergencyAccess
	// clears). Writing them here from the poll's stale snapshot would silently
	// revoke an emergency window granted concurrently mid-cycle.
	UpdateTrafficState(ctx context.Context, u *domain.User) error
	// AdvanceBlockViolation atomically advances the blocked-client violation
	// count in ONE gated UPDATE: it increments block_violation_count and
	// stamps last_block_violation_at only when the row's
	// last_block_violation_at is null or older than notBefore (the dedup
	// window). Returns the resulting count and advanced=true iff a row was
	// updated. Putting the dedup window inside the WHERE makes concurrent /sub
	// fetches safe — only one advances per window, so no lost increment and no
	// double-fire of auto-disable. Narrow-column write (same write-amplification
	// concern as UpdateTrafficState / UpdateHealth — /sub is the hottest public
	// write path, and concurrent admin edits must not be clobbered).
	AdvanceBlockViolation(ctx context.Context, userID int64, notBefore, at time.Time, detail string) (count int, advanced bool, err error)
	// ClearBlockViolation resets the blocked-client tracking columns
	// (count, last-at) — called when admin restores a blocked-client service
	// suspension, to prevent the auto-suspend threshold from re-triggering
	// instantly on the next /sub fetch (the count would otherwise still
	// be at the threshold value when restored).
	ClearBlockViolation(ctx context.Context, userID int64) error
	// UpdateServiceState writes the service-level suspension fields without
	// touching account login state. reason="" means service is active.
	UpdateServiceState(ctx context.Context, userID int64, reason domain.AutoDisabledReason, detail string, disabledAt *time.Time) error
	// UpdatePersonalRules writes only users.personal_rules. The self-service
	// editor saves through it so a save cannot revert a column another request
	// wrote since the row was read (CLAUDE.md: column-scoped writers).
	UpdatePersonalRules(ctx context.Context, userID int64, rules string) error
	// SetServiceStateIfClear writes reason/detail/at ONLY while the row carries
	// no service reason ('' or NULL) and reports whether it wrote. The location
	// detector's automatic suspension goes through here so it can never replace
	// a hold someone else put there, even one written after the caller's read.
	// reason must be non-empty (ErrValidation otherwise), so the reason column
	// always changes and "wrote" is exact on every dialect — MySQL reports
	// CHANGED rows, which an unchanged value would read as a lost race.
	//
	// It never writes geo_auto for an account an admin trusts (risk_reviews),
	// even one a poll judged before the trust committed: the refusal is part
	// of the same conditional UPDATE, so it is atomic on every dialect and
	// needs no lock. Test fakes do not emulate this.
	SetServiceStateIfClear(ctx context.Context, userID int64, reason domain.AutoDisabledReason, detail string, at time.Time) (bool, error)
	// ClearServiceStateIfReason clears reason/detail/at ONLY while the row
	// still carries reason (non-empty, ErrValidation otherwise) and reports
	// whether it wrote. The automatic lift's second guard: a row an admin
	// resumed or re-suspended under another reason is left alone.
	ClearServiceStateIfReason(ctx context.Context, userID int64, reason domain.AutoDisabledReason) (bool, error)
	// BatchUpdateTrafficState runs N UpdateTrafficState writes in one
	// transaction. The traffic poll calls it ONCE at end-of-cycle instead
	// of issuing N inline UPDATEs while it walks the user list. On SQLite
	// each row write is its own ~5–10ms commit (WAL fsync) so collapsing
	// N commits into one is what cuts manual "Poll Now" from ~10s to
	// sub-second at modest scale. MySQL/Postgres get the smaller win of
	// fewer round-trips. Same column scope and emergency-column skip as
	// the single-row UpdateTrafficState — see that doc.
	BatchUpdateTrafficState(ctx context.Context, users []*domain.User) error
	// BatchUpdateLastOnline writes per-user last_online_at via a single
	// transaction (same batching rationale as BatchUpdateTrafficState).
	// Called by the traffic poll once per cycle with each user's latest
	// last-online instant: the one a panel reported (clientStats.lastOnline)
	// or, for a client whose panel reports none and whose counter advanced
	// since its previous reading, the poll's own time. Drives the admin
	// Users list "最近活跃" column. Map
	// keying mirrors how the poll aggregates the values — callers don't need
	// a slice rebuild.
	BatchUpdateLastOnline(ctx context.Context, lastOnline map[int64]time.Time) error
	// ClearEmergencyAccess nulls emergency_until and zeroes
	// emergency_baseline_bytes for one user via a targeted write. The traffic
	// poll calls it (under user.Service's emergency lock) when a period
	// rollover or quota-exhaustion ends the window, so it doesn't have to go
	// through UpdateTrafficState (which no longer owns those columns).
	ClearEmergencyAccess(ctx context.Context, userID int64) error
	// GrantEmergencyAccess writes emergency_until / emergency_used_count /
	// emergency_baseline_bytes for one user via a targeted write — the grant
	// counterpart of ClearEmergencyAccess. UseEmergencyAccess calls it (under
	// the emergency lock) so the broad Update, which omits the emergency
	// columns, can never revert a just-granted window from a concurrent admin
	// edit's stale snapshot.
	GrantEmergencyAccess(ctx context.Context, userID int64, until time.Time, usedCount int, baselineBytes int64) error
	Delete(ctx context.Context, id int64) error
	GetByID(ctx context.Context, id int64) (*domain.User, error)
	GetByUPN(ctx context.Context, upn string) (*domain.User, error)
	// GetBySSO is the lookup the SSO login path uses — composite match on
	// (sso_provider, sso_subject). Decoupled from GetByUPN so an admin
	// changing a user's UPN in the IdP can never reroute the SSO
	// assertion to a different panel row. Returns domain.ErrNotFound
	// when no row carries the requested external identity.
	GetBySSO(ctx context.Context, provider, subject string) (*domain.User, error)
	GetBySubToken(ctx context.Context, token string) (*domain.User, error)
	List(ctx context.Context, filter UserFilter) (items []*domain.User, total int64, err error)
	ListByGroup(ctx context.Context, groupID int64) ([]*domain.User, error)
	// ListByIDs returns the accounts among ids that exist, resolved like
	// GetByID, in id order, each once. Missing ids are simply absent (the
	// account was deleted since the ids were gathered). Read in IN lists of
	// 500, so a fleet-sized list never meets a dialect's parameter limit.
	ListByIDs(ctx context.Context, ids []int64) ([]*domain.User, error)
	// ListServiceHolds returns every account whose service axis carries
	// exactly reason (non-empty, ErrValidation otherwise), with the time the
	// hold was written — service_disabled_at read the way GetByID reads it,
	// 0 when NULL — ascending by id. The risk center's geo_auto source: the
	// hold is state of the users row, so it is read from there, exactly,
	// rather than from best-effort records.
	ListServiceHolds(ctx context.Context, reason domain.AutoDisabledReason) ([]ServiceHold, error)

	// ---- 2FA / TOTP (column-scoped; secret encrypted at rest, codes hashed) ----
	// SetTOTP writes the secret + enabled flag + recovery-code hashes.
	SetTOTP(ctx context.Context, userID int64, secret string, enabled bool, recoveryHashes []string) error
	// GetTOTP returns the decrypted secret, enabled flag, and recovery hashes.
	GetTOTP(ctx context.Context, userID int64) (secret string, enabled bool, recoveryHashes []string, err error)
	// SetRecoveryCodes replaces the stored recovery-code hashes.
	SetRecoveryCodes(ctx context.Context, userID int64, recoveryHashes []string) error
	// ConsumeRecoveryCode atomically replaces the stored recovery-code hashes
	// only if they still equal prevHashes (compare-and-swap), returning true when
	// THIS call won the swap. It makes recovery-code redemption single-use even
	// under concurrency: two requests redeeming the same one-time code read the
	// same list, but only the first's CAS matches — the loser sees prevHashes
	// already changed (RowsAffected==0) and must refuse the code.
	ConsumeRecoveryCode(ctx context.Context, userID int64, prevHashes, nextHashes []string) (bool, error)
	// ClearTOTP disables 2FA and wipes the secret + recovery codes.
	ClearTOTP(ctx context.Context, userID int64) error
}

type GroupRepo interface {
	Create(ctx context.Context, g *domain.Group) error
	Update(ctx context.Context, g *domain.Group) error
	Delete(ctx context.Context, id int64) error
	GetByID(ctx context.Context, id int64) (*domain.Group, error)
	GetBySlug(ctx context.Context, slug string) (*domain.Group, error)
	// List returns every group unordered-but-stable (typically id ASC).
	// Kept for the many internal callers that need the full set —
	// render, group-aware reconcile, etc. Admin API uses ListPaged.
	List(ctx context.Context) ([]*domain.Group, error)
	// ListPaged is the admin-API entry point: paged + keyword + sort.
	// Keyword matches slug / name (case-insensitive substring).
	// SortBy recognizes "id" / "name" / "slug" / "created_at"; anything
	// else falls back to "id".
	ListPaged(ctx context.Context, p Pagination) (items []*domain.Group, total int64, err error)
	CountMembers(ctx context.Context, id int64) (int64, error)
	// CountMembersByGroups returns counts for many groups in one query.
	// Eliminates the per-row Count round-trip the admin /groups list
	// would otherwise issue on every render. Missing IDs in the result
	// map mean zero (no rows reference that group_id).
	CountMembersByGroups(ctx context.Context, ids []int64) (map[int64]int64, error)
}

// NodeBareReader is an optional capability of a NodeRepo: reading one node by
// its upstream coordinates WITHOUT the loaded side state (routes, tunnel link
// readiness, probes, line positions) that GetByPanelInbound attaches with
// several further statements. The traffic poll looks a node up once per inbound
// and only reads and writes its counter columns, so it asks for this when the
// repo has it. A caller that reads anything but the node's own columns must use
// GetByPanelInbound. Asserted at the call site, like the other optional
// capabilities, so a repo without it (a test double) is unaffected.
type NodeBareReader interface {
	GetByPanelInboundBare(ctx context.Context, panelID int64, inboundID int) (*domain.Node, error)
}

// NodePanelBareLister is an optional capability of a NodeRepo: the nodes of one
// server, in List's order, WITHOUT the side state List attaches to every node
// of the fleet. The REALITY fingerprint convergence runs on every sync of every
// native Xray server and reads only the stored stream of that server's own
// nodes, so it asks for this when the repo has it. A caller that reads
// anything but a node's own columns must use List. Asserted at the call site,
// like NodeBareReader.
type NodePanelBareLister interface {
	ListByPanelBare(ctx context.Context, panelID int64) ([]*domain.Node, error)
}

type NodeRepo interface {
	Create(ctx context.Context, n *domain.Node) error
	Update(ctx context.Context, n *domain.Node) error
	// UpdateMetadata is the column-scoped writer for the admin-editable
	// identity fields (display_name, server_address, flow, region, tags, relays,
	// ...). It never writes sort_order: that is owned by BatchUpdateSortOrder and
	// ApplySubscriptionOrder, and a caller's copy of it may be stale. Use it instead of Update for the node-edit path so a
	// full-row Save can't roll back poll-owned columns (traffic / health /
	// inbound-config snapshot) to the dialog's stale snapshot.
	UpdateMetadata(ctx context.Context, n *domain.Node) error
	// UpdateTrafficCounters / UpdateHealth are column-scoped writes used by
	// the traffic poll and the health checker respectively. They run on
	// separate goroutines against the same row, so each must touch only its
	// own columns instead of a full-row Save that would clobber the other.
	UpdateTrafficCounters(ctx context.Context, n *domain.Node) error
	// BatchUpdateTrafficCounters runs N UpdateTrafficCounters writes in one
	// transaction. The traffic poll's per-inbound node accounting used to issue
	// one inline counter UPDATE per inbound mid-cycle, bypassing the pollSink
	// batch-flush design (each its own WAL commit / round-trip). The poll now
	// buffers the touched node rows and flushes them here once at end-of-cycle,
	// mirroring BatchUpdateTrafficState on the user side. Same column-scoped
	// write as UpdateTrafficCounters, so it never clobbers the health pass.
	BatchUpdateTrafficCounters(ctx context.Context, nodes []*domain.Node) error
	UpdateHealth(ctx context.Context, n *domain.Node) error
	// UpdateInboundConfig writes only the desired inbound-config snapshot
	// columns, including desired_port/desired_protocol. Same
	// column-scoped rationale as UpdateHealth / UpdateTrafficCounters:
	// snapshot writers (admin create/update, reconcile backfill, post-push
	// capture) must not clobber the health probe's port/HealthState/
	// HealthCheckedAt columns it may be writing concurrently.
	UpdateInboundConfig(ctx context.Context, n *domain.Node) error
	// UpdateObservedEndpoint writes the last reported endpoint without claiming
	// that the full listener configuration has converged.
	// Its narrow value type cannot carry desired values, making the
	// desired/observed ownership boundary enforceable by the compiler.
	UpdateObservedEndpoint(ctx context.Context, nodeID int64, observed domain.NodeObservedEndpoint) error
	// ConfirmAppliedConfig is for a validated full native receipt or a successful
	// synchronous inbound push. Under a row lock it compares the PSP-owned expected
	// intent with the current node, then writes only the observed endpoint and
	// config confirmation state (synced, no pending age). Deleted/rebound/edited
	// nodes are a no-op; storage errors must propagate so confirmation can retry.
	// The expected intent is a guard, not a desired snapshot to persist.
	// changed is false for an already-confirmed receipt as well as a no-op,
	// allowing subscription invalidation only when this write changes state.
	ConfirmAppliedConfig(ctx context.Context, nodeID, panelID int64, expected domain.NodeConfigIntent) (changed bool, err error)
	// UpdateEnabled writes only the `enabled` column. Same column-scoped
	// rationale as the writers above: SetEnabled / DeleteAndSync / reconcile's
	// disappeared-inbound branch flip enabled on a snapshot loaded at cycle
	// start, and a full-row Save there would revert the health/traffic/config
	// columns the concurrent loops are writing.
	UpdateEnabled(ctx context.Context, id int64, enabled bool) error
	// UpdateCertBinding writes only the managed-cert binding columns
	// (cert_source, cert_id). Column-scoped like UpdateHealth so the node-edit
	// cert selection never rolls back poll/health/config columns.
	UpdateCertBinding(ctx context.Context, nodeID int64, source domain.CertSource, certID int64) error
	// ListByCertID returns the psp_managed nodes bound to the given certificate
	// — the reverse lookup the renewal worker uses to re-deploy a renewed cert.
	ListByCertID(ctx context.Context, certID int64) ([]*domain.Node, error)
	// BatchUpdateSortOrder rewrites Node.SortOrder for every (id, sort_order)
	// pair in a single transaction. Driven by the drag-to-reorder UI in the
	// admin node list — a one-shot N-row update is cheaper than N round-trips
	// of Update and keeps the table consistent if the call is interrupted
	// mid-flight.
	BatchUpdateSortOrder(ctx context.Context, updates []NodeSortUpdate) error
	// ApplySubscriptionOrder writes the complete subscription order in ONE
	// transaction: nodes.sort_order for every direct line, nodes_separator.
	// sort_order for every separator, and the full set of relay-line positions
	// (all existing position rows are replaced by the ones given). It replaces
	// the two non-atomic reorder calls for the line-aware admin list, and is
	// column-scoped on every table it touches. The caller (node.Service) has
	// already validated the set against the current state.
	ApplySubscriptionOrder(ctx context.Context, w SubscriptionOrderWrite) error
	Delete(ctx context.Context, id int64) error
	GetByID(ctx context.Context, id int64) (*domain.Node, error)
	GetByPanelInbound(ctx context.Context, panelID int64, inboundID int) (*domain.Node, error)
	List(ctx context.Context) ([]*domain.Node, error)
	ListEnabled(ctx context.Context) ([]*domain.Node, error)
	// ListPaged is the admin-API entry point. Keyword matches
	// display_name / server_address / region / one of the tags (case-
	// insensitive substring). SortBy recognizes "id" / "display_name" /
	// "sort_order" / "created_at" / "panel_id"; default "sort_order".
	ListPaged(ctx context.Context, p Pagination) (items []*domain.Node, total int64, err error)
}

// RealityFingerprintCASRepo is the narrow migration writer for an existing
// REALITY snapshot. It changes only stream_settings and marks sync pending
// if the node still has the stream settings observed by the caller. A concurrent
// admin edit makes changed false, so the next version observation can retry
// against the new snapshot without overwriting any of its other fields.
type RealityFingerprintCASRepo interface {
	CompareAndSwapRealityStream(ctx context.Context, panelID, nodeID int64, observedStream, normalizedStream string) (changed bool, err error)
}

// NodeSortUpdate is one (node_id, sort_order) pair for BatchUpdateSortOrder.
type NodeSortUpdate struct {
	NodeID    int64
	SortOrder int
}

// SubscriptionOrderWrite is one atomic subscription reorder. Lines carries
// relay lines only: the direct line's place is its node's sort_order (Nodes).
type SubscriptionOrderWrite struct {
	Nodes      []NodeSortUpdate
	Separators []SeparatorSortUpdate
	Lines      []LinePositionWrite
}

// LinePositionWrite is the explicit place of one relay line on the shared sort
// scale (see domain.PlaceFloatingLines).
type LinePositionWrite struct {
	NodeID    int64
	LineID    string
	SortOrder int
}

// SeparatorRepo backs the dedicated `nodes_separator` table introduced in
// v3.0.0-beta.7 (see docs/ARCHITECTURE.md §16.4 / domain.SeparatorEntry).
// Trivial CRUD — separators have no business state beyond the row itself,
// so the service layer keeps these methods as 1-to-1 pass-throughs onto
// node.Service rather than building a separate package.
type SeparatorRepo interface {
	Create(ctx context.Context, s *domain.SeparatorEntry) error
	Update(ctx context.Context, s *domain.SeparatorEntry) error
	Delete(ctx context.Context, id int64) error
	GetByID(ctx context.Context, id int64) (*domain.SeparatorEntry, error)
	List(ctx context.Context) ([]*domain.SeparatorEntry, error)
	// ListPaged is the admin-API entry point. Keyword matches
	// display_name; SortBy recognizes "id" / "display_name" /
	// "sort_order" / "created_at"; default "sort_order".
	ListPaged(ctx context.Context, p Pagination) (items []*domain.SeparatorEntry, total int64, err error)
	// ListEnabled is the render-time hot path: returns rows with
	// enabled=true sorted by sort_order ascending. The render layer
	// filters per-group on top via SeparatorEntry.VisibleForNodes.
	ListEnabled(ctx context.Context) ([]*domain.SeparatorEntry, error)
	// BatchUpdateSortOrder rewrites sort_order for every listed
	// separator in one transaction. Powers the drag-to-reorder bar
	// (separator-only — node reorder is on NodeRepo).
	BatchUpdateSortOrder(ctx context.Context, updates []SeparatorSortUpdate) error
}

// SeparatorSortUpdate mirrors NodeSortUpdate for the separator side of
// the reorder API split.
type SeparatorSortUpdate struct {
	SeparatorID int64
	SortOrder   int
}

type OwnershipRepo interface {
	Add(ctx context.Context, e *domain.XUIClientEntry) error
	Remove(ctx context.Context, id int64) error
	RemoveByMatch(ctx context.Context, panelID int64, inboundID int, email string) error
	GetByMatch(ctx context.Context, panelID int64, inboundID int, email string) (*domain.XUIClientEntry, error)
	ListByUser(ctx context.Context, userID int64) ([]*domain.XUIClientEntry, error)
	// DistinctUserIDs returns every user_id still holding a legacy ownership row
	// (the not-yet-migrated set). Empty = shared-client migration complete. V3-only.
	DistinctUserIDs(ctx context.Context) ([]int64, error)
	// DropIfMigrated drops the user_xui_clients table once the migration has
	// emptied it; done=true means no further attempt is needed. V3-only.
	DropIfMigrated(ctx context.Context) (done bool, err error)
	// ListByUsers is the batched form of ListByUser. PollOnce calls it once
	// at the top of each cycle to bucket every user's ownership rows in a
	// single SQL roundtrip instead of N. Mirrors TrafficRepo.LatestForUsers's
	// shape (input slice, output map keyed by lookup key) — users absent from
	// the result map have no ownership rows. Empty input returns an empty
	// non-nil map so callers don't need a nil guard.
	ListByUsers(ctx context.Context, userIDs []int64) (map[int64][]*domain.XUIClientEntry, error)
	ListByInbound(ctx context.Context, panelID int64, inboundID int) ([]*domain.XUIClientEntry, error)
	Exists(ctx context.Context, panelID int64, inboundID int, email string) (bool, error)
	// UpdateUUID rewrites client_uuid for the row identified by the unique
	// (panel_id, inbound, email) triple. Used by the UUID-rotation flow so the
	// ownership table tracks the same uuid that's now in 3X-UI.
	UpdateUUID(ctx context.Context, panelID int64, inboundID int, email, newUUID string) error
	// UpdateCounters persists the LifetimeXxx + LastRawXxx fields for one
	// ownership row. Called by the traffic poll once per cycle per client so
	// the next cycle's monotonicDelta has a fresh baseline. Updates only the
	// counter columns to keep the write narrow.
	UpdateCounters(ctx context.Context, e *domain.XUIClientEntry) error
	// BatchUpdateCounters runs N UpdateCounters writes in one transaction
	// for the traffic poll's end-of-cycle flush. Same SQLite-commit
	// collapsing rationale as UserRepo.BatchUpdateTrafficState; same
	// per-row column scope as the single-row UpdateCounters.
	BatchUpdateCounters(ctx context.Context, items []*domain.XUIClientEntry) error
}

// PSPClientRepo persists the v3.9.0 first-class client model: domain.PSPClient
// (stable identity = its database-minted ID; email and credClass are mutable
// attributes) plus its PSPClientInbound attachment junction. It is PSP's mirror of 3X-UI's
// clients + client_inbounds tables and supersedes OwnershipRepo's per-(user,
// node) rows; the two coexist during the v3.9.0 migration window (sync / render
// / reconcile move onto this repo in later phases). Added dormant in P4.0 — no
// service wires it yet.
type PSPClientRepo interface {
	// Create mints a new stable row ID. UpdateDefinition requires that ID and
	// updates only mutable definition/credential columns, preserving counters.
	// Keeping these operations separate makes it impossible for a mutable email
	// to silently choose between INSERT and UPDATE again.
	Create(ctx context.Context, c *domain.PSPClient) (int64, error)
	UpdateDefinition(ctx context.Context, c *domain.PSPClient) error
	// UpdateDesiredLifecycleByUser is the single column-scoped minter for the
	// lifecycle carried by all of a user's stable client rows.
	UpdateDesiredLifecycleByUser(ctx context.Context, userID int64, lifecycle domain.UserLifecycle) error
	GetByID(ctx context.Context, id int64) (*domain.PSPClient, error)
	GetByEmail(ctx context.Context, panelID int64, email string) (*domain.PSPClient, error)
	ListByUser(ctx context.Context, userID int64) ([]*domain.PSPClient, error)
	// ListAll returns every psp_client — used by the Stage-1 reconcile pass to
	// provision all shared clients in 3X-UI.
	ListAll(ctx context.Context) ([]*domain.PSPClient, error)
	// DeleteByID removes the stable client row and its attachment rows.
	DeleteByID(ctx context.Context, id int64) error

	// SetInbounds reconciles the attachment set to the desired nodes via an
	// additive diff: remove undesired, insert missing as pending, keep surviving
	// rows so their per-attachment convergence state is preserved.
	// An empty slice detaches the client from everything locally.
	SetInbounds(ctx context.Context, clientID int64, inbounds []domain.PSPClientInbound) error
	ListInbounds(ctx context.Context, clientID int64) ([]domain.PSPClientInbound, error)
	// UpdateInboundState is the sole narrow writer of observed convergence. The
	// native adapter supplies its applied version; legacy panel read-back uses
	// version zero. No-op if the attachment row is absent.
	UpdateInboundState(ctx context.Context, inbound domain.PSPClientInbound) error

	// UpdateCounters / BatchUpdateCounters are the narrow counter-only writes for
	// the traffic poll's end-of-cycle flush, mirroring OwnershipRepo.
	UpdateCounters(ctx context.Context, c *domain.PSPClient) error
	BatchUpdateCounters(ctx context.Context, items []*domain.PSPClient) error
}

// NodeAgentRepo persists native-agent identity and the three independent
// desired/applied streams. MintStream accepts canonical JSON and performs the
// compare-before-CAS rule: identical content returns minted=false and never
// advances DesiredVersion.
type NodeAgentRepo interface {
	Create(ctx context.Context, agent *domain.NodeAgent) error
	List(ctx context.Context) ([]*domain.NodeAgent, error)
	ListByPanelIDs(ctx context.Context, panelIDs []int64) ([]*domain.NodeAgent, error)
	GetByAgentID(ctx context.Context, agentID string) (*domain.NodeAgent, error)
	GetByCredentialSHA256(ctx context.Context, digest string) (*domain.NodeAgent, error)
	GetByPanelID(ctx context.Context, panelID int64) (*domain.NodeAgent, error)
	UpdateCoreSelection(ctx context.Context, agentID string, engine domain.NodeCoreEngine, version string, allowRestrictedReality bool) error
	UpdateCoreObservation(ctx context.Context, agentID string, engine domain.NodeCoreEngine) error
	UpdateProtocolObservation(ctx context.Context, agentID string, protocolVersion int, capabilities []string, observedAt time.Time) error
	// RecordProtocolRefusal records an authenticated report this panel refused at
	// the wire boundary. It writes columns disjoint from the observation and does
	// not touch last_seen; an accepted report clears them.
	RecordProtocolRefusal(ctx context.Context, agentID string, protocolVersion int, reason string, refusedAt time.Time) error
	TouchLastSeen(ctx context.Context, agentID string, seenAt time.Time) error
	GetStream(ctx context.Context, agentID string, stream domain.NodeAgentStreamName) (*domain.NodeAgentStream, error)
	ListStreams(ctx context.Context, agentID string) ([]*domain.NodeAgentStream, error)
	MintStream(ctx context.Context, agentID string, stream domain.NodeAgentStreamName, canonicalBody []byte, now time.Time) (*domain.NodeAgentStream, bool, error)
	// RecordApplied stores what the agent reports holding for one stream. A
	// report that is AHEAD of the panel (a restored database) moves the agent to
	// a new epoch and returns rebuilt=true, but only when allowRebuild is set:
	// the caller owns the rate limit, so a misbehaving agent cannot make the
	// panel rebuild on every poll. A refused rebuild is an ErrConflict.
	RecordApplied(ctx context.Context, agentID string, stream domain.NodeAgentStreamName, epoch, version uint64, etag string, seenAt time.Time, allowRebuild bool) (rebuilt bool, err error)
}

// NativeAgentProvisioningRepo atomically creates and retires the local panel
// identity plus its one native agent. Authentication uses only the digest;
// recoverable credentials cross this narrow admin-only boundary, never the
// ordinary NodeAgent/domain read side. Secret writes require at-rest encryption.
type NativeAgentProvisioningRepo interface {
	Create(ctx context.Context, panel *domain.XUIPanel, agent *domain.NodeAgent) error
	// CreateWithCredential stores the verifier and its encrypted recoverable
	// value in the same transaction as the new panel, agent and streams.
	CreateWithCredential(ctx context.Context, panel *domain.XUIPanel, agent *domain.NodeAgent, raw string) error
	// Digest-only rotation deliberately clears any previously recoverable value.
	RotateCredential(ctx context.Context, panelID int64, credentialSHA256 string) (*domain.NodeAgent, error)
	RotateCredentialWithSecret(ctx context.Context, panelID int64, raw string) (*domain.NodeAgent, error)
	// StoreCredential backfills an existing verifier without changing identity
	// or rotating it. A mismatched raw credential returns domain.ErrConflict.
	StoreCredential(ctx context.Context, panelID int64, raw string) error
	// GetCredential returns domain.ErrNotFound for digest-only legacy records;
	// it never reconstructs/rotates a missing secret or accepts plaintext storage.
	GetCredential(ctx context.Context, panelID int64) (string, error)
	DeleteConverged(ctx context.Context, panelID int64) error
}

type NodeAgentIssueFilter struct {
	Pagination
	AgentID      string
	Code         string
	Acknowledged *bool
	View         domain.NodeAgentIssueView
}

// NodeAgentIssueRepo is the durable handoff from node-owned observations to
// operators. RecordBatch is idempotent by (agent, code, key, detail): a replay
// advances LastSeenAt but never creates duplicate rows or clears review state.
type NodeAgentIssueRepo interface {
	RecordBatch(ctx context.Context, agentID string, issues []domain.NodeAgentIssue, seenAt time.Time) error
	GetByID(ctx context.Context, id int64) (*domain.NodeAgentIssue, error)
	List(ctx context.Context, filter NodeAgentIssueFilter) (items []*domain.NodeAgentIssue, total int64, err error)
	Acknowledge(ctx context.Context, id int64, acknowledgedAt time.Time) error
}

// NodeAgentIssueServer contains only public display metadata, never credentials.
// It is not part of an issue's durable identity or acknowledgement state.
type NodeAgentIssueServer struct {
	ServerID   int64
	ServerName string
}

// NodeAgentIssueServerRepo optionally enriches an issue page in one batch.
// Keeping this outside the mandatory issue contract preserves lightweight
// repositories and allows the inbox to remain usable when labels are unavailable.
type NodeAgentIssueServerRepo interface {
	ListIssueServers(ctx context.Context, agentIDs []string) (map[string]NodeAgentIssueServer, error)
}

// NodeAgentTaskOfferSupport is derived from one current report, never the
// latest-full observation cache. Expiry is infrastructure, not a task kind.
type NodeAgentTaskOfferSupport struct {
	EligibleKinds  []string
	SupportsExpiry bool
}

// NodeAgentTaskRepo is the independent durable coordinator for calls executed
// by native nodes. It must not share sync_tasks: offered work is deliberately
// replayed until one immutable terminal result is accepted.
type NodeAgentTaskRepo interface {
	// CreateOrGet makes HTTP/API retries safe. Equal immutable input returns the
	// existing row; reusing either a task ID or idempotency key for different
	// input returns domain.ErrConflict. New rows are admitted atomically under
	// a per-agent queued+offered count/raw-input-byte quota; exhaustion returns
	// domain.ErrResourceExhausted, but an exact replay still succeeds at capacity.
	// Exact task-ID replays must also match the immutable Lifecycle snapshot.
	// An idempotency-key alias returns the original task and original snapshot;
	// it never recomputes its deadline or protection floor from today's policy.
	CreateOrGet(ctx context.Context, task *domain.NodeAgentTask) (stored *domain.NodeAgentTask, created bool, err error)
	GetByTaskID(ctx context.Context, taskID string) (*domain.NodeAgentTask, error)
	// ActiveByKind returns the agent's non-terminal task of one kind, or nil when
	// there is none.
	//
	// IT EXISTS BECAUSE THE IDEMPOTENCY KEY CANNOT EXPRESS THIS RULE. Section
	// 13.1 says an agent has at most one active diagnostic task, merged at the
	// producer — but a diagnostic's identity is the MACHINE, not the request:
	// two calls asking for different sections are still one question about one
	// host. A per-agent key merges equal input, which is too narrow, and a
	// per-request key conflicts on different input, which is wrong the other
	// way. Newest-first by creation so a caller that finds one returns the task
	// it would have created.
	ActiveByKind(ctx context.Context, agentID, kind string) (*domain.NodeAgentTask, error)
	// GetQuarantinedResult returns complete, integrity-validated agent-local
	// evidence, never an authoritative task outcome.
	GetQuarantinedResult(ctx context.Context, agentID, taskID string) (*domain.NodeAgentTaskResultQuarantine, error)
	// Offer atomically marks queued rows as offered and returns both new and
	// previously-offered rows without dispatch closure or agent-local quarantined
	// evidence, in stable creation order. Only support.EligibleKinds may be returned; an
	// empty set offers nothing. maxTaskJSONBytes is the exact
	// budget for the encoded JSON task array inside the already-built response,
	// so only rows that can actually be sent are marked offered.
	// Protected requests also require SupportsExpiry from this same report.
	// At/after their immutable deadline, close dispatch only; never manufacture
	// a terminal result, erase evidence or release unresolved active quota.
	// Expiry closure still runs when support or the payload budget is empty.
	Offer(ctx context.Context, agentID string, support NodeAgentTaskOfferSupport, limit, maxTaskJSONBytes int, offeredAt time.Time) ([]*domain.NodeAgentTask, error)
	// CompleteBatch validates every result under the agent owner lock and locks
	// only that agent's known task rows. Equal terminal replays are no-ops.
	// Unknown results are durably quarantined; matching queued results also close
	// dispatch without completing the task. Cross-agent, identity,
	// terminal/evidence conflicts, or quarantine
	// quota exhaustion roll back the complete batch, including normal results.
	CompleteBatch(ctx context.Context, agentID string, results []domain.NodeAgentTaskResult, completedAt time.Time) error
}

// NativeDesiredClient is one stable PSP client and its desired listener
// attachments, captured in the same database snapshot as NativeDesiredSnapshot.Nodes.
type NativeDesiredClient struct {
	Client   *domain.PSPClient
	Inbounds []domain.PSPClientInbound
}

// NativeDesiredSnapshot is the transactionally consistent config/roster
// closure used to mint the native agent's independently-versioned streams.
type NativeDesiredSnapshot struct {
	Nodes   []*domain.Node
	Clients []NativeDesiredClient
}

type NativeDesiredSnapshotRepo interface {
	Load(ctx context.Context, panelID int64) (*NativeDesiredSnapshot, error)
}

// NodeHostMetricRepo persists and reads node host telemetry.
//
// ONE PORT FOR ALL FOUR TABLES, deliberately. The latest snapshot, the minute
// history, the interface rows and the hourly aggregates are written together and
// read together, and splitting them into four ports would mean four
// repositories that could not share a transaction — so a latest row could commit
// while the history it came from rolled back, leaving the detail view describing
// a sample the charts never saw.
//
// The repository does NOT accept protocol types or raw JSON. The service layer
// validates the wire payload and converts it; nothing here has to know what the
// agent sent.
type NodeHostMetricRepo interface {
	// Persist is the single write path: latest, an optional history row, and the
	// interfaces that accompany it, in one transaction.
	Persist(ctx context.Context, request domain.NodeHostPersistRequest) (domain.NodeHostPersistResult, error)

	Latest(ctx context.Context, agentID string) (*domain.NodeHostObservation, error)

	// LatestBatchByPanelIDs is the list view's one query. It exists because the
	// server list is paginated and a per-row snapshot read is the N+1 the spec
	// forbids; the returned map omits servers with no telemetry.
	LatestBatchByPanelIDs(ctx context.Context, panelIDs []int64) (map[int64]domain.NodeHostSummary, error)

	// RawRange returns minute samples in received_at order.
	//
	// includePredecessor additionally returns the newest row BEFORE from, which
	// the caller needs as the differencing baseline: a rate needs two samples,
	// and without the one before the window the first point of every chart would
	// have nothing to subtract. The extra row is a baseline, not a data point —
	// the caller must not plot it.
	RawRange(ctx context.Context, agentID string, from, to time.Time, includePredecessor bool) ([]domain.NodeHostMetricSample, error)

	// InterfaceRange returns one interface's rows. The interface is named rather
	// than indexed because a renumbered interface is a different series to a
	// reader, and the name is what the URL carries.
	InterfaceRange(ctx context.Context, agentID, interfaceName string, from, to time.Time) ([]domain.NodeInterfaceMetricSample, error)

	HourlyRange(ctx context.Context, agentID string, from, to time.Time) ([]domain.NodeHostMetricHourly, error)

	// UpsertHourly is idempotent: recomputing the same bucket writes the same
	// bytes, which the rollup relies on to be safe to re-run before a prune.
	UpsertHourly(ctx context.Context, rows []domain.NodeHostMetricHourly) error

	// DeleteByAgentID removes every row for one agent. It is transactional, and
	// it exists because nothing else would clean up after a deleted node.
	DeleteByAgentID(ctx context.Context, agentID string) error

	Prune(ctx context.Context, request domain.NodeHostPruneRequest) (domain.NodeHostPruneResult, error)

	// AgentIDs lists the agents that have raw history.
	//
	// It is here because the rollup cannot otherwise enumerate its work: raw
	// samples are keyed by agent, and there is no table to walk that would name
	// the agents with data worth aggregating. Without it the rollup could only
	// run for agents some OTHER caller happened to name.
	AgentIDs(ctx context.Context) ([]string, error)

	// InterfaceNames lists the interface names one agent has rows for.
	//
	// The rollup reads interface history by name because that is the shape the
	// (agent, name, received_at) index supports, and it has to discover the names
	// from somewhere: they are the host's layout, which no configuration knows.
	InterfaceNames(ctx context.Context, agentID string) ([]string, error)
}

type TrafficRepo interface {
	Insert(ctx context.Context, s *domain.TrafficSnapshot) error
	LatestForUser(ctx context.Context, userID int64) (*domain.TrafficSnapshot, error)
	// LatestForUsers is the batched form of LatestForUser. Pre-fetched
	// ONCE at the top of PollOnce so the per-user inner loop's prev-
	// snapshot lookup is a map[int64] read instead of N SELECTs. The
	// returned map omits users with no prior snapshot (the caller treats
	// absence the same as LatestForUser's ErrNotFound). Single SQL
	// statement; relies on the (user_id, captured_at) composite index.
	LatestForUsers(ctx context.Context, userIDs []int64) (map[int64]*domain.TrafficSnapshot, error)
	LastBefore(ctx context.Context, userID int64, before time.Time) (*domain.TrafficSnapshot, error)
	// LastBeforeForUsers is the batched form of LastBefore. The admin
	// /traffic/top dashboard previously issued one LastBefore per user
	// (for the today-baseline lookup) on top of one LatestForUser per
	// user — at page_size=100 that was 200+ round-trips per /top click.
	// Single SQL query with the same MAX(id) pattern LatestForUsers uses.
	LastBeforeForUsers(ctx context.Context, userIDs []int64, before time.Time) (map[int64]*domain.TrafficSnapshot, error)
	ListByUser(ctx context.Context, userID int64, since, until time.Time) ([]*domain.TrafficSnapshot, error)
	// ListHourlyByUser returns the user's rolled-up hourly delta buckets in
	// [since, until). This is the long-window source for the traffic chart —
	// raw is kept only ~7 days, the hourly table out to TrafficHistoryDays.
	ListHourlyByUser(ctx context.Context, userID int64, since, until time.Time) ([]domain.HourlyTraffic, error)
	// SumHourlyAllUsers returns the per-bucket SUM of EVERY user's hourly rows in
	// [since, until), one row per bucket_start. Backs the all-scope traffic chart
	// in a single GROUP BY query instead of a per-user ListHourlyByUser N+1.
	SumHourlyAllUsers(ctx context.Context, since, until time.Time) ([]domain.HourlyTraffic, error)
	// LastBeforeForUserClients returns, for one user, the most recent client
	// snapshot strictly before `before` per (panel, inbound, email) client —
	// keyed by domain.ClientMatchKey. Backs the per-node usage view's "today"
	// column (before = local start-of-day). Clients with no prior snapshot are
	// absent from the map. Single SQL query over idx_client_time.
	LastBeforeForUserClients(ctx context.Context, userID int64, before time.Time) (map[string]*domain.ClientTrafficSnapshot, error)
	InsertClient(ctx context.Context, s *domain.ClientTrafficSnapshot) error
	// InsertBatch / InsertClientBatch consolidate per-poll snapshot writes
	// into a single SQL roundtrip (GORM CreateInBatches). Used by
	// PollOnce's end-of-cycle flush; per-event callers stay on the
	// single-row Insert/InsertClient methods.
	InsertBatch(ctx context.Context, snaps []*domain.TrafficSnapshot) error
	InsertClientBatch(ctx context.Context, snaps []*domain.ClientTrafficSnapshot) error
	// PruneBefore deletes rows from both traffic_snapshots and
	// client_traffic_snapshots older than cutoff. Mirrors the AuditRepo /
	// SubLogRepo retention pattern. Returns deleted row count summed across
	// both tables.
	PruneBefore(ctx context.Context, cutoff time.Time) (int64, error)
	// PruneHourlyBefore deletes rows from traffic_snapshots_hourly and
	// client_traffic_snapshots_hourly older than cutoff. The raw and hourly
	// tables get different retentions (raw covers "today + buffer", hourly
	// covers the admin-tunable chart depth), so they prune through separate
	// methods.
	PruneHourlyBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

type NodeTrafficRepo interface {
	Insert(ctx context.Context, s *domain.NodeTrafficSnapshot) error
	LatestForNode(ctx context.Context, nodeID int64) (*domain.NodeTrafficSnapshot, error)
	// LatestForNodes / LastBeforeForNodes mirror TrafficRepo's batched
	// user-side forms; the admin /traffic/nodes/top dashboard uses them
	// to avoid the per-node N+1 the loop did pre-fix.
	LatestForNodes(ctx context.Context, nodeIDs []int64) (map[int64]*domain.NodeTrafficSnapshot, error)
	LastBefore(ctx context.Context, nodeID int64, before time.Time) (*domain.NodeTrafficSnapshot, error)
	LastBeforeForNodes(ctx context.Context, nodeIDs []int64, before time.Time) (map[int64]*domain.NodeTrafficSnapshot, error)
	ListByNode(ctx context.Context, nodeID int64, since, until time.Time) ([]*domain.NodeTrafficSnapshot, error)
	// ListHourlyByNode returns the node's rolled-up hourly delta buckets in
	// [since, until) — the long-window source for NodeHistoryFor.
	ListHourlyByNode(ctx context.Context, nodeID int64, since, until time.Time) ([]domain.HourlyTraffic, error)
	// SumHourlyAllNodes returns the per-bucket SUM of EVERY node's hourly rows in
	// [since, until), one row per bucket_start. Backs the all-scope node traffic
	// chart in a single GROUP BY query instead of a per-node ListHourlyByNode N+1.
	SumHourlyAllNodes(ctx context.Context, since, until time.Time) ([]domain.HourlyTraffic, error)
	// SumHourlyForNodes is SumHourlyAllNodes narrowed to a set of nodes: one
	// server's listeners, or one series of the split chart. An empty set is no
	// rows, never every node's.
	SumHourlyForNodes(ctx context.Context, nodeIDs []int64, since, until time.Time) ([]domain.HourlyTraffic, error)
	// SumTotalsByNode returns each node's total bytes over [since, until), keyed
	// by node id (a node with no rows is absent). The split chart ranks its
	// series from this before it reads any of them.
	SumTotalsByNode(ctx context.Context, since, until time.Time) (map[int64]int64, error)
	// InsertBatch consolidates per-poll node snapshot writes; mirrors the
	// TrafficRepo equivalent.
	InsertBatch(ctx context.Context, snaps []*domain.NodeTrafficSnapshot) error
	// PruneBefore deletes node_traffic_snapshots rows older than cutoff.
	PruneBefore(ctx context.Context, cutoff time.Time) (int64, error)
	// PruneHourlyBefore deletes node_traffic_snapshots_hourly rows older
	// than cutoff. See TrafficRepo.PruneHourlyBefore for the rationale.
	PruneHourlyBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

type AuditRepo interface {
	Insert(ctx context.Context, e *domain.AuditEntry) error
	List(ctx context.Context, filter AuditFilter) (items []*domain.AuditEntry, total int64, err error)
	Clear(ctx context.Context) error
	DeleteBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

// AuthEventRepo stores the first-class authentication-event log (logins across
// every method, success + failure). DeleteBefore drives retention.
type AuthEventRepo interface {
	Insert(ctx context.Context, e *domain.AuthEvent) error
	List(ctx context.Context, filter AuthEventFilter) (items []*domain.AuthEvent, total int64, err error)
	DeleteBefore(ctx context.Context, cutoff time.Time) (int64, error)
	// RecentAuthFailures counts genuine credential failures
	// (reason=invalid_credentials) for a scope since `since`, and returns the
	// timestamp of the most recent one (zero when count==0). A non-empty ip
	// and/or upn narrows the scope; pass "" for a dimension to ignore it
	// (ip+upn = the ip_upn lockout scope; ip alone = the ip scope). Drives the
	// login guard's captcha-trigger and account-lockout decisions; deliberately
	// excludes locked_out / disabled / server-error failures so a locked-out
	// source's retries can't keep pushing the lock window forward.
	RecentAuthFailures(ctx context.Context, ip, upn string, since time.Time) (count int64, lastAt time.Time, err error)
	// RecentUserFailures counts failure events for ONE user with the given reason
	// since `since` (across all source IPs), and returns the most recent matching
	// timestamp (zero when count==0). Backs the per-account 2FA verification
	// lockout: the threat is a distributed attacker who already has the password
	// grinding TOTP from many IPs, which RecentAuthFailures' IP scope can't catch.
	RecentUserFailures(ctx context.Context, userID int64, reason string, since time.Time) (count int64, lastAt time.Time, err error)
	// CountByReasonSince counts events with the given failure reason since
	// `since`. Drives the notification center's login_security alert (e.g. how
	// many locked_out rejections happened recently = an active brute-force).
	CountByReasonSince(ctx context.Context, reason string, since time.Time) (int64, error)
}

// AuthTokenRepo stores one-time hashed credentials for self-service auth flows
// (password recovery, email verification). Tokens are single-use: Consume*
// atomically marks the row used so it can't be replayed.
type AuthTokenRepo interface {
	Create(ctx context.Context, t *domain.AuthToken) error
	// ConsumeByTokenHash matches a still-valid link token by (purpose,
	// token_hash), marks it used, and returns it. domain.ErrNotFound if none /
	// already used / expired.
	ConsumeByTokenHash(ctx context.Context, purpose, tokenHash string, now time.Time) (*domain.AuthToken, error)
	// ConsumeByUserCode is the OTP equivalent, scoped to a user so a short code
	// can only be guessed against one account.
	ConsumeByUserCode(ctx context.Context, purpose string, userID int64, codeHash string, now time.Time) (*domain.AuthToken, error)
	// DeleteByUserPurpose drops a user's outstanding tokens for a purpose so a
	// freshly-issued one invalidates earlier ones.
	DeleteByUserPurpose(ctx context.Context, userID int64, purpose string) error
	// DeleteExpired prunes expired or already-used rows (retention).
	DeleteExpired(ctx context.Context, cutoff time.Time) (int64, error)
}

// WebAuthnCredentialRepo stores registered passkeys (WebAuthn credentials).
type WebAuthnCredentialRepo interface {
	// Save persists a newly-registered credential (sets ID/CreatedAt back).
	Save(ctx context.Context, c *domain.PasskeyCredential) error
	// FindByUserID lists a user's credentials (profile management, and the
	// WebAuthnCredentials() the library needs for that user).
	FindByUserID(ctx context.Context, userID int64) ([]*domain.PasskeyCredential, error)
	// FindByCredentialID resolves a credential globally by its CredentialID —
	// the credential→user lookup for usernameless (discoverable) login.
	FindByCredentialID(ctx context.Context, credentialID string) (*domain.PasskeyCredential, error)
	// UpdateAfterLogin writes back the post-assertion credential record + sign
	// count, GATED on the new count not regressing (WHERE sign_count <= newCount):
	// a decreasing/equal count signals a cloned authenticator, so the gated write
	// is the anti-clone seam. Returns whether the row advanced.
	UpdateAfterLogin(ctx context.Context, id int64, credential []byte, newSignCount int64, lastUsed time.Time) (bool, error)
	// Rename / Delete are user-scoped (WHERE id=? AND user_id=?) so a caller can
	// only mutate their own credentials.
	Rename(ctx context.Context, id, userID int64, name string) error
	Delete(ctx context.Context, id, userID int64) error
	// DeleteAllByUserID drops every credential for a user — the admin "revoke
	// all passkeys" break-glass. Returns the number of credentials removed.
	DeleteAllByUserID(ctx context.Context, userID int64) (int, error)
	// CountByUserIDs returns the credential count per user for the given ids in one
	// grouped query (admin user-list enrichment without an N+1). Users with none
	// are absent from the map.
	CountByUserIDs(ctx context.Context, userIDs []int64) (map[int64]int, error)
}

type SubLogRepo interface {
	Insert(ctx context.Context, log *domain.SubLog) error
	List(ctx context.Context, filter SubLogFilter) (items []*domain.SubLog, total int64, err error)
	Clear(ctx context.Context) error
	DeleteBefore(ctx context.Context, cutoff time.Time) (int64, error)
	// ScanSince calls fn with every row accessed at or after since, in id order,
	// batch rows at a time (batch<=0 → 5000). fn must not retain the slice; a fn
	// error stops the scan and is returned. fn is never called with an empty
	// slice. Rows carry no user join (UserUPN/UserDisplay/UserGroupID are zero):
	// this is the window read for background aggregation, which holds a whole
	// week of fetches in one pass and must not hold it in memory at once.
	ScanSince(ctx context.Context, since time.Time, batch int, fn func([]domain.SubLog) error) error
	// RecentForUsers returns the given accounts' fetches accessed at or
	// after since, newest first, at most limit rows (limit <= 0 means
	// SubLogRecentMaxRows), without the users join. It serves the risk
	// center's device inference, which reads one page of accounts at a
	// time: more than SubLogRecentMaxUsers ids is a domain.ErrValidation,
	// never a fleet-wide scan. No ids is no rows.
	RecentForUsers(ctx context.Context, userIDs []int64, since time.Time, limit int) ([]domain.SubLog, error)
}

// RecentForUsers' bounds: one page of accounts (the admin lists' page-size
// cap) and the rows one read may hold.
const (
	SubLogRecentMaxUsers = 200
	SubLogRecentMaxRows  = 20000
)

type SyncTaskRepo interface {
	Create(ctx context.Context, task *domain.SyncTask) error
	GetByID(ctx context.Context, id int64) (*domain.SyncTask, error)
	GetActiveByTarget(ctx context.Context, typ domain.SyncTaskType, targetType string, targetID int64) (*domain.SyncTask, error)
	// HasActiveByTargetAny reports whether any task of the given types is
	// pending/running for the target. Single round-trip alternative to
	// looping GetActiveByTarget per type.
	HasActiveByTargetAny(ctx context.Context, types []domain.SyncTaskType, targetType string, targetID int64) (bool, error)
	// ListActiveByTarget returns up to limit pending/running tasks of the given
	// types for ONE target, newest first. Deliberately its own method rather
	// than a List filter: the target filter must be part of the query, and a
	// parameter the generic List path ignores would look like filtering while
	// doing nothing. targetType is required — target IDs are per-kind integers,
	// so user 7 and node 7 collide numerically.
	ListActiveByTarget(ctx context.Context, types []domain.SyncTaskType, targetType string, targetID int64, limit int) ([]*domain.SyncTask, error)
	// ListTerminalByTarget returns up to limit finished tasks of the given types
	// for ONE target, newest finished first. Separate from the active query so
	// each can be separately capped.
	ListTerminalByTarget(ctx context.Context, types []domain.SyncTaskType, targetType string, targetID int64, limit int) ([]*domain.SyncTask, error)
	List(ctx context.Context, filter SyncTaskFilter) (items []*domain.SyncTask, total int64, err error)
	// ListDue returns up to limit pending tasks whose next_run_at has passed,
	// earliest first, restricted to the given types. Each background processor
	// passes exactly the types it dispatches: with one shared untyped window,
	// 20 due rows of one type (a mail burst, a user-task burst) filled the whole
	// batch and starved every other processor, each of which skipped the rows it
	// did not own. An empty types slice owns nothing and returns no rows.
	ListDue(ctx context.Context, now time.Time, types []domain.SyncTaskType, limit int) ([]*domain.SyncTask, error)
	// MarkRunning atomically claims a Pending task (Pending -> Running).
	// claimed is false when no row matched — the task was Canceled by an admin
	// or already claimed by another runner between ListDue and here — so the
	// caller MUST skip executing its (often irreversible) side effect.
	MarkRunning(ctx context.Context, id int64) (claimed bool, err error)
	MarkSucceeded(ctx context.Context, id int64) error
	MarkRetry(ctx context.Context, id int64, lastError string, nextRunAt time.Time) error
	Cancel(ctx context.Context, id int64) error
	RetryNow(ctx context.Context, id int64) error
	ResetRunning(ctx context.Context) error
	// DeleteSucceededBefore prunes succeeded tasks finished before the cutoff.
	// Pending/running/canceled/retrying tasks are left alone — those are
	// either still working or worth keeping for forensic visibility.
	DeleteSucceededBefore(ctx context.Context, cutoff time.Time) (int64, error)
	// DeleteFinished wipes every non-active task (anything not pending or
	// running). Powers the admin's one-click "clear sync tasks" button.
	DeleteFinished(ctx context.Context) (int64, error)
}

type RuleSetRepo interface {
	List(ctx context.Context) ([]*domain.RuleSet, error)
	// ListPaged is the admin-API entry point. Keyword matches slug /
	// name; SortBy recognizes "slug" / "name" / "sort"; default "sort".
	ListPaged(ctx context.Context, p Pagination) (items []*domain.RuleSet, total int64, err error)
	GetBySlug(ctx context.Context, slug string) (*domain.RuleSet, error)
	// Save overwrites unconditionally and sets r.Revision to the new revision.
	Save(ctx context.Context, r *domain.RuleSet) error
	// SaveIfRevision is Save guarded by optimistic concurrency: under the same
	// lock as the write it compares baseRevision with the revision of the
	// bytes currently stored and returns domain.ErrStaleRevision (writing
	// nothing) on mismatch. A slug with no stored rule set is
	// domain.ErrNotFound, like GetBySlug. On success r.Revision is the new one.
	SaveIfRevision(ctx context.Context, r *domain.RuleSet, baseRevision string) error
	Delete(ctx context.Context, slug string) error
}

type TemplateRepo interface {
	List(ctx context.Context) ([]*domain.Template, error)
	// ListPaged is the admin-API entry point. Keyword matches slug /
	// name / client_type; SortBy recognizes "slug" / "name" /
	// "client_type"; default "slug".
	ListPaged(ctx context.Context, p Pagination) (items []*domain.Template, total int64, err error)
	GetBySlug(ctx context.Context, slug string) (*domain.Template, error)
	GetDefault(ctx context.Context, clientType domain.ClientType) (*domain.Template, error)
	Save(ctx context.Context, t *domain.Template) error
	Delete(ctx context.Context, slug string) error
}

// LocaleRepo persists runtime-uploaded UI language packs as one JSON file per
// language under <ConfigDir>/locales/. Packs are additive on top of the three
// compiled-in built-ins (zh-CN / zh-TW / en-US); there is no seed/reset for them.
type LocaleRepo interface {
	// List returns the manifest (codes/names/etags, no translation bodies).
	List(ctx context.Context) ([]domain.LocaleMeta, error)
	// Get returns one full pack, or domain.ErrNotFound.
	Get(ctx context.Context, code string) (*domain.LocalePack, error)
	// Save writes a pack atomically (caller validates structure first).
	Save(ctx context.Context, p *domain.LocalePack) error
	// Delete removes a pack, or domain.ErrNotFound if it doesn't exist.
	Delete(ctx context.Context, code string) error
}

type XUIPanelRepo interface {
	List(ctx context.Context) ([]*domain.XUIPanel, error)
	// ListPaged is the admin-API entry point. Keyword matches name /
	// url / remark / username; SortBy recognizes "id" / "name" /
	// "url" / "panel_version" / "created_at"; default "id".
	ListPaged(ctx context.Context, p Pagination) (items []*domain.XUIPanel, total int64, err error)
	GetByID(ctx context.Context, id int64) (*domain.XUIPanel, error)
	GetByName(ctx context.Context, name string) (*domain.XUIPanel, error)
	Save(ctx context.Context, panel *domain.XUIPanel) error
	Delete(ctx context.Context, id int64) error

	// UpdateVersion writes only the version-identity snapshot columns,
	// not the full row — so a boot-time or admin-triggered version probe
	// doesn't race with an admin editing credentials in another tab and
	// silently revert their save. Mirrors nodes.UpdateHealth in
	// scope-by-column style. checkedAt = nil clears the timestamp
	// (treat as "never probed"); empty version strings carry through
	// untouched so callers can record a failed probe.
	UpdateVersion(ctx context.Context, panelID int64, panelVersion, xrayVersion string, checkedAt *time.Time) error
	// UpdateVersionCheckedAt updates ONLY the timestamp column, leaving
	// panel_version / xray_version untouched. Used by the probe paths
	// when the probe fails: we want to record "we tried at <time>" for
	// the UI's freshness indicator, WITHOUT clobbering a previously-
	// observed valid version with empty strings. Fixes the v3.6.0-beta.6
	// data-loss bug where a transient panel outage during a piggyback
	// probe would wipe the cached version snapshot and downgrade admin
	// UI to "never probed" until the next successful probe.
	UpdateVersionCheckedAt(ctx context.Context, panelID int64, checkedAt time.Time) error
	// UpdateIPLimitEnforcement writes only the two IP-cap probe columns,
	// column-scoped for the same reason as UpdateVersion: the probe runs on a
	// timer and must never roll back credentials an admin edited in between.
	//
	// Called only when the probe produced an ANSWER. A failed probe leaves the
	// last known state alone — a network blip must not turn "enforced" into
	// "unknown", because unknown is what an operator sees when the detector
	// itself is broken and they would go looking for the wrong fault.
	UpdateIPLimitEnforcement(ctx context.Context, panelID int64, state domain.IPLimitEnforcement, probedAt time.Time) error
}

// DetachedClientLister lists the shared-client rows that have no attachment:
// clients of a line the user no longer has, kept until the traffic poll has
// booked their last counters. Optional on PSPClientRepo.
type DetachedClientLister interface {
	DetachedClientIDs(ctx context.Context) (map[int64]bool, error)
	// DeleteIfDetached deletes the row only if it still has no attachment.
	DeleteIfDetached(ctx context.Context, id int64) error
}

// LineUUIDChecker answers whether a client UUID, in domain.LineUUIDKey form,
// is held by a client other than exceptClientID attached to the listener of
// nodeID. Optional on PSPClientRepo; without it no collision is detected.
type LineUUIDChecker interface {
	LineUUIDTaken(ctx context.Context, nodeID int64, uuidKey string, exceptClientID int64) (bool, error)
}

// CertificateRepo persists PSP-managed ACME certificates (cert_source=psp_managed).
type CertificateRepo interface {
	Create(ctx context.Context, c *domain.TLSCertificate) error
	// Update writes the full row — admin-owned fields (name / domains /
	// auto_renew / binding). Do NOT call it from the issuance/renewal worker;
	// use UpdateIssued so a concurrent admin edit isn't reverted.
	Update(ctx context.Context, c *domain.TLSCertificate) error
	// UpdateIssued writes ONLY the issuance-owned columns (cert_pem / key_pem /
	// status / not_before / not_after / fingerprint / last_error). Column-scoped
	// like nodes.UpdateHealth and xui_panels.UpdateVersion so the worker never
	// rolls back an admin edit that landed after it loaded its snapshot.
	UpdateIssued(ctx context.Context, c *domain.TLSCertificate) error
	Delete(ctx context.Context, id int64) error
	GetByID(ctx context.Context, id int64) (*domain.TLSCertificate, error)
	List(ctx context.Context) ([]*domain.TLSCertificate, error)
	ListByStatus(ctx context.Context, status domain.CertStatus) ([]*domain.TLSCertificate, error)
}

// DNSCredentialRepo persists DNS-provider credentials for ACME DNS-01.
type DNSCredentialRepo interface {
	Create(ctx context.Context, c *domain.DNSCredential) error
	Update(ctx context.Context, c *domain.DNSCredential) error
	Delete(ctx context.Context, id int64) error
	GetByID(ctx context.Context, id int64) (*domain.DNSCredential, error)
	List(ctx context.Context) ([]*domain.DNSCredential, error)
}

// ACMEAccountRepo persists admin-managed ACME CA account profiles. (email,
// directory) is unique — the same contact on the same CA is one ACME account.
type ACMEAccountRepo interface {
	Create(ctx context.Context, a *domain.ACMEAccount) error
	// Update saves the admin-editable config (name/email/directory/EAB/keytype).
	// It does NOT touch the lazily-filled AccountKey/Registration — the service
	// clears those separately when the registered identity (email/directory/EAB)
	// changes so the next issuance re-registers.
	Update(ctx context.Context, a *domain.ACMEAccount) error
	Delete(ctx context.Context, id int64) error
	GetByID(ctx context.Context, id int64) (*domain.ACMEAccount, error)
	List(ctx context.Context) ([]*domain.ACMEAccount, error)
	// UpdateRegistration writes back the account key + registration after a
	// successful first registration (the lazy machine fields), leaving config
	// untouched. Used by the issuer write-back path.
	UpdateRegistration(ctx context.Context, id int64, accountKeyPEM, registrationJSON string) error
	// ClearRegistration drops the account key + registration so the next issuance
	// re-registers — used when the admin changes the account's identity.
	ClearRegistration(ctx context.Context, id int64) error
}

// CertEventRepo is the append-only cert issuance/renewal activity log surfaced
// on the Logs page.
type CertEventRepo interface {
	Create(ctx context.Context, e *domain.CertEvent) error
	// ListPaged returns events newest-first plus the total count.
	ListPaged(ctx context.Context, limit, offset int) ([]*domain.CertEvent, int64, error)
	PruneOlderThan(ctx context.Context, cutoff time.Time) (int64, error)
}

// UISettings holds runtime-editable UI preferences. They live in the DB so
// admin edits don't touch infrastructure fields.
type UISettings struct {
	LoginMode string `yaml:"login_mode" json:"login_mode"`
	// SiteTitle is the brand name displayed in the sidebar, header, and
	// login page. Defaults to "Kazuha Hub Passwall".
	SiteTitle string `yaml:"site_title" json:"site_title"`
	// AppTitle is the application/product name shown next to the logo in
	// the top-left brand area and on login pages. Defaults to "Passwall".
	AppTitle string `yaml:"app_title" json:"app_title"`
	// (BrandName, below, derives the human-facing brand string from these.)
	// IconURL is the browser tab / PWA icon URL. Empty falls back to the
	// bundled avatar-style icon.
	IconURL string `yaml:"icon_url" json:"icon_url"`
	// LogoURL is a URL to a custom logo image for light backgrounds.
	// When empty, the bundled default logo is used.
	LogoURL string `yaml:"logo_url" json:"logo_url"`
	// LogoURLDark is a URL to a custom logo for dark backgrounds.
	// Falls back to LogoURL if empty.
	LogoURLDark string `yaml:"logo_url_dark" json:"logo_url_dark"`
	// EmailDomain is the suffix used when building the 3X-UI client.email
	// for every panel user (local + SSO, no distinction). Format is
	// "u<userID>-n<nodeID>@<domain>". Defaults to "psp.local".
	EmailDomain string `yaml:"email_domain" json:"email_domain"`
	// AuditRetentionDays controls automatic audit cleanup. 0 means never
	// delete audit entries automatically.
	AuditRetentionDays int `yaml:"audit_retention_days" json:"audit_retention_days"`
	// SubBaseURL is the panel's public base URL used to render absolute
	// subscription URLs ("<base>/sub/<token>"). Empty falls back to relative
	// paths.
	SubBaseURL string `yaml:"sub_base_url" json:"sub_base_url"`
	// PanelPath is an optional URL prefix for the management SPA and API.
	// Empty keeps the historical root deployment; subscriptions remain root-level.
	PanelPath string `yaml:"panel_path" json:"panel_path"`
	// Timezone is the IANA name (e.g. "Asia/Shanghai", "America/Los_Angeles")
	// used for system-level time calculations: monthly/quarterly traffic
	// resets, user expire_at "X days from now" math, and as the default
	// timezone for the admin traffic chart. Empty falls back to the server
	// process's time.Local so existing installs keep working unchanged.
	// User-facing views (subscription page, /user/me) stay on the browser's
	// timezone — this knob is only for the system "calendar day" boundary.
	Timezone string `yaml:"timezone" json:"timezone"`

	// ---- Runtime tuning (liveness differs by consumer) ----
	// Background cron intervals; minutes. 0 keeps the previous default. The
	// traffic interval is boot-resolved; reconcile re-reads its interval.
	CronTrafficPullMinutes int `json:"cron_traffic_pull_minutes"`
	CronReconcileMinutes   int `json:"cron_reconcile_minutes"`
	// NodePollSeconds controls the native agent's sync heartbeat. Zero keeps
	// the 30-second product default; PSP sends the effective value in every
	// response so agents retain no independent polling policy.
	NodePollSeconds int `json:"node_poll_seconds"`
	// FullReportSeconds is the native-agent full-enumeration cadence. It is
	// independent from the sync heartbeat: lowering it spends bandwidth for a
	// fresher fleet-wide traffic numerator and therefore a tighter quota
	// overburn bound. Zero is an intentional fail-safe value meaning every sync
	// report is full; an absent setting defaults to 60 seconds in the KV repo.
	FullReportSeconds int `json:"full_report_seconds"`
	// Native-task evidence policy, in elapsed 24-hour days. Missing settings
	// default to 30/30/90; explicit values must form a valid lifecycle policy.
	// These use global/product policy, not Load caller fallbacks. They select
	// policy for new tasks and never shorten existing protection. They do not
	// enable task execution or cleanup: those
	// require immutable per-task policy/deadline and the lifecycle rollout gates.
	NodeTaskOfflineReconcileDays int `json:"node_task_offline_reconcile_days"`
	NodeTaskBackupRestoreDays    int `json:"node_task_backup_restore_days"`
	NodeTaskResultRetentionDays  int `json:"node_task_result_retention_days"`

	// MaxPanelConcurrency caps the fan-out of concurrent ListInbounds
	// calls during traffic poll + reconcile (v2.2.5 perf path). 0 or
	// negative falls back to the built-in default (8) so existing
	// installs keep working with no settings touched. Values larger
	// than 64 are clamped down to avoid accidentally slamming 3X-UI
	// with simultaneous HTTP requests on a misconfigured admin. Bigger
	// only helps when the deployment has many panels (10+) AND 3X-UI
	// can handle the parallel load; smaller is useful when 3X-UI is
	// resource-constrained or shares a CPU with the panel itself.
	// Dynamic — picked up at the start of each poll/reconcile cycle.
	MaxPanelConcurrency int `json:"max_panel_concurrency"`

	// JWT signing parameters. AccessTTL/RefreshTTL in minutes; Issuer is the
	// "iss" claim.
	JWTAccessTTLMinutes  int    `json:"jwt_access_ttl_minutes"`
	JWTRefreshTTLMinutes int    `json:"jwt_refresh_ttl_minutes"`
	JWTIssuer            string `json:"jwt_issuer"`

	// Per-IP rate limits, requests per minute.
	SubPerIPPerMin   int `json:"sub_per_ip_per_min"`
	LoginPerIPPerMin int `json:"login_per_ip_per_min"`

	// Sync-task retention in days. Only "succeeded" tasks get auto-pruned;
	// pending/running stay (still doing work) and canceled/error stay
	// (worth keeping for diagnosis). 0 disables auto-cleanup.
	SyncTaskRetentionDays int `json:"sync_task_retention_days"`

	// TrafficHistoryDays controls how far back the traffic chart can render
	// AND the user/node hourly rollup tables' retention (the chart's SOLE
	// source — HistoryFor/NodeHistoryFor read the *_hourly tables; the raw
	// 5-min tables are kept only ~7 days, feeding the rollup). Range queries
	// beyond this window return empty buckets, so it must comfortably exceed
	// the UI's longest range (365 days). It is coerced to a default of 730
	// (2y) when <= 0 — there is no "keep forever" option; 0 is NOT honored.
	//
	// Replaces the v3.0.0-beta.5 setting `traffic_snapshot_retention_days`,
	// which was raw-only and tied to a single 5-min table; v3.0.0-beta.6+
	// stores aggregated history in `*_hourly` tables, so the user-visible
	// "history depth" knob lives here.
	TrafficHistoryDays int `json:"traffic_history_days"`

	// Hard policies that apply REGARDLESS of LoginMode. These knobs let admins
	// reject ordinary users' local-password login even when /login/local remains
	// reachable as an admin break-glass path, and add an independent
	// password-change lock.
	DisallowUserLocalLogin     bool `json:"disallow_user_local_login"`
	DisallowUserPasswordChange bool `json:"disallow_user_password_change"`
	// AllowUserPersonalRules controls the user-self portal's personal-rules
	// editor. When true users can read+write their own rule fragment; when
	// false they can still VIEW (read-only) but the save path is rejected
	// server-side and the dialog hides edit affordances. Admins always edit
	// (this knob is a global default; individual rule strings stay).
	AllowUserPersonalRules bool `json:"allow_user_personal_rules"`

	// Emergency access lets an enabled user extend a non-permanent account
	// without admin intervention. Hours is the extension length per use;
	// MaxCount is per-user until an admin resets that user's counter.
	EmergencyAccessEnabled  bool `json:"emergency_access_enabled"`
	EmergencyAccessHours    int  `json:"emergency_access_hours"`
	EmergencyAccessMaxCount int  `json:"emergency_access_max_count"`
	// EmergencyAccessQuotaGB caps how much traffic a single emergency window
	// can consume on top of the user's already-exceeded period. 0 = unlimited
	// (only the time/count limits apply). When the user crosses the quota, the
	// traffic poll ends the emergency window early and re-runs auto-disable.
	// Fractional GB allowed (e.g. 0.12). Stored as a float string in the KV.
	EmergencyAccessQuotaGB float64 `json:"emergency_access_quota_gb"`

	// ---- Login protection: CAPTCHA on the public local-login form (v3.6.5) ----
	// Defense-in-depth on top of the per-IP login rate limit, aimed at
	// automated / distributed brute force + credential stuffing. CaptchaEnabled
	// gates the whole thing (default off). CaptchaProvider selects the
	// implementation: "image" (self-hosted base64 character captcha — the
	// CN-safe default, zero external calls), "turnstile" (Cloudflare),
	// "recaptcha" (Google v2), "hcaptcha". CaptchaTrigger is "always" or
	// "after_failures" (only require it once an IP/account has accumulated
	// failed logins — counted over LockoutWindowMinutes — reaching
	// CaptchaFailThreshold). SiteKey is public (embedded in the login page);
	// SecretKey is the provider's server-side verify secret, encrypted at rest
	// and masked in the admin GET (has_captcha_secret_key). Image mode needs no
	// keys. All hot-reloadable (read per login attempt).
	CaptchaEnabled       bool   `json:"captcha_enabled"`
	CaptchaProvider      string `json:"captcha_provider"`
	CaptchaTrigger       string `json:"captcha_trigger"`
	CaptchaFailThreshold int    `json:"captcha_fail_threshold"`
	CaptchaSiteKey       string `json:"captcha_site_key"`
	CaptchaSecretKey     string `json:"captcha_secret_key,omitempty"`
	// Per-context captcha (v3.7.0): CaptchaEnabled gates the LOGIN form (with the
	// CaptchaTrigger always/after_failures semantics). These two extend the same
	// provider/site-key/secret to the public self-service forms, always-on when
	// true (no per-account failure history exists pre-account). Both default off
	// → existing installs keep login-only captcha unchanged.
	CaptchaRegisterEnabled bool `json:"captcha_register_enabled"`
	CaptchaForgotEnabled   bool `json:"captcha_forgot_enabled"`

	// ---- Login protection: account lockout / failed-attempt backoff (v3.6.5) ----
	// Complements the captcha (which stops automation): a temporary lock stops
	// targeted slow guessing. When enabled, a source that accumulates
	// LockoutThreshold failed local logins within LockoutWindowMinutes is refused
	// for LockoutDurationMinutes — independent of, and stricter than, the per-IP
	// rate limit. LockoutScope picks what is locked: "ip" (the client IP) or
	// "ip_upn" (the IP+username pair — recommended, so knowing a username can't
	// be used to lock a victim out by spamming failures from elsewhere). Reuses
	// the auth_events failure log (no new table). LockoutWindowMinutes also
	// defines the recent-failure window the CaptchaTrigger="after_failures" mode
	// counts over.
	LockoutEnabled         bool   `json:"lockout_enabled"`
	LockoutThreshold       int    `json:"lockout_threshold"`
	LockoutWindowMinutes   int    `json:"lockout_window_minutes"`
	LockoutDurationMinutes int    `json:"lockout_duration_minutes"`
	LockoutScope           string `json:"lockout_scope"`

	// ---- Self-service local-password recovery (v3.7.0) ----
	// PasswordRecoveryEnabled gates the forgot-password / reset-password flow.
	// Default off; needs SMTP configured to actually deliver. Only ever applies
	// to accounts with a local password AND an email on file (SSO-only accounts
	// are unaffected). PasswordRecoveryDelivery picks the email shape: "link" (a
	// one-time reset URL) or "otp" (a short numeric code the user types on the
	// reset page).
	PasswordRecoveryEnabled  bool   `json:"password_recovery_enabled"`
	PasswordRecoveryDelivery string `json:"password_recovery_delivery"`

	// ---- Self-service registration (v3.7.0) ----
	// RegistrationEnabled gates the public /auth/register flow. Default off.
	// Registrants log in with their email as the username (UPN), get role=user,
	// join RegistrationDefaultGroupID, and inherit the default quota/expiry below
	// (Group itself carries no quota — only node selection). With
	// RegistrationRequireEmailVerification on (recommended), the account is
	// created disabled + unprovisioned until the email is confirmed.
	RegistrationEnabled bool `json:"registration_enabled"`
	// RegistrationAllowUnverified is the INVERSE of "require email verification".
	// Stored inverted so the zero value (false) means the safe default —
	// verification required — without the KV layer needing to distinguish unset
	// from explicit-false for a bool. The admin API + public methods present the
	// positive "registration_require_email_verification" (= !AllowUnverified).
	RegistrationAllowUnverified bool `json:"registration_allow_unverified"`
	// RegistrationEmailDomains is a comma-separated allow-list of email domains
	// (e.g. "example.com, corp.org"). Empty = any domain. Server-side only —
	// never exposed to the public methods endpoint.
	RegistrationEmailDomains   string `json:"registration_email_domains"`
	RegistrationDefaultGroupID int64  `json:"registration_default_group_id"`
	// RegistrationDelivery picks the email-verify shape: "link" or "otp".
	RegistrationDelivery string `json:"registration_delivery"`
	// Quota/expiry a registrant inherits (Group has none). 0 = unlimited / no expiry.
	RegistrationDefaultTrafficGB  float64 `json:"registration_default_traffic_gb"`
	RegistrationDefaultExpireDays int     `json:"registration_default_expire_days"`

	// ---- Two-factor auth / TOTP (v3.7.0) ----
	// TOTPEnabled is the panel-wide master toggle for letting local users enroll
	// an authenticator-app second factor on their profile page. It does NOT
	// affect users who already enabled 2FA — their login still requires it even
	// if the admin later turns this off (you can't bypass an active factor).
	TOTPEnabled bool `json:"totp_enabled"`

	// PasskeyEnabled lets local-password accounts register WebAuthn passkeys on
	// their profile page (a possession factor). PasskeyPasswordless additionally
	// allows a usernameless passkey to mint a session directly from the login
	// page (discoverable login); with it off, passkeys only serve as a second
	// factor. Both default off; SSO-only accounts can't enroll (no local password).
	PasskeyEnabled      bool `json:"passkey_enabled"`
	PasskeyPasswordless bool `json:"passkey_passwordless"`

	// ---- Alternative 2FA verification methods (v3.7.0) ----
	// At the login 2FA challenge the account is offered the factors it actually
	// has: TOTP (if enrolled), an enrolled passkey (a passkey IS a second factor —
	// enrolling one opts the account in; gated only on PasskeyEnabled + the first
	// factor being a password), and one-time recovery codes. TwoFAAllowEmail adds
	// an opt-in weaker fallback (default off): a one-time code by email — whoever
	// holds the password+inbox passes — rate-limited, single-use, short TTL.
	TwoFAAllowEmail bool `json:"twofa_allow_email"`
	// TwoFAEmailResendCooldownSec throttles how often a login email code may be
	// re-sent to one account (anti mail-bombing + drives the login page's resend
	// countdown). 0 → defaulted to 60s.
	TwoFAEmailResendCooldownSec int `json:"twofa_email_resend_cooldown_sec"`
	// CodeResendCooldownSec throttles how often a self-service SIGNUP-verification
	// or PASSWORD-RECOVERY email code may be re-sent to one account (anti
	// mail-bombing; lets re-register/resend resume a signup without flooding).
	// Distinct from the login-2FA cooldown above — signup/recovery is more
	// abuse-prone, so admins may want it slower. 0 → defaulted to 60s.
	CodeResendCooldownSec int `json:"code_resend_cooldown_sec"`

	// Require2FAForStaff forces every admin/operator account (with a local
	// password) to enroll a second factor before using the panel — a panel-wide
	// lever on top of the per-group and per-user require flags. High-privilege
	// accounts are the obvious thing to harden first.
	Require2FAForStaff bool `json:"require_2fa_for_staff"`

	// ---- Concurrent-location anomaly detection ----
	// Judges how many places ONE USER is connecting from at once, fleet-wide.
	// Read docs/connection-limits.md §12 before changing a default: every
	// knob here exists because a specific real user would otherwise be
	// misjudged, and the two failure directions are not symmetric — a false
	// flag accuses somebody who did nothing.
	//
	// Every knob here except GeoAnomalyIgnoreAddresses and the fleet-wide
	// runtime block below is per-group overridable (see
	// OverridableScopeKeys), so a group of travelling staff can be exempted,
	// or automatic suspension armed for one group, without changing the
	// fleet. A group value REPLACES the global one whole, and a stored 0
	// means "the shipped default" — not "inherit", and not "zero tolerance"
	// (domain.GeoPolicyFromSettings is the one place that reads it).
	//
	// GeoAnomalyScope names the FINEST tier judged; every coarser tier is
	// judged too, each against its own tolerance: "city" (the default:
	// countries, regions and cities), "region" (countries and regions),
	// "country", or "off". Empty means the default. Any other value judges
	// countries only — with the finest tier as the default, "unrecognised
	// keeps the default" would make a typo the most sensitive setting.
	GeoAnomalyScope string `json:"geo_anomaly_scope"`
	// GeoAnomalyMaxPlaces is the COUNTRY tolerance: how many countries may be
	// occupied at once before a sample is over. 1 means "two at once is
	// over". The name predates the tiers and is kept so a stored value, and
	// every group override of it, keeps meaning what it meant at country
	// scope. A second country is often entirely legitimate — a work VPN,
	// family abroad — so this is a number rather than a hardcoded 2.
	GeoAnomalyMaxPlaces int `json:"geo_anomaly_max_places"`
	// GeoAnomalyMaxRegions is the REGION (province / state) tolerance,
	// counted inside the widest country and never summed across countries.
	// Default 1: two provinces at once is the signal operators in large
	// countries ask about, and one that country scope cannot see. A home
	// router left on plus a phone in another province trips it too, which is
	// why it is a number an admin can raise rather than a fixed rule.
	GeoAnomalyMaxRegions int `json:"geo_anomaly_max_regions"`
	// GeoAnomalyMaxCities is the CITY tolerance inside the widest country.
	// Default 2, one above the region tolerance: home broadband and a phone
	// carrier routinely exit in two different cities of one province, and a
	// city threshold of 1 fired on every such subscriber (why v1 kept city
	// scope off the default). An address the database places only to a
	// country never counts as a city.
	GeoAnomalyMaxCities int `json:"geo_anomaly_max_cities"`
	// GeoAnomalyFlagAfterPolls is how many CONSECUTIVE over-tolerance samples
	// are required before the state becomes flagged; below it the state is
	// "suspect" and is never acted on. This is the knob that stops the
	// detector flapping, and a flapping detector is worse than none because
	// operators learn to ignore it.
	GeoAnomalyFlagAfterPolls int `json:"geo_anomaly_flag_after_polls"`
	// GeoAnomalyClearAfterPolls is how many consecutive within-tolerance
	// samples clear a flag. Deliberately larger than the flag threshold so an
	// account cannot step under the line for one check and shed the flag.
	GeoAnomalyClearAfterPolls int `json:"geo_anomaly_clear_after_polls"`
	// GeoAnomalyMinPlacedRatio is the fraction of a user's live addresses that
	// must be locatable before any conclusion is drawn; below it the verdict
	// is "unknown". Without it a stale or partial database reads as a fleet
	// where nobody is sharing.
	GeoAnomalyMinPlacedRatio float64 `json:"geo_anomaly_min_placed_ratio"`
	// GeoAnomalyCoTravel names COUNTRY sets that do not count as separate
	// from each other: one set per LINE, members comma-separated (e.g.
	// "JP,TW", any case). For a genuine dual presence this is more honest
	// than raising their tolerance, because it stays specific: a THIRD
	// country still flags. Countries only — regions and cities are never
	// folded across a border — so a "CC/Region" token is dropped on read.
	//
	// A single newline-separated string rather than a list because the
	// settings store has scalar descriptors only, and because a textarea is
	// how an admin actually enters this.
	GeoAnomalyCoTravel string `json:"geo_anomaly_co_travel"`
	// GeoAnomalyAllowAnywhere exempts everyone in scope outright. Set on a
	// group for travelling staff or a shared team credential; exempting is
	// cleaner than raising a threshold, which would loosen detection for
	// people who are not travelling.
	GeoAnomalyAllowAnywhere bool `json:"geo_anomaly_allow_anywhere"`
	// GeoAnomalyIgnoreAddresses lists source addresses the judgement never
	// counts: IPs and CIDRs, one per line or comma-separated, text after '#'
	// is a comment, at most domain.GeoIgnoreListMaxEntries entries. It is for
	// the relays, CDNs and office exits the panel cannot know about; PSP's
	// own node and relay addresses, internal ranges and exits held by several
	// accounts at once are set aside without an entry.
	//
	// GLOBAL ONLY — deliberately absent from OverridableScopeKeys. Whether an
	// address is somebody's infrastructure does not depend on which group is
	// looking, and a per-group copy would let one group's edit leave every
	// other group judging the same relay as a place.
	//
	// It is also the one value in this block the admin form VALIDATES: a
	// typo here fails OPEN — the entry silently matches nothing and the relay
	// keeps accusing people — and, unlike a nonsense tolerance, nothing
	// downstream can repair it toward not accusing. So a save naming a bad
	// entry is refused, with the entry named.
	GeoAnomalyIgnoreAddresses string `json:"geo_anomaly_ignore_addresses"`

	// ---- Concurrent locations: automatic temporary suspension ----
	// Suspicion is not proof, so the default response to a flag is a bell
	// entry for an admin and nothing else. These arm the one automatic
	// response, OFF unless a scope turns it on: pausing the account's proxy
	// SERVICE — never its panel login — for a fixed time, lifted again
	// without an admin. It never replaces a suspension held for any other
	// reason, and never fires on an account that is expired, over quota or
	// inside an emergency window.
	//
	// GeoAnomalyBanEnabled arms it. Per-group so it can be armed for one
	// group, or disarmed for a group holding confirmed false positives —
	// there is no per-user switch, so that group is the remedy.
	GeoAnomalyBanEnabled bool `json:"geo_anomaly_ban_enabled"`
	// GeoAnomalyBanMaxCountries / BanMaxRegions / BanMaxCities are the
	// suspension's own tolerances, with the same meaning as the flag
	// tolerances above. Defaults 1 / 2 / 3: looser than the flag's 1 / 1 / 2
	// below the country tier, because cutting somebody's service needs a
	// wider spread than raising a bell entry. Each is raised to at least the
	// flag tolerance of its tier when read, so a suspension can never fire on
	// a sample the flag itself calls within tolerance.
	GeoAnomalyBanMaxCountries int `json:"geo_anomaly_ban_max_countries"`
	GeoAnomalyBanMaxRegions   int `json:"geo_anomaly_ban_max_regions"`
	GeoAnomalyBanMaxCities    int `json:"geo_anomaly_ban_max_cities"`
	// GeoAnomalyBanAfterPolls is how many CONSECUTIVE samples over the
	// suspension tolerances an already-flagged account needs. Default 6
	// (about 30 minutes at a 5-minute poll). A nonsense value repairs to 6,
	// never to 1: a single sample must never cost somebody their service.
	GeoAnomalyBanAfterPolls int `json:"geo_anomaly_ban_after_polls"`
	// GeoAnomalyBanDurationMinutes is how long a suspension lasts before it
	// lifts itself. Default 60, clamped to 1..10080 (a week): the time box is
	// what lets a false positive heal without an admin, and a value long
	// enough to be permanent in practice would defeat it.
	GeoAnomalyBanDurationMinutes int `json:"geo_anomaly_ban_duration_minutes"`

	// ---- Concurrent locations: the detector's fleet-wide runtime ----
	// What used to be constants in the poll, the enforcement and the
	// infrastructure refresh. Each stores 0 for "never configured", which
	// means the former constant, and each is clamped to a safety bound when
	// read; domain.GeoRuntimeFromSettings is the one place either rule
	// lives, and nothing here is validated on save.
	//
	// GLOBAL ONLY — all six are deliberately absent from
	// OverridableScopeKeys. Freshness is judged per NODE before any user is
	// known, the shared-exit rule counts accounts across the whole fleet,
	// the caps bound one poll and the infrastructure cadences one loop; a
	// group value would be stored, shown and never read.
	//
	// GeoAnomalyFreshWindowSeconds is how far behind its node's newest scan
	// an address may be and still count as connected now. Default 120 (12
	// of 3X-UI's 10-second scans), clamped to 20..900: under two scans a
	// live stream reads stale between scans, and past half the upstream's
	// 30-minute memory "remembered" reads as "now".
	GeoAnomalyFreshWindowSeconds int `json:"geo_anomaly_fresh_window_seconds"`
	// GeoAnomalySharedExitMinUsers is how many accounts on one source at
	// once make it a shared exit (an office, a carrier NAT) rather than a
	// place. Default 3, clamped to 2..20. The risk worker's fetch window
	// reads the same knob, so the two checks agree about what an exit is.
	GeoAnomalySharedExitMinUsers int `json:"geo_anomaly_shared_exit_min_users"`
	// GeoAnomalyBanMaxPerPoll / GeoAnomalyLiftMaxPerPoll cap the automatic
	// suspensions applied, and the due ones lifted, in one poll. Default 20
	// each, clamped to 1..200: every transition is an inline push to each
	// panel the account is on, so the cap bounds one poll's latency. Nothing
	// over a cap is lost — the rest wait for the next poll.
	GeoAnomalyBanMaxPerPoll  int `json:"geo_anomaly_ban_max_per_poll"`
	GeoAnomalyLiftMaxPerPoll int `json:"geo_anomaly_lift_max_per_poll"`
	// GeoAnomalyInfraRefreshMinutes is how often PSP's own node and relay
	// addresses are rebuilt for exclusion; re-read every cycle, so an edit
	// lands after the current wait. Default 5, clamped to 1..60.
	GeoAnomalyInfraRefreshMinutes int `json:"geo_anomaly_infra_refresh_minutes"`
	// GeoAnomalyInfraHostTTLMinutes is how long a node or relay hostname's
	// DNS answer is reused. Default 10, clamped to 1..1440: shorter for
	// relays on dynamic DNS, longer for stable hosts.
	GeoAnomalyInfraHostTTLMinutes int `json:"geo_anomaly_infra_host_ttl_minutes"`

	// ---- Risk signals (observe only) ----
	// Nothing in this block suspends, blocks or notifies an account holder:
	// the signals are for an admin to read, next to the concurrent-location
	// verdict, and each is judged on its own.
	//
	// RiskHWIDCaptureOff stops recording the device a subscription client
	// declares about itself (the x-hwid header and its OS/model companions).
	// The zero value is capture ON, so an install that never saved the form
	// captures. What is kept is never the raw header: a keyed per-account
	// digest and a sanitized label, both expiring with sub_logs, and neither
	// ever affects the response (see handler.SubHandler.declaredDevice).
	// Turning it off stops new captures; rows already written age out with
	// sub_log_retention_days.
	//
	// GLOBAL ONLY — deliberately absent from OverridableScopeKeys. It is read
	// on the public /sub path from the global settings that request already
	// loaded, and whether the panel records a device identifier at all is a
	// panel-wide privacy decision, not a group's policy.
	RiskHWIDCaptureOff bool `json:"risk_hwid_capture_off"`
	// The four signal switches. NEGATIVE on purpose: the zero value is what
	// an install that never saved the form stores, and it must mean "observe"
	// — a positive "enabled" flag would leave every signal off until an admin
	// found the form. Per-group, so a group whose members legitimately trip
	// one signal (a team credential fetched from several provinces, staff who
	// sign in from abroad) can have that signal alone switched off without
	// losing the other three. A switched-off signal is stored as "disabled",
	// never as clean.
	RiskSubSpreadOff    bool `json:"risk_sub_spread_off"`
	RiskDevicesOff      bool `json:"risk_devices_off"`
	RiskUsageShiftOff   bool `json:"risk_usage_shift_off"`
	RiskLoginCountryOff bool `json:"risk_login_country_off"`
	// RiskDestBlockOff switches the dest_block signal off (false = on), and
	// RiskDestBlockThreshold is the count of BLOCKED connections in 24 hours at
	// which it reads flagged (0 = 20, clamped to 1..10000; suspect from half).
	// Both per-group overridable. Report-only hits never count.
	RiskDestBlockOff       bool `json:"risk_dest_block_off"`
	RiskDestBlockThreshold int  `json:"risk_dest_block_threshold"`
	// RiskMinDays is how many distinct panel-local days of the fetch window a
	// place or a device must be seen on before it counts as established: a
	// province or device seen on fewer days can make a signal suspect, never
	// flagged, and a country seen on fewer days does not yet count as one the
	// account's panel logins may come from. It plays the "sustained, not a
	// one-off" role that FlagAfterPolls plays for the live verdict, measured
	// in days because the evidence is a week of fetch logs. Default 3,
	// clamped to 1..risk.window_days when read: a pattern cannot recur on
	// more days than the window holds.
	RiskMinDays int `json:"risk_min_days"`
	// RiskMaxDevices is how many distinct declared devices an account may
	// fetch from before the devices signal speaks. Default 3 — a phone, a
	// laptop and one more. Only clients that send a device header are
	// counted, so an account whose apps declare nothing is never over.
	RiskMaxDevices int `json:"risk_max_devices"`
	// RiskUsageRatio is how many times its own median day an account's daily
	// traffic must reach, on several recent days, to count as a sustained
	// change. Default 3.0. Raised to 1.5 when read: a lower ratio accuses
	// more accounts, and a misconfiguration must degrade toward silence.
	RiskUsageRatio float64 `json:"risk_usage_ratio"`
	// RiskUsageFloorGB is the daily traffic, in GiB, below which a day never
	// counts as over whatever the ratio says — so a light account going from
	// 10 MB to 50 MB is not a "fivefold surge". Default 3.
	RiskUsageFloorGB int `json:"risk_usage_floor_gb"`
	// RiskLoginWarmupLogins is how many earlier placed panel logins an
	// account needs before login_country judges a login at all — before
	// that there is nothing to call a country new against. Default 3,
	// clamped to 1..50 when read: past 50 a signal that expects rare logins
	// never finishes learning.
	RiskLoginWarmupLogins int `json:"risk_login_warmup_logins"`
	// RiskLoginHoldDays is how many days one login from a new country keeps
	// the account flagged, and so which logins count as recent. Default 7,
	// clamped to 1..risk.login_lookback_days when read: a login cannot stay
	// recent longer than the log is read.
	RiskLoginHoldDays int `json:"risk_login_hold_days"`
	// RiskUsageWarmupDays is how many days of its own history (from its
	// first day of use, inside the baseline) an account needs before
	// usage_shift judges it. Default 14, raised to 7 when read — under a
	// week the median is taken over setup — and held to
	// risk.usage_baseline_days: a longer warm-up would never end.
	RiskUsageWarmupDays int `json:"risk_usage_warmup_days"`
	// RiskUsageFlagDays and RiskUsageSuspectDays are on how many of the
	// judged days (risk.usage_recent_days) an account must be over to read
	// flagged, or suspect. Defaults 4 and 2, each raised to 2 when read (one
	// day over is a download) and held to the judged days; suspect is held
	// to flag on top — equal to it means no suspect stage.
	RiskUsageFlagDays    int `json:"risk_usage_flag_days"`
	RiskUsageSuspectDays int `json:"risk_usage_suspect_days"`

	// ---- Risk signals: the worker's fleet-wide runtime ----
	// What used to be constants in the worker loop, the fetch window, the
	// login read, the bell and usage_shift's series. Each stores 0 for
	// "never configured", which means the former constant, and each is
	// clamped to a safety bound when read; domain.RiskRuntimeFromSettings is
	// the one place either rule lives, and nothing here is validated on
	// save.
	//
	// GLOBAL ONLY — all twelve are deliberately absent from
	// OverridableScopeKeys. The loop runs once for the fleet, the fetch
	// window and the login log are each read once per run for every account
	// together, the bell counts the fleet, usage_shift reads ONE fleet
	// series that every account's fleet factor is taken from, so every
	// account's series has the same days, one hourly pass prunes every
	// account's connection history and flag records, and the risk center
	// holds one live snapshot for the fleet; a group value would be stored,
	// shown and never read.
	//
	// RiskRefreshIntervalMinutes is how often the signals are recomputed.
	// Default 60, clamped to 10..1440: each run streams a week of fetches
	// and weeks of hourly traffic per account, and a day is as stale as a
	// flag may get. Re-read after every run, so an edit lands one run late.
	RiskRefreshIntervalMinutes int `json:"risk_refresh_interval_minutes"`
	// RiskFirstDelayMinutes is how long after start the first run waits, so
	// it does not compete with the boot probes and the first infrastructure
	// refresh. Default 2, clamped to 1..60. Read once when the loop starts:
	// a change takes effect on the next restart.
	RiskFirstDelayMinutes int `json:"risk_first_delay_minutes"`
	// RiskAlertFreshnessHours is how long a flag nobody re-judged keeps the
	// notification bell lit, for both the concurrent-location and the risk
	// entry. Default 24, clamped to 1..720, and raised to two worker
	// refreshes (and, for the concurrent-location entry, to two traffic
	// polls) so a latched flag never flickers off the bell between two
	// judgements.
	RiskAlertFreshnessHours int `json:"risk_alert_freshness_hours"`
	// RiskWindowDays is the fetch window the place and device signals read,
	// in panel-local days. Default 7, clamped to 1..7 (every day mask is a
	// uint8). A shorter sub-log retention still shortens the window where
	// the logs are read — and a group's min_days is bounded by THIS value,
	// not by the retention, so a too-short retention reads retention_short.
	RiskWindowDays int `json:"risk_window_days"`
	// RiskLoginLookbackDays is how far back login_country reads the login
	// log. Default 90, clamped to 7..365; a shorter auth-event retention
	// still shortens it where the log is read.
	RiskLoginLookbackDays int `json:"risk_login_lookback_days"`
	// RiskUsageBaselineDays is how many days before the judged ones an
	// account's usage median is taken over. Default 28, clamped to 14..56:
	// two of every weekday at least, and a bound on the hourly rows one run
	// reads per account.
	RiskUsageBaselineDays int `json:"risk_usage_baseline_days"`
	// RiskUsageRecentDays is how many of the latest whole days usage_shift
	// judges. Default 7, clamped to 3..14. The series is the two together,
	// so traffic_history_days must be longer than their sum or the verdict
	// reads retention_short.
	RiskUsageRecentDays int `json:"risk_usage_recent_days"`
	// RiskConnectionRetentionDays is how many days connection_history keeps
	// a source after its LAST sighting. Default 7, clamped to 1..90 when
	// read. That table holds IP addresses — the one place the detector's
	// data does — so 0 and a negative value mean the default week, NEVER
	// "keep forever" as they do for sub_log_retention_days: an IP-bearing
	// table must always age out, and the 90-day ceiling is a privacy bound.
	// Pruned by the hourly cleanup, which also deletes a deleted account's
	// rows whatever their age.
	RiskConnectionRetentionDays int `json:"risk_connection_retention_days"`
	// RiskFlagRecordRetentionDays is how many days flag_records keeps an
	// attention change. Default 90, clamped to 1..3650 when read; 0 and a
	// negative value mean the default, never "keep forever", like the
	// connection history's. The records hold no address, so the ceiling
	// bounds growth, not a privacy promise. Pruned by the hourly cleanup,
	// which also deletes a deleted account's records whatever their age.
	RiskFlagRecordRetentionDays int `json:"risk_flag_record_retention_days"`
	// The risk center's live view (实时连接). RiskLiveSnapshotStaleMinutes
	// is how old its snapshot may get before the view warns: default 15,
	// clamped to 1..1440, and never less than two traffic polls where it is
	// read, since a poll snapshot is only replaced by the next poll.
	// RiskLiveRefreshCooldownSeconds is how long one on-demand refresh holds
	// off the next, for every admin at once (a refresh reads every panel):
	// default 30, clamped to 5..3600. RiskDeviceInferHours is how far back
	// the view reads the fetch log to infer a connection's device: default
	// 24, clamped to 1..168, and shortened by sub_log_retention_days where
	// the log is read. Global like the rest of this block: there is one
	// snapshot and one refresh for the whole fleet.
	RiskLiveSnapshotStaleMinutes   int `json:"risk_live_snapshot_stale_minutes"`
	RiskLiveRefreshCooldownSeconds int `json:"risk_live_refresh_cooldown_seconds"`
	RiskDeviceInferHours           int `json:"risk_device_infer_hours"`

	// ---- Access control (destination policy) ----
	// Owned by /api/admin/dest/settings, not the system settings page:
	// UISettings.AccessControlSettings is the exact set (every dest_ field),
	// and the system settings PUT writes them back as loaded.
	//
	// DestPolicyApplyMinSeconds is the trailing debounce of policy
	// publication: a definition write is published once no further write has
	// arrived for this long (and in any case within five times it). Default
	// 60, clamped to 30..3600. Every publish restarts the cores whose policy
	// changed, so a burst of edits must collapse into one.
	DestPolicyApplyMinSeconds int `json:"dest_policy_apply_min_seconds"`
	// DestListRefreshHours is how often remote and geosite lists are
	// refreshed. Default 24, clamped to 6..168. Never 0 for "off": a list
	// that cannot refresh is a rule that quietly goes stale.
	DestListRefreshHours int `json:"dest_list_refresh_hours"`
	// DestRulesUpdateMode is "manual" (the default: a new geosite release is
	// only announced) or "auto" (it is downloaded, verified and applied).
	DestRulesUpdateMode string `json:"dest_rules_update_mode"`
	// RuleSetUpdateMode is "manual" (the default: a newer release of the
	// official rule set is shown and waits for an administrator) or "auto"
	// (it is fetched, verified and applied in the background). Owned by
	// /api/admin/rules/official/mode, not by the system settings page.
	RuleSetUpdateMode string `json:"ruleset_update_mode"`
	// DestHitRetentionDays is how long destination-rule hit records are kept.
	// Default 30, 1..365. NEVER 0 for "for ever": 0 is the default, because a
	// browsing record that cannot expire is the thing this key exists to
	// prevent. The hourly cleanup deletes what is older.
	DestHitRetentionDays int `json:"dest_hit_retention_days"`
	// DestTrialRetentionDays is how long the allowlist trial rows (a group's
	// would-deny, folded to group x site) are kept. Default 7, 1..30, and in
	// effect never longer than DestHitRetentionDays.
	DestTrialRetentionDays int `json:"dest_trial_retention_days"`
	// DestUsageRetentionDays is how long per-site usage rows (tier B: how many
	// connections an account made to which site, per hour) are kept. Default 7,
	// 1..30; 0 is the default and never "for ever". Independent of the hit
	// retention. Switching a node's recording off does not delete what it already
	// recorded: the rows age out here.
	DestUsageRetentionDays int `json:"dest_usage_retention_days"`

	// ---- Link probes (transit.probe.v1) ----
	// Owned by /api/admin/transit/probe-settings, not the system settings page:
	// UISettings.TransitProbeSettings is the exact set (every transit_probe_
	// field), and the system settings PUT writes them back as loaded. 0 and ""
	// are "not configured" and run as the shipped default
	// (TransitProbeEffectiveOf).
	//
	// TransitProbeOff turns probing off; it is stored inverted so that a panel
	// that never saw the key probes. TransitProbeIntervalSeconds is the time
	// between rounds (default 60, 30..3600), TransitProbeTimeoutMS one attempt's
	// timeout (default 5000, 500..10000), TransitProbeURL what each link
	// fetches (default https://www.gstatic.com/generate_204; http or https, port
	// 1..65535; empty means transport-only). TransitProbeWithhold lets a line or node whose probes are down
	// be taken out of subscriptions (default off): after
	// TransitProbeWithholdAfter consecutive down windows (default 3) and back
	// after TransitProbeRestoreAfter consecutive ok ones (default 3), both 1..20.
	// SourceGuardCloudflareFetchOff turns off the daily fetch of Cloudflare's
	// address ranges (ADR 0044); stored inverted so that a panel that never saw
	// the key fetches. The built-in snapshot is then the CDN default.
	SourceGuardCloudflareFetchOff bool `json:"source_guard_cloudflare_fetch_off"`

	TransitProbeOff             bool   `json:"transit_probe_off"`
	TransitProbeIntervalSeconds int    `json:"transit_probe_interval_seconds"`
	TransitProbeTimeoutMS       int    `json:"transit_probe_timeout_ms"`
	TransitProbeURL             string `json:"transit_probe_url"`
	// TransitProbeURLOff is an explicitly empty URL: links are then probed
	// transport-only (no end-to-end fetch). Stored apart from the URL so that a
	// panel that never configured one still gets the default.
	TransitProbeURLOff        bool `json:"transit_probe_url_off"`
	TransitProbeWithhold      bool `json:"transit_probe_withhold"`
	TransitProbeWithholdAfter int  `json:"transit_probe_withhold_after"`
	TransitProbeRestoreAfter  int  `json:"transit_probe_restore_after"`

	// ---- Privacy and terms ----
	// LegalEnabled publishes the terms and privacy pages and turns on consent
	// (the register checkbox, the signed-in prompt). Default off: everything
	// behaves as before and the public API answers 404. Written by the system
	// settings PUT.
	LegalEnabled bool `json:"legal_enabled"`
	// LegalConsentVersion is one panel-wide counter for both documents and every
	// language. 0 until the first publication, which sets it to at least 1; a
	// publication marked as a material change adds 1. ONLY the publish endpoint
	// writes it: the system settings PUT keeps it exactly as stored.
	LegalConsentVersion int `json:"legal_consent_version"`
	// LegalDiscloseUsage lets the public page list per-site usage recording
	// (the number of recording nodes). Default off: nothing about usage is
	// disclosed unless an administrator turns this on. Written by the system
	// settings PUT.
	LegalDiscloseUsage bool `json:"legal_disclose_usage"`

	// ---- IP geolocation (access-log region display, offline .mmdb) ----
	// Resolution is fully offline against a local .mmdb in <ConfigDir>/geoip/;
	// no per-IP external calls. GeoIPEnabled gates the whole feature (default
	// false — admin opts in after placing/downloading a database).
	GeoIPEnabled bool `json:"geo_ip_enabled"`
	// GeoIPDBFile selects which .mmdb is the ACTIVE source when several are
	// present (filename only, within the geoip dir). Empty = first by name.
	// Only one database is ever active — sources are never merged, so two
	// databases can't conflict.
	GeoIPDBFile string `json:"geo_ip_db_file"`
	// GeoIPAutoUpdate enables periodic re-download of the database (the panel
	// fetches a public DB — no user IPs involved).
	GeoIPAutoUpdate bool `json:"geo_ip_auto_update"`
	// GeoIPUpdateSource picks the updater: "ipinfo" (ipinfo Lite), "maxmind"
	// (GeoLite2, .tar.gz), or "custom" (direct URL).
	GeoIPUpdateSource string `json:"geo_ip_update_source"`
	// GeoIPUpdateToken is the ipinfo token / MaxMind license key / custom
	// bearer. Encrypted at rest, masked in the admin GET (has_geo_ip_update_token).
	GeoIPUpdateToken string `json:"geo_ip_update_token,omitempty"`
	// GeoIPUpdateURL is the direct download URL for the "custom" source.
	GeoIPUpdateURL string `json:"geo_ip_update_url"`
	// GeoIPUpdateEdition is the database identifier for the chosen source:
	// the MaxMind edition id (e.g. GeoLite2-City / paid GeoIP2-City) or the
	// IPinfo database filename stem (e.g. ipinfo_lite / a paid product). The
	// frontend clears it when the source changes so each source's default
	// applies; candidateURLs interprets it per-source.
	GeoIPUpdateEdition string `json:"geo_ip_update_edition"`
	// GeoIPUpdateIntervalHours is the auto-update cadence in hours. Default 12,
	// floored at 1 so the panel can't hammer the upstream DB hosts. The update
	// loop re-reads this each cycle, so changes take effect without a restart.
	GeoIPUpdateIntervalHours int `json:"geo_ip_update_interval_hours"`

	// cert --- PSP-managed ACME certificate automation (v3.6.4).
	// CertRenewBeforeDays is the renewal threshold (hybrid: the renewal scan
	// falls back to a lifetime fraction for short-lived certs). The renewal loop
	// re-reads CertRenewCheckIntervalHours each cycle, so cadence changes take
	// effect without a restart.
	CertRenewBeforeDays         int `json:"cert_renew_before_days"`
	CertRenewCheckIntervalHours int `json:"cert_renew_check_interval_hours"`

	// AuthEventRetentionDays bounds how long the authentication-event log is
	// kept — separate from AuditRetentionDays so logins can be retained on their
	// own (e.g. longer for compliance) schedule. Freely editable like
	// traffic_history_days: default 90 (applied only when the key was never set,
	// by key-presence in Load); an explicit 0 = keep forever and any positive
	// value is honored as-is (not floored).
	AuthEventRetentionDays int `json:"auth_event_retention_days"`

	// ---- Subscription settings ----
	// SubPath is the URL path prefix for subscription endpoints.
	// Defaults to "sub". Dynamic, no restart required.
	SubPath string `yaml:"sub_path" json:"sub_path"`
	// Deprecated: superseded by SubClients (v3.3.0). Retained only so the KV
	// loader can read legacy rows and migrate them once; no longer exposed via
	// the admin API. Remove in the next major (v4.0.0) together with sub_clients_legacy.go.
	SubClientRules []SubClientRule `yaml:"sub_client_rules" json:"sub_client_rules"`
	// SubClients is the unified client registry (v3.3.0): detection families
	// (UA keywords + render format + enabled gate), each owning the import
	// "apps" shown in the user portal. An app is advertised to users iff its
	// family is enabled AND the app is enabled — so a blocked client can never
	// still be offered for import. Replaces SubClientRules + SubImportClients.
	SubClients []SubClientFamily `yaml:"sub_clients" json:"sub_clients"`
	// SubClientFilterMode controls how the client gate treats detection
	// families: "blacklist" (default) blocks only a matched-but-disabled
	// family and lets unknown clients through; "whitelist" blocks anything
	// that isn't a matched + enabled family (unknown clients included).
	SubClientFilterMode string `yaml:"sub_client_filter_mode" json:"sub_client_filter_mode"`
	// SubLogRetentionDays controls automatic subscription log cleanup.
	// 0 means never delete logs automatically. Default 7.
	SubLogRetentionDays int `yaml:"sub_log_retention_days" json:"sub_log_retention_days"`
	// MailSentRetentionDays controls automatic email-log (mail_sent) cleanup.
	// 0 means never delete. Default 30 — short enough that the audit trail
	// stays compact, long enough to investigate "did I get the renewal
	// reminder last month?".
	MailSentRetentionDays int `yaml:"mail_sent_retention_days" json:"mail_sent_retention_days"`
	// SubBlockAutoDisable enables automatic account disabling when user uses blocked clients.
	SubBlockAutoDisable bool `yaml:"sub_block_auto_disable" json:"sub_block_auto_disable"`
	// SubBlockAutoDisableCount is the number of violations before auto-disabling. Default 3.
	SubBlockAutoDisableCount int `yaml:"sub_block_auto_disable_count" json:"sub_block_auto_disable_count"`
	// SubBlockNotifyUser, when true, emails the user a "you used a blocked
	// client" warning on a blocked subscription fetch that hasn't yet hit the
	// auto-disable threshold. Off by default. Capped at SubBlockNotifyMaxPerDay
	// emails/day per user so a polling client can't trigger a mail storm.
	SubBlockNotifyUser      bool `yaml:"sub_block_notify_user" json:"sub_block_notify_user"`
	SubBlockNotifyMaxPerDay int  `yaml:"sub_block_notify_max_per_day" json:"sub_block_notify_max_per_day"`
	// SubUpdateIntervalHours is the subscription auto-update interval in hours.
	// Controls the Profile-Update-Interval header. Default 24.
	SubUpdateIntervalHours int `yaml:"sub_update_interval_hours" json:"sub_update_interval_hours"`
	// SubProfileNameTemplate is the template used to construct the profile
	// name surfaced in the subscription's Content-Disposition / Profile-Title
	// headers AND in one-click-import deep links (the &name= query param).
	// Supported placeholders (rendered server-side, identical on both surfaces):
	//   {{ site_title }}   — admin's panel SiteTitle
	//   {{ app_title }}    — short brand name
	//   {{ display_name }} — user's display name (may be empty)
	//   {{ upn }}          — user's UPN (always set for active users)
	//   {{ user }}         — display_name with UPN fallback (the most useful one)
	// Empty value falls back to the compiled default "{{ site_title }} - {{ user }}".
	SubProfileNameTemplate string `yaml:"sub_profile_name_template" json:"sub_profile_name_template"`
	// SubRegionFlagPrefix, when true, prepends the Unicode flag for a node's
	// Region (ISO 3166-1 alpha-2 code) to the rendered node name. Off by
	// default to avoid double-flagging existing display names that already
	// embed a flag manually.
	SubRegionFlagPrefix bool `yaml:"sub_region_flag_prefix" json:"sub_region_flag_prefix"`
	// SubAddressFamily is the default address-family preference of the
	// subscription (ADR 0045): "auto" (one entry per node, ServerAddress),
	// "v4", "v6" or "both". Group-overridable; a user's own preference
	// (users.sub_address_family) wins over both. Empty loads as "auto".
	SubAddressFamily string `yaml:"sub_address_family" json:"sub_address_family"`
	// Deprecated: superseded by SubClients (v3.3.0). See SubClientRules.
	SubImportClients []SubImportClient `yaml:"sub_import_clients" json:"sub_import_clients"`
	// SubImportTutorialURL is an optional documentation/tutorial link shown
	// next to the one-click import section on the user portal.
	SubImportTutorialURL string `yaml:"sub_import_tutorial_url" json:"sub_import_tutorial_url"`
	// QuickLinks defines shortcut buttons on the user self-service page.
	QuickLinks []QuickLink `yaml:"quick_links" json:"quick_links"`
	// GlobalAnnouncement is a single pinned notice shown to all users.
	GlobalAnnouncement GlobalAnnouncement `yaml:"global_announcement" json:"global_announcement"`
	// FooterText is the text displayed at the bottom of the login page.
	// Defaults to "© Kazuha Hub Passwall".
	FooterText string `yaml:"footer_text" json:"footer_text"`
	// ThemeColor is the M3 source color (HEX, e.g. "#0061A4") used as the
	// system-default theme for every user. Empty = fall back to the
	// frontend's compiled-in DEFAULT_PRESET_HEX. Individual users can still
	// override via the appearance menu (stored in localStorage).
	ThemeColor string `yaml:"theme_color" json:"theme_color"`

	// ---- Mail notification thresholds (type=notify in the settings KV) ----
	// Previously lived in domain.MailSettings (mail_settings table); moved
	// here so they sit alongside other runtime tuning instead of mixed in
	// with SMTP connection config. Drives the "remind me when X" mailer
	// triggers; SMTP credentials stay in domain.MailSettings.
	ExpireBeforeDays     int `yaml:"expire_before_days" json:"expire_before_days"`
	TrafficRemainPercent int `yaml:"traffic_remain_percent" json:"traffic_remain_percent"`
}

// BrandName returns the human-facing brand name used on surfaces that show a
// product identity outside the panel chrome: the TOTP issuer in authenticator
// apps, the WebAuthn RP display name, and email headers. It prefers SiteTitle
// (the full brand, e.g. "Kazuha Hub Passwall"), falls back to AppTitle (the
// short product name), and finally to "Passwall". Centralising this keeps the
// three call sites from drifting.
func (s UISettings) BrandName() string {
	if v := strings.TrimSpace(s.SiteTitle); v != "" {
		return v
	}
	if v := strings.TrimSpace(s.AppTitle); v != "" {
		return v
	}
	return "Passwall"
}

// SubClientRule defines a subscription client detection rule.
type SubClientRule struct {
	Name         string   `yaml:"name" json:"name"`                   // Display name
	Keywords     []string `yaml:"keywords" json:"keywords"`           // UA keywords to match
	RenderFormat string   `yaml:"render_format" json:"render_format"` // "mihomo" or "sing-box"
	Enabled      bool     `yaml:"enabled" json:"enabled"`             // Whether this client is allowed
}

// SubImportClient defines a user-facing one-click subscription import target.
type SubImportClient struct {
	Name              string   `yaml:"name" json:"name"`
	Platforms         []string `yaml:"platforms" json:"platforms"` // windows, macos, linux, ios, android, other
	RenderFormat      string   `yaml:"render_format" json:"render_format"`
	ImportURLTemplate string   `yaml:"import_url_template" json:"import_url_template"`
	InstallURL        string   `yaml:"install_url" json:"install_url"`
	Enabled           bool     `yaml:"enabled" json:"enabled"`
	Sort              int      `yaml:"sort" json:"sort"`
	// RecommendedFor lists the platforms for which this client should be
	// rendered as the highlighted "hero" pick on the user portal. The portal
	// detects the visitor's device (windows/macos/linux/ios/android) and
	// renders the first enabled client whose RecommendedFor contains that
	// platform. Empty list = never the hero (just listed under "更多客户端").
	// Lets admins pick a different recommended client per OS without
	// fiddling with priorities — e.g., Clash Verge Rev for desktops, Clash
	// Meta for Android, Stash for iOS.
	RecommendedFor []string `yaml:"recommended_for" json:"recommended_for"`
}

// SubClientFamily is one UA-detection group in the unified client registry
// (v3.3.0). Detection matches a request's User-Agent against Keywords to pick
// RenderFormat; Enabled gates both fetch access and whether this family's apps
// are advertised in the portal. Apps are the per-platform import targets that
// belong to the family — they inherit the family's render format (the server
// serves it by UA), so individual apps carry no format of their own.
type SubClientFamily struct {
	Name         string         `yaml:"name" json:"name"`
	Keywords     []string       `yaml:"keywords" json:"keywords"`
	RenderFormat string         `yaml:"render_format" json:"render_format"`
	Enabled      bool           `yaml:"enabled" json:"enabled"`
	Apps         []SubClientApp `yaml:"apps" json:"apps"`
}

// SubClientApp is a user-facing one-click import target nested under a
// SubClientFamily (v3.3.0). It carries no render format — the format is the
// family's, resolved by UA at fetch time.
type SubClientApp struct {
	Name              string   `yaml:"name" json:"name"`
	Platforms         []string `yaml:"platforms" json:"platforms"`
	ImportURLTemplate string   `yaml:"import_url_template" json:"import_url_template"`
	InstallURL        string   `yaml:"install_url" json:"install_url"`
	Enabled           bool     `yaml:"enabled" json:"enabled"`
	Sort              int      `yaml:"sort" json:"sort"`
	// RecommendedFor lists the platforms for which this app is the highlighted
	// "hero" pick on the portal — the portal detects the visitor's device and
	// renders the first enabled app whose RecommendedFor contains it. Empty =
	// never the hero (only listed under "more clients").
	RecommendedFor []string `yaml:"recommended_for" json:"recommended_for"`
}

// QuickLink defines a user-facing shortcut on the self-service page.
type QuickLink struct {
	Label string `yaml:"label" json:"label"`
	URL   string `yaml:"url" json:"url"`
	// Icon is rendered by the portal with auto-detected source: an
	// "http(s)://" value is shown as an <img>; a "mui:Name" value picks a
	// built-in icon from the curated allowlist; anything else is treated as
	// literal text (emoji). Empty = no icon.
	Icon string `yaml:"icon" json:"icon"`
	// Description is an optional one/two-line subtitle under the label.
	Description string `yaml:"description" json:"description"`
	// Group is an optional section name. Links sharing a group render under a
	// section header; links with no group render ungrouped. When NO link has a
	// group the portal shows a single flat grid (no headers).
	Group string `yaml:"group" json:"group"`
	// Highlight visually emphasizes the card (e.g. featured tutorial).
	Highlight bool `yaml:"highlight" json:"highlight"`
	NewWindow bool `yaml:"new_window" json:"new_window"`
	Enabled   bool `yaml:"enabled" json:"enabled"`
	Sort      int  `yaml:"sort" json:"sort"`
}

// GlobalAnnouncement is a single pinned notice shown to all users.
//
// Popup: when true the portal renders the notice as a modal on first visit
// after a content change. Dismissal state (don't-remind-again) lives in the
// browser's localStorage keyed by the announcement's UpdatedAt — editing
// the announcement bumps the timestamp and the popup reappears for
// everyone, which is the desired "you have a new notice" behaviour.
type GlobalAnnouncement struct {
	Enabled   bool   `yaml:"enabled" json:"enabled"`
	Title     string `yaml:"title" json:"title"`
	Content   string `yaml:"content" json:"content"`
	Level     string `yaml:"level" json:"level"` // info, warning, danger
	Popup     bool   `yaml:"popup" json:"popup"`
	UpdatedAt string `yaml:"updated_at" json:"updated_at"`
}

// SettingsReader is the read-only Load slice of SettingsRepo / ScopedSettings,
// for helpers (paneltz timezone, sub-path/base resolution) that only need the
// global value and must accept either the plain repo or the scoped resolver.
type SettingsReader interface {
	Load(ctx context.Context, defaults UISettings) (UISettings, error)
}

type SettingsRepo interface {
	Load(ctx context.Context, defaults UISettings) (UISettings, error)
	Save(ctx context.Context, s UISettings) error
}

// ScopeOverride is one per-scope setting override — the same (Type, Name, Value)
// cell as a global setting row, scoped to a Group. Name must be a live setting
// key (KnownSettingNames). Encrypted-at-rest keys are connection secrets, are
// global-only, and are rejected at the repo boundary (see the global/group
// partition in docs/v3.8.0-group-scoped-admin.md §3 / §10-3) — so Encrypted is
// always false on a stored override.
type ScopeOverride struct {
	Type      string
	Name      string
	Value     string
	Encrypted bool
}

// ScopeSettingsRepo persists sparse per-scope setting overrides that layer over
// the global SettingsRepo. A missing (scope, key) row means "inherit the global
// value", so an empty table = every scope fully inherits (the zero-migration
// story). v3.8.0 only writes ScopeType "group"; the string scope type reserves
// room for a future "user" scope without a schema change (no promise it ships).
type ScopeSettingsRepo interface {
	// ListOverrides returns one scope's sparse override set (typically 0–10
	// rows); order is not significant.
	ListOverrides(ctx context.Context, scopeType string, scopeID int64) ([]ScopeOverride, error)
	// SetOverride upserts one override. Rejects unknown keys and encrypted keys.
	SetOverride(ctx context.Context, scopeType string, scopeID int64, o ScopeOverride) error
	// DeleteOverride removes one override = restore inheritance for that key.
	DeleteOverride(ctx context.Context, scopeType string, scopeID int64, typ, name string) error
	// DeleteScope removes every override for a scope (e.g. on group delete).
	DeleteScope(ctx context.Context, scopeType string, scopeID int64) error
}

// OverridableScopeKeys is the SINGLE source of which settings ("type.name") a
// scope may override: post-identity, genuinely group-scoped settings. The admin
// handler gates writes on it, the resolver (applyScopeOverrides) skips anything
// outside it (so a stray row can't take effect), and the frontend renders from
// the API's `overridable` echo of this set. Settings consumed BEFORE the
// user/group is known stay global (lockout / captcha / LoginMode /
// passkey_passwordless / twofa_email_resend_cooldown_sec — §10-1); role-based
// require_2fa_for_staff stays global too (Group.Require2FA covers per-group
// enrollment). Grow this set one category at a time as consumers migrate.
var OverridableScopeKeys = map[string]bool{
	// Concurrent-location anomaly policy — traffic.observeLiveIPs. Per-group
	// so a team that genuinely works across borders can be exempted or
	// loosened without weakening detection for everyone else. See
	// docs/connection-limits.md §12.3.
	//
	// geo_anomaly.ignore_addresses is deliberately NOT here, and its absence
	// is the whole global-only mechanism: whether an address is somebody's
	// relay or office exit does not depend on which group is looking. The
	// detector's fleet-wide runtime (fresh_window_seconds,
	// shared_exit_min_users, ban_max_per_poll, lift_max_per_poll,
	// infra_refresh_minutes, infra_host_ttl_minutes) is absent for the same
	// kind of reason: see UISettings.
	"geo_anomaly.scope":             true,
	"geo_anomaly.max_places":        true,
	"geo_anomaly.max_regions":       true,
	"geo_anomaly.max_cities":        true,
	"geo_anomaly.flag_after_polls":  true,
	"geo_anomaly.clear_after_polls": true,
	"geo_anomaly.min_placed_ratio":  true,
	"geo_anomaly.co_travel":         true,
	"geo_anomaly.allow_anywhere":    true,
	// Automatic temporary suspension — per-group like sub_block_auto_disable
	// below: it can be armed for one group, and a group holding confirmed
	// false positives can disarm it (there is no per-user switch).
	"geo_anomaly.ban_enabled":          true,
	"geo_anomaly.ban_max_countries":    true,
	"geo_anomaly.ban_max_regions":      true,
	"geo_anomaly.ban_max_cities":       true,
	"geo_anomaly.ban_after_polls":      true,
	"geo_anomaly.ban_duration_minutes": true,
	// Risk signals — risk.Service; observation only. Per-group so a group
	// whose members legitimately trip one signal can have that signal alone
	// switched off, or its tolerance raised, without loosening the fleet.
	//
	// risk.hwid_capture_off is deliberately NOT here: /sub reads it from the
	// global settings it has already loaded, and whether the panel records a
	// device identifier at all is a panel-wide privacy decision. The
	// worker's fleet-wide runtime (refresh_interval_minutes,
	// first_delay_minutes, alert_freshness_hours, window_days,
	// login_lookback_days, usage_baseline_days, usage_recent_days,
	// connection_retention_days, flag_record_retention_days,
	// live_snapshot_stale_minutes, live_refresh_cooldown_seconds,
	// device_infer_hours) is absent for the same kind of reason: see
	// UISettings.
	"risk.sub_spread_off":       true,
	"risk.devices_off":          true,
	"risk.usage_shift_off":      true,
	"risk.login_country_off":    true,
	"risk.dest_block_off":       true,
	"risk.dest_block_threshold": true,
	"risk.min_days":             true,
	"risk.max_devices":          true,
	"risk.usage_ratio":          true,
	"risk.usage_floor_gb":       true,
	"risk.login_warmup_logins":  true,
	"risk.login_hold_days":      true,
	"risk.usage_warmup_days":    true,
	"risk.usage_flag_days":      true,
	"risk.usage_suspect_days":   true,
	// 2FA methods (login / enroll) — auth_local / twofa / passkey / login2fa.
	"security.totp_enabled":      true,
	"security.passkey_enabled":   true,
	"security.twofa_allow_email": true,
	// Notification thresholds — mailer.processUser.
	"notify.expire_before_days":     true,
	"notify.traffic_remain_percent": true,
	// Emergency access (break-glass over-limit grant) — user.emergencyFloor /
	// UseEmergencyAccess / EmergencyAccessStatusForUser.
	"security.emergency_access_enabled":   true,
	"security.emergency_access_hours":     true,
	"security.emergency_access_max_count": true,
	"security.emergency_access_quota_gb":  true,
	// Login policy (post-identity portal locks) — user_me ChangePassword /
	// PutRules / profile. DisallowLocalLogin / LoginMode stay GLOBAL (decided
	// pre-identity, §10-1), so they are deliberately NOT in this set.
	"auth.disallow_user_password_change": true,
	"runtime.allow_user_personal_rules":  true,
	// Subscription policy — render cosmetics (render.loadRenderSettings) +
	// anti-abuse (sub handler). sub_path / SubClients / SubClientFilterMode stay
	// GLOBAL: the route prefix is registered once, and client detection runs
	// before the token resolves a user.
	"sub.sub_update_interval_hours":    true,
	"sub.sub_profile_name_template":    true,
	"sub.sub_region_flag_prefix":       true,
	"sub.sub_address_family":           true,
	"sub.sub_block_auto_disable":       true,
	"sub.sub_block_auto_disable_count": true,
	"sub.sub_block_notify_user":        true,
	"sub.sub_block_notify_max_per_day": true,
}

// ScopedSettings resolves the EFFECTIVE settings for a scope: the global
// SettingsRepo value overlaid with a group's sparse overrides (global ⊕ group).
// Load returns the global value unchanged (equivalent to SettingsRepo.Load);
// LoadForGroup / LoadForUser apply the group's overrides on top of the
// already-defaulted global base. GroupID 0 resolves to pure global. v3.8.0 is
// two-level (global + group) only — there is no per-user scope.
type ScopedSettings interface {
	Load(ctx context.Context, defaults UISettings) (UISettings, error)
	LoadForGroup(ctx context.Context, groupID int64, defaults UISettings) (UISettings, error)
	LoadForUser(ctx context.Context, u *domain.User, defaults UISettings) (UISettings, error)
}

type MailRepo interface {
	LoadSettings(ctx context.Context, defaults domain.MailSettings) (domain.MailSettings, error)
	SaveSettings(ctx context.Context, s domain.MailSettings) error
	ListTemplates(ctx context.Context) ([]*domain.MailTemplate, error)
	GetTemplate(ctx context.Context, kind domain.MailReminderKind) (*domain.MailTemplate, error)
	SaveTemplate(ctx context.Context, t *domain.MailTemplate) error
	HasSent(ctx context.Context, userID int64, kind domain.MailReminderKind, windowKey string) (bool, error)
	RecordSent(ctx context.Context, userID int64, kind domain.MailReminderKind, windowKey, toEmail string) error
	// ReserveSentSlot atomically inserts the (user, kind, windowKey) row and
	// reports whether THIS call won the insert (true) or it already existed
	// (false). Lets capped soft notifications reserve a per-day slot before
	// sending so concurrent senders can't both clear the same cap. Like
	// RecordSent it relies on OnConflict DoNothing; the only difference is the
	// boolean return.
	ReserveSentSlot(ctx context.Context, userID int64, kind domain.MailReminderKind, windowKey, toEmail string) (bool, error)
	// CountSentInWindow counts mail_sent rows for (user, kind) whose window_key
	// starts with the given prefix. Lets soft notifications (e.g. the
	// blocked-client warning) cap at N per day by passing the date as prefix.
	CountSentInWindow(ctx context.Context, userID int64, kind domain.MailReminderKind, windowKeyPrefix string) (int64, error)
	// Audit-style readers over the same mail_sent table — surfaced to
	// admin's Logs → Email tab. ListSent / ClearSent / DeleteSentBefore
	// mirror the SubLogRepo verb names so the handler / cron code uses
	// the same shape across log tables.
	ListSent(ctx context.Context, filter EmailLogFilter) ([]*domain.EmailLog, int64, error)
	ClearSent(ctx context.Context) error
	DeleteSentBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

// EmailLogFilter mirrors SubLogFilter — pagination + optional narrowing
// by user_id / time range. Used by the admin Email logs tab.
type EmailLogFilter struct {
	Pagination
	UserID *int64
	// Search: case-insensitive substring across to_email / kind and the joined
	// user's upn / display_name.
	Search string
	Since  *time.Time
	Until  *time.Time
}

// SAMLReplayRepo is the durable half of SAML assertion replay protection.
//
// crewjam/saml validates an assertion's signature and its NotBefore /
// NotOnOrAfter window but does NOT keep a consumed-ID set, so without this a
// captured SAMLResponse can simply be submitted again while it is still inside
// that window. The in-process cache (service/auth/saml_replay.go) closes that
// for one running process; persisting the consumed IDs closes the two windows
// it cannot:
//   - a panel restart drops the in-memory set, re-opening replay for every
//     assertion still inside its validity window;
//   - a second panel instance (HA / load-balanced) has its own empty set, so an
//     assertion consumed on instance A still replays on instance B.
//
// SeenOrAdd must be ATOMIC (insert-if-absent in one statement) — a
// read-then-write would let two concurrent submissions of the same stolen
// assertion both observe "not seen".
type SAMLReplayRepo interface {
	// SeenOrAdd records the assertion ID and reports whether it had already
	// been consumed and is still within `expiresAt`. A row whose expiry has
	// passed is NOT a replay (the assertion itself would be rejected as expired
	// anyway) and is refreshed in place.
	SeenOrAdd(ctx context.Context, assertionID string, expiresAt time.Time, now time.Time) (bool, error)
	// DeleteExpired drops consumed IDs whose window has closed. Nothing depends
	// on them afterwards, so this is pure housekeeping.
	DeleteExpired(ctx context.Context, now time.Time) (int64, error)
}

// SAMLRequestRepo is the server-side record of SP-initiated SAML logins. It
// exists because RelayState round-trips through the IdP and is therefore
// attacker-controlled: without a record, "we started this login" is a claim the
// request makes about itself, and the AuthnRequest ID it carries is just a
// string the attacker also controls (ADR 0036 D2).
type SAMLRequestRepo interface {
	// Create records a new login request. A duplicate TokenHash is an error:
	// the token is 32 random bytes, so a collision means a broken source of
	// randomness or a caller recycling a token, and neither should be papered
	// over.
	Create(ctx context.Context, req *domain.SAMLLoginRequest) error

	// Consume atomically claims the request and returns it, or returns
	// domain.ErrSAMLRequestInvalid.
	//
	// The claim requires the token hash, browser hash and config digest to ALL
	// match, the row to be unconsumed, and the window to still be open — as one
	// conditional statement. A read followed by an unconditional write would let
	// two concurrent ACS posts both believe they had claimed it, which is the
	// same defect the replay set avoids via its primary key.
	//
	// A failed claim leaves the row untouched, so a wrong guess cannot burn the
	// legitimate browser's request.
	Consume(ctx context.Context, tokenHash, browserHash, configDigest string, now time.Time) (*domain.SAMLLoginRequest, error)

	// DeleteExpired drops requests whose window has closed. Consumed rows are
	// kept until then on purpose: that is what makes a replayed POST report
	// "already used" instead of "unknown token".
	DeleteExpired(ctx context.Context, now time.Time) (int64, error)
}

// SAMLConfigRepo persists the panel's SAML/SSO configuration in the
// relational DB so admin can edit it from the panel without shell access.
type SAMLConfigRepo interface {
	// Load returns the current SAML config, or default disabled config when
	// no row has been persisted yet.
	Load(ctx context.Context) (*config.SAMLConfig, error)
	Save(ctx context.Context, c *config.SAMLConfig) error
}

// OIDCConfigRepo persists the panel's OIDC/OAuth2 SSO configuration.
// Same single-row pattern as SAMLConfigRepo.
type OIDCConfigRepo interface {
	Load(ctx context.Context) (*config.OIDCConfig, error)
	Save(ctx context.Context, c *config.OIDCConfig) error
}

// Repos aggregates all repository ports for dependency injection.
type Repos struct {
	// Transit is the managed relay state store (one row per managed relay
	// line: forward key, entry confirmation, relayed traffic).
	Transit       TransitRepo
	TransitLinks  TransitLinkRepo
	TransitProbe  TransitProbeRepo
	TransitFronts TransitFrontRepo
	// SourceGuard holds the fetched Cloudflare ranges and the sources a landing
	// refused (ADR 0044).
	SourceGuard             SourceGuardRepo
	TransitRoutes           TransitRouteRepo
	User                    UserRepo
	Group                   GroupRepo
	Node                    NodeRepo
	Separator               SeparatorRepo
	Ownership               OwnershipRepo
	PSPClient               PSPClientRepo
	NodeAgent               NodeAgentRepo
	NativeAgentProvisioning NativeAgentProvisioningRepo
	ServerMigration         ServerMigrationRepo
	NodeAgentIssue          NodeAgentIssueRepo
	NodeAgentTask           NodeAgentTaskRepo
	NativeDesired           NativeDesiredSnapshotRepo
	NodeHostMetric          NodeHostMetricRepo
	Traffic                 TrafficRepo
	NodeTraffic             NodeTrafficRepo
	Audit                   AuditRepo
	AuthEvent               AuthEventRepo
	AuthToken               AuthTokenRepo
	WebAuthn                WebAuthnCredentialRepo
	SubLog                  SubLogRepo
	SyncTask                SyncTaskRepo
	RuleSet                 RuleSetRepo
	Template                TemplateRepo
	Locale                  LocaleRepo
	XUIPanel                XUIPanelRepo
	Settings                SettingsRepo
	ScopeSettings           ScopeSettingsRepo
	ScopedSettings          ScopedSettings
	Mail                    MailRepo
	SAMLConfig              SAMLConfigRepo
	SAMLReplay              SAMLReplayRepo
	SAMLRequest             SAMLRequestRepo
	OIDCConfig              OIDCConfigRepo

	Certificate   CertificateRepo
	DNSCredential DNSCredentialRepo
	ACMEAccount   ACMEAccountRepo
	CertEvent     CertEventRepo
}

// TransitRepo stores the sync-owned state of managed relay lines.
type TransitRepo interface {
	Ensure(ctx context.Context, nodeID int64, relayID string) (domain.TransitForward, error)
	ListByNodes(ctx context.Context, nodeIDs []int64) ([]domain.TransitForward, error)
	ListByIDs(ctx context.Context, ids []int64) ([]domain.TransitForward, error)
	SetApplied(ctx context.Context, id int64, applied domain.ManagedForward, at time.Time) (bool, error)
	ClearApplied(ctx context.Context, id int64) (bool, error)
	// RecordCounters folds one cumulative sample of forward id, reported by
	// entry server entryPanelID, into its totals and into that entry's hour.
	RecordCounters(ctx context.Context, id, entryPanelID int64, up, down int64, epoch uint64) error
	// SumForwardTrafficSince is the bytes relayed, both directions, in the
	// hours starting at or after since: one sum per forward and entry server.
	SumForwardTrafficSince(ctx context.Context, since time.Time) ([]domain.ForwardTrafficSum, error)
	// PruneForwardHourlyBefore deletes the forwards' hourly traffic before
	// cutoff; their lifetime totals stay.
	PruneForwardHourlyBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

// TransitProbeRepo stores the probe windows entry servers report for their
// links and forwards, with the hysteresis state that decides withholding.
type TransitProbeRepo interface {
	// Apply reads one object's row under a lock, passes it (nil when new) to
	// update and stores the result; update may decline with write=false. It
	// returns the row before and after.
	Apply(ctx context.Context, panelID int64, key, kind string,
		update func(prev *domain.ProbeState) (next domain.ProbeState, write bool, err error)) (prev *domain.ProbeState, next domain.ProbeState, err error)
	List(ctx context.Context) ([]domain.ProbeState, error)
	ListProbePorts(ctx context.Context, panelID int64, now time.Time) ([]domain.ProbeState, error)
	// PruneExcept deletes the rows of a server whose object is not in keep.
	PruneExcept(ctx context.Context, panelID int64, keep []string) (int64, error)
	// ClearWithheld clears every withheld flag and reports how many changed.
	ClearWithheld(ctx context.Context) (int64, error)
}

// TransitFrontRepo stores the SNI fronts (transit.sni.v1) of Passwall Node
// servers: one row per shared port.
type TransitFrontRepo interface {
	ListByPanel(ctx context.Context, panelID int64) ([]domain.TransitFront, error)
	List(ctx context.Context) ([]domain.TransitFront, error)
	Get(ctx context.Context, id int64) (domain.TransitFront, error)
	// Create stores a front; a second one on the same (server, port) is
	// domain.ErrAlreadyExists.
	Create(ctx context.Context, front domain.TransitFront) (domain.TransitFront, error)
	Update(ctx context.Context, front domain.TransitFront) (domain.TransitFront, error)
	Delete(ctx context.Context, panelID, id int64) (bool, error)
}

// TransitRouteRepo stores the routes by destination (transit.route.v1) of
// nodes, and the digests of what was sent and confirmed.
type TransitRouteRepo interface {
	// Get returns a node's routes; a node without any is an empty value.
	Get(ctx context.Context, nodeID int64) (domain.NodeRoutes, error)
	// List returns every node that has routes, by node id.
	List(ctx context.Context) ([]domain.NodeRoutes, error)
	// Replace stores the node's routes whole and keeps its delivery digests. It
	// takes the destination state lock first, and routes for a node that no
	// longer exists are refused (domain.ErrNotFound; clearing is always allowed): the lists the routes name must
	// exist (domain.ErrNotFound otherwise) and cannot be deleted until the routes
	// let go of them, and the kept content of lists no route names any more is
	// dropped in the same transaction.
	Replace(ctx context.Context, nodeID int64, routes []domain.DestRoute) error
	// RecordSent stores the digest of the routes put in the node's config ("":
	// none) and the reason the node is withheld ("": it is sent); SetApplied the digest its server confirmed. Both write only on a
	// change and report whether they did.
	RecordSent(ctx context.Context, nodeID int64, digest, withheld string, at time.Time) (bool, error)
	SetApplied(ctx context.Context, nodeID int64, digest string, at time.Time) (bool, error)
	// GoodList, SaveGoodList and ForgetGoodList keep the last expansion of a list
	// that gave a route something to match by, which a route compiles from while
	// an automatic refresh leaves the list empty or unavailable.
	GoodList(ctx context.Context, listID int64) (domains, cidrs []string, found bool, err error)
	SaveGoodList(ctx context.Context, listID int64, digest string, domains, cidrs []string) error
	ForgetGoodList(ctx context.Context, listID int64) error
}

// TransitLinkRepo stores the tunnels between Passwall Node servers.
type TransitLinkRepo interface {
	EnsureLink(ctx context.Context, entry, exit int64, create func() (domain.TransitLink, error)) (domain.TransitLink, error)
	GetLink(ctx context.Context, entry, exit int64) (domain.TransitLink, error)
	ListLinks(ctx context.Context) ([]domain.TransitLink, error)
	UpdateLinkSettings(ctx context.Context, id int64, settings domain.TransitLinkSettings) error
	RecordLinkSent(ctx context.Context, id int64, side domain.LinkSide, digest string, port int, bound []string) (bool, error)
	SetLinkApplied(ctx context.Context, id int64, side domain.LinkSide, digest string) (bool, error)
	// DeleteLink removes the link of a pair, which frees its port on the exit
	// server. It reports whether one existed.
	DeleteLink(ctx context.Context, entry, exit int64) (bool, error)
	RecordLinkCounters(ctx context.Context, id int64, side domain.LinkSide, up, down int64, epoch uint64) error
	// LinkEnds resolves link ids to their two servers in one read. An unknown
	// id is absent from the result. A link's pair never changes, so an answer
	// stays true for as long as the link exists. A link IS deleted when nothing
	// uses its pair any more (routes by destination stop using an exit, and no
	// node leaves through it by default); audit hits still buffered that name a
	// deleted link are then dropped as egress_unknown (the receiver cannot tell
	// which servers they left through), and counted, never mis-attributed.
	LinkEnds(ctx context.Context, ids []int64) (map[int64]domain.TransitLinkEnds, error)
}

// SourceGuardRepo stores what the source guard keeps between syncs.
type SourceGuardRepo interface {
	// LoadCloudflare returns the last good fetch; ok is false when none was
	// stored.
	LoadCloudflare(ctx context.Context) (ranges domain.CloudflareRanges, ok bool, err error)
	SaveCloudflare(ctx context.Context, ranges domain.CloudflareRanges) error
	// RecordHits stores the latest report of refused sources of a server: each
	// (set, listener, ip) is replaced by what was reported, and the server's rows
	// are pruned to the newest limit rows and to those seen since cutoff.
	RecordHits(ctx context.Context, panelID int64, hits []domain.SourceGuardHit, cutoff time.Time, limit int) error
	// ListHits returns the stored sources of the given servers, newest first.
	ListHits(ctx context.Context, panelIDs []int64) ([]domain.SourceGuardHit, error)
	// ClearHits removes the rows of one set and source address, and reports how
	// many went.
	ClearHits(ctx context.Context, set, ip string) (int64, error)
}
