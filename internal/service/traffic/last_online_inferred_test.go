package traffic

import (
	"context"
	"testing"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

// pollBetween runs one poll and returns the instants just before and just
// after it, the window the poll's own clock reading must fall in.
func pollBetween(t *testing.T, svc *Service) (before, after time.Time) {
	t.Helper()
	// last_online_at is compared and stored at millisecond precision.
	before = time.Now().Truncate(time.Millisecond)
	if err := svc.PollOnce(context.Background()); err != nil {
		t.Fatalf("PollOnce: %v", err)
	}
	return before, time.Now()
}

func assertLastOnlineWithin(t *testing.T, u *domain.User, before, after time.Time) {
	t.Helper()
	if u.LastOnlineAt == nil {
		t.Fatalf("last_online_at = nil, want the poll time")
	}
	if got := *u.LastOnlineAt; got.Before(before) || got.After(after) {
		t.Fatalf("last_online_at = %v, want within the poll window [%v, %v]", got, before, after)
	}
}

// A panel that reports no last-online instant (Passwall Node reports 0 for
// every client) must not leave the column empty: a user whose client moved
// bytes since its previous stored reading was online in between, so the poll
// time is recorded.
func TestPollOnce_LastOnlineInferredFromTrafficDelta(t *testing.T) {
	users, _, svc, xc := wastedIOFixture(1, 0)

	// Tick 1 is the client's first observation: the whole cumulative is the
	// delta, and it says nothing about WHEN those bytes moved.
	pollBetween(t, svc)
	if got := users.users[1].LastOnlineAt; got != nil {
		t.Fatalf("first observation set last_online_at = %v, want nil", got)
	}

	// Tick 2 with unchanged counters: idle, still nothing to record.
	pollBetween(t, svc)
	if got := users.users[1].LastOnlineAt; got != nil {
		t.Fatalf("idle tick set last_online_at = %v, want nil", got)
	}
	if users.lastOnlineRowsWritten != 0 {
		t.Fatalf("idle ticks wrote last_online_at %d times, want 0", users.lastOnlineRowsWritten)
	}

	// Tick 3: the counters advanced against a previous reading.
	xc.inbounds[0].ClientStats[0].Down += 4096
	before, after := pollBetween(t, svc)
	assertLastOnlineWithin(t, users.users[1], before, after)
	if users.lastOnlineRowsWritten != 1 {
		t.Fatalf("active tick: writes = %d, want 1", users.lastOnlineRowsWritten)
	}

	// Tick 4, idle again: the stored instant stays and nothing is rewritten.
	stored := *users.users[1].LastOnlineAt
	pollBetween(t, svc)
	if !users.users[1].LastOnlineAt.Equal(stored) || users.lastOnlineRowsWritten != 1 {
		t.Fatalf("idle tick after activity: last_online_at = %v (writes %d), want %v unchanged (writes 1)",
			users.users[1].LastOnlineAt, users.lastOnlineRowsWritten, stored)
	}
}

// A panel that reports its own instant is never overridden: that instant is
// exact, and the poll time would replace it with a later guess — by minutes
// on a healthy install, by days on the first poll after an outage, when the
// whole gap's traffic arrives as one delta.
func TestPollOnce_LastOnlineReportedValueIsNotOverriddenByDelta(t *testing.T) {
	t0 := time.Now().Add(-72 * time.Hour).Truncate(time.Second)
	users, _, svc, xc := wastedIOFixture(1, t0.UnixMilli())

	pollBetween(t, svc) // first observation
	if got := users.users[1].LastOnlineAt; got == nil || got.UnixMilli() != t0.UnixMilli() {
		t.Fatalf("reported last-online not stored: got %v, want %v", got, t0)
	}

	xc.inbounds[0].ClientStats[0].Up += 10 // bytes moved, panel still says t0
	pollBetween(t, svc)
	if got := users.users[1].LastOnlineAt.UnixMilli(); got != t0.UnixMilli() {
		t.Fatalf("last_online_at = %v, want the panel's own %v kept", users.users[1].LastOnlineAt, t0)
	}
	if users.lastOnlineRowsWritten != 1 {
		t.Fatalf("writes = %d, want 1", users.lastOnlineRowsWritten)
	}
}

// The shared-client path (the only one a migrated install has) follows the
// same rule. Its first observation seeds a zero delta, so it never marks the
// user active either.
func TestPollOnce_LastOnlineInferredForSharedClient(t *testing.T) {
	users := &fakeUserRepo{users: map[int64]*domain.User{1: {ID: 1, Enabled: true}}}
	psp := &fakePSPClientRepo{byUser: map[int64][]*domain.PSPClient{
		1: {{ID: 1, UserID: 1, PanelID: 10, Email: "u1@10"}},
	}}
	xc := &fakeXUIClient{inbounds: []ports.Inbound{{ID: 20, ClientStats: []ports.ClientTraffic{
		{Email: "u1@10", Up: 1000, Down: 2000},
	}}}}
	pool := &fakeXUIPool{clients: map[int64]ports.XUIClient{10: xc}}
	svc := New(users, &fakeOwnershipRepo{byUser: map[int64][]*domain.XUIClientEntry{}},
		&fakeTrafficRepo{}, nil, nil, pool, &fakeDisabler{})
	svc.SetPSPClientRepo(psp)

	pollBetween(t, svc) // seed
	if got := users.users[1].LastOnlineAt; got != nil {
		t.Fatalf("seeding observation set last_online_at = %v, want nil", got)
	}
	pollBetween(t, svc) // idle
	if got := users.users[1].LastOnlineAt; got != nil {
		t.Fatalf("idle tick set last_online_at = %v, want nil", got)
	}

	xc.inbounds[0].ClientStats[0].Down += 4096
	before, after := pollBetween(t, svc)
	assertLastOnlineWithin(t, users.users[1], before, after)
	if users.lastOnlineRowsWritten != 1 {
		t.Fatalf("writes = %d, want 1", users.lastOnlineRowsWritten)
	}
}

// The same on the shared path: the panel's instant stands even when the
// counter moved.
func TestPollOnce_LastOnlineSharedReportedValueIsNotOverridden(t *testing.T) {
	p := newSharedPoll(t, 0, nil)
	t0 := time.Now().Add(-72 * time.Hour).Truncate(time.Second)
	p.stats.inbounds = []ports.Inbound{{ID: 20, ClientStats: []ports.ClientTraffic{
		{Email: p.client.Email, Up: 700, Down: 500, LastOnline: t0.UnixMilli()},
	}}}
	pollBetween(t, p.svc)
	if got := p.user().LastOnlineAt; got == nil || got.UnixMilli() != t0.UnixMilli() {
		t.Fatalf("last_online_at = %v, want the panel's own %v", got, t0)
	}
}

// Free traffic is still activity: the inference reads the raw delta, not the
// charged one a factor-0 line books as zero.
func TestPollOnce_LastOnlineInferredOnFreeLine(t *testing.T) {
	p := newSharedPoll(t, 500, factorNodes(milli(0), nil))
	before := time.Now().Truncate(time.Millisecond)
	p.poll(t, 700, 500)
	if p.user().LifetimeTotalBytes != 0 {
		t.Fatalf("fixture: charged lifetime = %d, want 0 on a free line", p.user().LifetimeTotalBytes)
	}
	assertLastOnlineWithin(t, p.user(), before, time.Now())
}

// epochPoll drives a Passwall-Node-style shared client: counters carry a
// non-zero epoch that changes when the core restarts.
func epochPoll(t *testing.T, p *sharedPoll, epoch uint64, up, down int64) (before, after time.Time) {
	t.Helper()
	p.stats.inbounds = []ports.Inbound{{ID: 20, ClientStats: []ports.ClientTraffic{
		{Email: p.client.Email, Up: up, Down: down, CounterEpoch: epoch},
	}}}
	return pollBetween(t, p.svc)
}

func newEpochPoll(t *testing.T) *sharedPoll {
	p := newSharedPoll(t, 0, nil)
	p.client.LastRawUpBytes, p.client.LastRawDownBytes, p.client.LastRawTotalBytes = 0, 0, 0
	return p
}

// A client first read at 0/0 stores its epoch with a zero baseline. Its first
// bytes then seed that baseline without booking a delta — and must still
// count as activity, or a new user's first session never shows.
func TestPollOnce_LastOnlineInferredFromFirstBytesInKnownEpoch(t *testing.T) {
	p := newEpochPoll(t)
	epochPoll(t, p, 7, 0, 0)
	epochPoll(t, p, 7, 0, 0)
	if got := p.user().LastOnlineAt; got != nil {
		t.Fatalf("zero readings set last_online_at = %v, want nil", got)
	}
	before, after := epochPoll(t, p, 7, 1000, 2000)
	assertLastOnlineWithin(t, p.user(), before, after)
	if p.user().RawLifetimeTotalBytes != 0 {
		t.Fatalf("seeding reading booked %d bytes, want 0 (metering unchanged)", p.user().RawLifetimeTotalBytes)
	}
}

// The first epoch ever seen for a client arrives with whatever the counter
// already holds: no telling when those bytes moved.
func TestPollOnce_LastOnlineNotInferredFromFirstEpochEverSeen(t *testing.T) {
	p := newEpochPoll(t)
	epochPoll(t, p, 7, 1000, 2000)
	if got := p.user().LastOnlineAt; got != nil {
		t.Fatalf("first epoch ever set last_online_at = %v, want nil", got)
	}
}

// A core restart (new epoch) that already shows bytes moved them after the
// reading held from the old epoch.
func TestPollOnce_LastOnlineInferredAcrossEpochChange(t *testing.T) {
	p := newEpochPoll(t)
	epochPoll(t, p, 7, 1000, 2000)
	epochPoll(t, p, 8, 0, 0) // restarted, nothing moved yet
	if got := p.user().LastOnlineAt; got != nil {
		t.Fatalf("restart with zero counters set last_online_at = %v, want nil", got)
	}
	epochPoll(t, p, 8, 0, 0)
	before, after := epochPoll(t, p, 9, 50, 60) // restarted again, bytes already there
	assertLastOnlineWithin(t, p.user(), before, after)
}

// And the ordinary case on an epoch-carrying panel.
func TestPollOnce_LastOnlineInferredFromDeltaWithinEpoch(t *testing.T) {
	p := newEpochPoll(t)
	epochPoll(t, p, 7, 1000, 2000)
	epochPoll(t, p, 7, 1000, 2000)
	if got := p.user().LastOnlineAt; got != nil {
		t.Fatalf("idle readings set last_online_at = %v, want nil", got)
	}
	before, after := epochPoll(t, p, 7, 1500, 2000)
	assertLastOnlineWithin(t, p.user(), before, after)
}
