// Package group implements panel-side Group CRUD and tag-filter evaluation.
package group

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

type Service struct {
	groups ports.GroupRepo
	nodes  ports.NodeRepo
	scope  ports.ScopeSettingsRepo
	// enabledCache memoizes nodes.ListEnabled for a short TTL (NodesFor → /sub
	// render); now is its clock seam (defaults to time.Now).
	enabledCache *nodeListCache
	now          func() time.Time

	// Eligibility (allowlist groups): the reads it rests on, late-bound; a
	// per-panel cache of the answer; the resyncer a capability change drives;
	// and the cached member counts TagMatchedMembers answers from.
	elig      EligibilityDeps
	eligCache *eligibilityCache
	resyncer  MemberResyncer
	countMu   sync.Mutex
	counts    map[int64]memberCountEntry
	// countVersion moves on every InvalidateMembers so an in-flight count read
	// cannot repopulate what was just dropped.
	countVersion uint64
}

func New(groups ports.GroupRepo, nodes ports.NodeRepo, scope ports.ScopeSettingsRepo) *Service {
	return &Service{
		groups:       groups,
		nodes:        nodes,
		scope:        scope,
		enabledCache: newNodeListCache(enabledNodesTTL),
		now:          time.Now,
		eligCache:    newEligibilityCache(eligibilityTTL),
	}
}

func (s *Service) Get(ctx context.Context, id int64) (*domain.Group, error) {
	return s.groups.GetByID(ctx, id)
}

func (s *Service) GetBySlug(ctx context.Context, slug string) (*domain.Group, error) {
	return s.groups.GetBySlug(ctx, slug)
}

func (s *Service) List(ctx context.Context) ([]*domain.Group, error) {
	return s.groups.List(ctx)
}

func (s *Service) ListPaged(ctx context.Context, p ports.Pagination) ([]*domain.Group, int64, error) {
	return s.groups.ListPaged(ctx, p)
}

// CountMembers exposes the repo-level member count for display in the
// admin UI without leaking the repo abstraction.
func (s *Service) CountMembers(ctx context.Context, id int64) (int64, error) {
	return s.groups.CountMembers(ctx, id)
}

// CountMembersByGroups is the batch form used by the /admin/groups list
// to avoid the per-row Count(*) N+1.
func (s *Service) CountMembersByGroups(ctx context.Context, ids []int64) (map[int64]int64, error) {
	return s.groups.CountMembersByGroups(ctx, ids)
}

func (s *Service) Create(ctx context.Context, g *domain.Group) error {
	if g.Slug == "" || g.Name == "" {
		return fmt.Errorf("%w: slug and name required", domain.ErrValidation)
	}
	return s.groups.Create(ctx, g)
}

func (s *Service) Update(ctx context.Context, g *domain.Group) error {
	if err := s.groups.Update(ctx, g); err != nil {
		return err
	}
	// The group's allowlist is part of the row: which nodes it includes may
	// have changed for every panel.
	s.InvalidateEligibility(0)
	return nil
}

// Delete refuses to remove a group that still has members; the admin must
// reassign users first.
func (s *Service) Delete(ctx context.Context, id int64) error {
	n, err := s.groups.CountMembers(ctx, id)
	if err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("%w: group has %d members", domain.ErrConflict, n)
	}
	if err := s.groups.Delete(ctx, id); err != nil {
		return err
	}
	// The row carried the group's allowlist and its owned lists went with it
	// (one transaction in the store): nothing cached about it may outlive it.
	s.InvalidateEligibility(0)
	// Clean up the group's per-scope setting overrides so they don't linger as
	// orphan rows. (Group IDs never recycle, so they'd be inert anyway, but tidy.)
	if s.scope != nil {
		if derr := s.scope.DeleteScope(ctx, "group", id); derr != nil {
			return derr
		}
	}
	return nil
}

// NodesFor returns the nodes a group's members get clients on and see in their
// subscription: the nodes the tag_filter selects (all of them for TagFilter.All)
// and, for a group with an allowlist, only those that can enforce it
// (Eligible). Sorted by the global node sort_order (group.layout overrides
// happen later in the render pipeline).
func (s *Service) NodesFor(ctx context.Context, g *domain.Group) ([]*domain.Node, error) {
	all, err := s.listEnabledCached(ctx)
	if err != nil {
		return nil, err
	}
	if g.TagFilter.All && !allowlisted(g) {
		return all, nil
	}
	out := make([]*domain.Node, 0, len(all))
	for _, n := range all {
		ok, err := s.Eligible(ctx, n, g)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, n)
		}
	}
	return out, nil
}

// Matches reports whether a node satisfies a group's tag_filter. Exported so
// callers (e.g. node.Service when syncing clients onto a freshly-created
// inbound) can ask "which groups would now include this node?" without
// duplicating the filter semantics.
func Matches(n *domain.Node, filter domain.TagFilter) bool {
	if filter.All {
		return true
	}
	return matchFilter(n, filter)
}

