package render

import (
	"testing"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// The /sub render cache must serve the same Output for a (user, clientType)
// within the TTL and miss after it — the bound on staleness the polling fleet
// trades for skipping a full re-render on every poll.
func TestRenderCache_HitWithinTTLMissAfter(t *testing.T) {
	c := newRenderCache(60 * time.Second)
	t0 := time.Unix(1_700_000_000, 0)
	key := renderCacheKey{userID: 1, ct: domain.ClientMihomo}
	out := &Output{Body: []byte("config")}

	if _, ok := c.get(key, t0); ok {
		t.Fatal("empty cache must miss")
	}
	c.putIfVersion(key, out, t0, c.currentVersion())
	if got, ok := c.get(key, t0.Add(59*time.Second)); !ok || got != out {
		t.Fatalf("within TTL must hit with the same Output (got %v ok %v)", got, ok)
	}
	if _, ok := c.get(key, t0.Add(61*time.Second)); ok {
		t.Fatal("after TTL must miss (stale bound exceeded)")
	}
}

// A different (user, clientType) must never collide — no cross-tenant or
// cross-format leakage of a cached subscription body.
func TestRenderCache_KeyIsolation(t *testing.T) {
	c := newRenderCache(60 * time.Second)
	t0 := time.Unix(1_700_000_000, 0)
	mine := &Output{Body: []byte("mine")}
	c.putIfVersion(renderCacheKey{userID: 1, ct: domain.ClientMihomo}, mine, t0, c.currentVersion())

	if _, ok := c.get(renderCacheKey{userID: 2, ct: domain.ClientMihomo}, t0); ok {
		t.Fatal("different user must miss")
	}
	if _, ok := c.get(renderCacheKey{userID: 1, ct: domain.ClientSingBox}, t0); ok {
		t.Fatal("different client type must miss")
	}
	if got, ok := c.get(renderCacheKey{userID: 1, ct: domain.ClientMihomo}, t0); !ok || got != mine {
		t.Fatal("own key must hit")
	}
}

func TestRenderCache_ClearRejectsInFlightPut(t *testing.T) {
	c := newRenderCache(60 * time.Second)
	t0 := time.Unix(1_700_000_000, 0)
	key := renderCacheKey{userID: 1, ct: domain.ClientMihomo}
	version := c.currentVersion()
	c.putIfVersion(key, &Output{Body: []byte("old")}, t0, version)

	c.clear()
	if _, ok := c.get(key, t0); ok {
		t.Fatal("cleared cache must miss")
	}
	if c.putIfVersion(key, &Output{Body: []byte("stale")}, t0, version) {
		t.Fatal("render started before clear must not repopulate the cache")
	}
	if c.size() != 0 {
		t.Fatalf("stale put repopulated cache: size=%d", c.size())
	}
}

// ADR 0045: a user changing their address-family preference drops that user's
// cached documents (every client type) and nobody else's.
func TestRenderCache_InvalidateUserDropsOnlyThatUser(t *testing.T) {
	s := &Service{cache: newRenderCache(60 * time.Second)}
	t0 := time.Unix(1_700_000_000, 0)
	put := func(id int64, ct domain.ClientType) renderCacheKey {
		k := renderCacheKey{userID: id, ct: ct}
		s.cache.putIfVersion(k, &Output{Body: []byte("x")}, t0, s.cache.currentVersion())
		return k
	}
	a1, a2, b := put(1, domain.ClientMihomo), put(1, domain.ClientSingBox), put(2, domain.ClientMihomo)

	s.InvalidateUser(1)

	if _, ok := s.cache.get(a1, t0); ok {
		t.Error("user 1 mihomo entry must be dropped")
	}
	if _, ok := s.cache.get(a2, t0); ok {
		t.Error("user 1 sing-box entry must be dropped")
	}
	if _, ok := s.cache.get(b, t0); !ok {
		t.Error("another user's entry must survive")
	}
	if s.cache.bytesUsed() != 1 {
		t.Errorf("byte accounting after the drop = %d, want 1", s.cache.bytesUsed())
	}
}

// A render that began before the invalidation must not put its (old
// preference) document back.
func TestRenderCache_InvalidateUserRejectsInFlightPut(t *testing.T) {
	s := &Service{cache: newRenderCache(60 * time.Second)}
	t0 := time.Unix(1_700_000_000, 0)
	key := renderCacheKey{userID: 1, ct: domain.ClientMihomo}
	version := s.cache.currentVersion()
	s.InvalidateUser(1)
	if s.cache.putIfVersion(key, &Output{Body: []byte("stale")}, t0, version) {
		t.Fatal("a render started before the invalidation repopulated the cache")
	}
	var nilSvc *Service
	nilSvc.InvalidateUser(1) // nil-tolerant, like InvalidateAll
}