// matchFilter dispatches on TagFilter.Mode. Empty / "all" → AND; "any" → OR.
// No condition at all matches nothing under either (ADR 0046 §2): a group
// nobody has configured must not hand out every node. All is how a group is
// given everything.
func matchFilter(n *domain.Node, f domain.TagFilter) bool {
	if f.Empty() {
		return false
	}
	switch filterMode(f.Mode) {
	case "any":
		return matchAny(n, f.Tags)
	default:
		return matchAll(n, f.Tags)
	}
}

// matchAll returns true when every condition matches. Conditions have the
// form "region:XX", "tag:yy", "server:zz" or any "key:value" — the implementation
// treats "region" specially and falls back to a literal tag match.
func matchAll(n *domain.Node, conds []string) bool {
	for _, c := range conds {
		if !matchOne(n, c) {
			return false
		}
	}
	return true
}

// matchAny returns true when at least one condition matches.
func matchAny(n *domain.Node, conds []string) bool {
	for _, c := range conds {
		if matchOne(n, c) {
			return true
		}
	}
	return false
}

func matchOne(n *domain.Node, cond string) bool {
	// Trim the whole condition AND each side of the colon. The settings UI
	// shows examples like "region:XX / tag:YY" without spaces, but admins
	// commonly type "tag: reality" with a space after the colon — without
	// trimming, val would be " reality" and HasTag(" reality") wouldn't
	// match the stored tag "reality".
	key, val, keyed := splitCond(cond)
	if keyed {
		switch key {
		case "region":
			return strings.EqualFold(n.Region, val)
		case "tag":
			return n.HasTag(val)
		case "node":
			// node:<address> matches the node's ServerAddress — the
			// hostname clients connect to. Added in v3.0.0-beta.11 when
			// the admin UI's "Server" picker was renamed "Node" and
			// rewired to surface server_address values.
			return strings.EqualFold(n.ServerAddress, val)
		default:
			// server:xxx / vendor:yyy / any unknown custom key — stored
			// as a tag verbatim. Reassemble from the trimmed parts so
			// "server: foo" still matches a stored "server:foo".
			// `server:` stays as a literal tag lookup (not ServerAddress)
			// for backward compatibility with any pre-beta.11 groups —
			// admins who want ServerAddress matching use `node:`.
			return n.HasTag(key + ":" + val)
		}
	}
	// no colon: treat the whole condition as a tag
	return n.HasTag(val)
}

// filterMode folds TagFilter.Mode onto the two conjunctions the matcher
// knows: "any" is OR, everything else ("", "all", anything unrecognised) is
// AND. matchFilter and SameFilter both go through it so they cannot disagree.
func filterMode(mode string) string {
	if mode == "any" {
		return "any"
	}
	return "all"
}

// splitCond applies matchOne's trimming: the whole condition, then each side
// of the first colon. A colon only separates a key when something precedes it
// (i > 0 after trimming); otherwise the trimmed condition is a bare tag.
func splitCond(cond string) (key, val string, keyed bool) {
	cond = strings.TrimSpace(cond)
	if i := strings.IndexByte(cond, ':'); i > 0 {
		return strings.TrimSpace(cond[:i]), strings.TrimSpace(cond[i+1:]), true
	}
	return "", cond, false
}

// canonicalConds returns the conditions as matchOne sees them, sorted and
// without duplicates. Neither AND nor OR depends on order or repetition, so
// two lists with the same canonical form select the same nodes.
func canonicalConds(conds []string) []string {
	out := make([]string, 0, len(conds))
	for _, c := range conds {
		if key, val, keyed := splitCond(c); keyed {
			out = append(out, key+":"+val)
		} else {
			out = append(out, val)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// SameFilter reports whether two tag filters are the same under the matcher's
// semantics, so a save that only restates the stored filter is not treated as
// a change: Mode "" and "all" are equal, conditions are compared after
// matchOne's trimming, and their order and repetition are ignored.
//
// It is deliberately syntactic beyond that and errs towards "changed": case
// is kept (tag: is case-sensitive), "tag:x" and "x" stay distinct although
// both test the tag x. A false "changed" costs one redundant member resync; a
// false "same" would leave memberships stale. Two filters with no condition
// are the same under any mode: neither selects anything.
func SameFilter(a, b domain.TagFilter) bool {
	if a.All || b.All {
		return a.All == b.All
	}
	if a.Empty() || b.Empty() {
		return a.Empty() == b.Empty()
	}
	return filterMode(a.Mode) == filterMode(b.Mode) &&
		slices.Equal(canonicalConds(a.Tags), canonicalConds(b.Tags))
}
