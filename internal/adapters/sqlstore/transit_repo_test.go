package sqlstore

import (
	"testing"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

func managedLanding(t *testing.T, repo *nodeRepo) *domain.Node {
	t.Helper()
	n := &domain.Node{
		PanelID: 1, InboundID: 2, DisplayName: "JP", ServerAddress: "Land.Example.com.",
		DesiredProtocol: "vless", DesiredPort: 443, Region: "JP", Enabled: true,
		Relays: []domain.RelayLine{
			{ID: "managed", Name: "via A", Address: "a.example.com", Port: 20443, Enabled: true, EntryPanelID: 9, Tags: []string{}},
			{ID: "external", Name: "CDN", Address: "cdn.example.com", Port: 0, Enabled: true, Tags: []string{}},
		},
	}
	if err := repo.Create(t.Context(), n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTransitRepoEnsureIsStableAndReadinessFollowsTheDesiredForward(t *testing.T) {
	nodes, ctx := newNodeTestRepo(t)
	transit := &transitRepo{db: nodes.db}
	landing := managedLanding(t, nodes)

	first, err := transit.Ensure(ctx, landing.ID, "managed")
	if err != nil {
		t.Fatal(err)
	}
	again, err := transit.Ensure(ctx, landing.ID, "managed")
	if err != nil || again.ID != first.ID {
		t.Fatalf("Ensure is not stable: %d then %d (%v)", first.ID, again.ID, err)
	}

	// Never confirmed: the managed line is withheld, the external one is not.
	got, err := nodes.GetByID(ctx, landing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Relays[0].Publishable() || !got.Relays[1].Publishable() {
		t.Fatalf("publishable = %v / %v", got.Relays[0].Publishable(), got.Relays[1].Publishable())
	}

	desired, ok := domain.DesiredManagedForward(got, got.Relays[0])
	if !ok || desired.Target != "land.example.com" || desired.TargetPort != 443 || desired.Port != 20443 || desired.EntryPanelID != 9 {
		t.Fatalf("desired = %+v, %v", desired, ok)
	}
	now := time.Unix(1_700_000_000, 0).UTC()
	if changed, err := transit.SetApplied(ctx, first.ID, desired, now); err != nil || !changed {
		t.Fatalf("SetApplied = %v, %v", changed, err)
	}
	if changed, err := transit.SetApplied(ctx, first.ID, desired, now.Add(time.Minute)); err != nil || changed {
		t.Fatalf("a replayed confirmation reported a change: %v, %v", changed, err)
	}
	listed, err := nodes.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !listed[0].Relays[0].Publishable() {
		t.Fatal("a confirmed managed line is not publishable")
	}

	// The line asks for another port: the old confirmation no longer counts.
	listed[0].Relays[0].Port = 20444
	if err := nodes.UpdateMetadata(ctx, listed[0]); err != nil {
		t.Fatal(err)
	}
	got, err = nodes.GetByID(ctx, landing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Relays[0].Publishable() {
		t.Fatal("a confirmation of a different forward made the line publishable")
	}

	if changed, err := transit.ClearApplied(ctx, first.ID); err != nil || !changed {
		t.Fatalf("ClearApplied = %v, %v", changed, err)
	}
	if changed, err := transit.ClearApplied(ctx, first.ID); err != nil || changed {
		t.Fatalf("a second clear reported a change: %v, %v", changed, err)
	}
}

func TestTransitRepoCountersCarryAcrossResets(t *testing.T) {
	nodes, ctx := newNodeTestRepo(t)
	transit := &transitRepo{db: nodes.db}
	landing := managedLanding(t, nodes)
	row, err := transit.Ensure(ctx, landing.ID, "managed")
	if err != nil {
		t.Fatal(err)
	}
	for _, sample := range []struct {
		up, down int64
		epoch    uint64
	}{
		{100, 1000, 1}, // first sample in an epoch counts whole
		{150, 1500, 1}, // +50 / +500
		{150, 1500, 1}, // replay: nothing
		{20, 30, 2},    // core restarted: whole sample
		{10, 10, 2},    // went backwards within an epoch: a reset, whole sample
	} {
		if err := transit.RecordCounters(ctx, row.ID, sample.up, sample.down, sample.epoch); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := transit.ListByNodes(ctx, []int64{landing.ID})
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows = %v, %v", rows, err)
	}
	if rows[0].UpBytes != 100+50+20+10 || rows[0].DownBytes != 1000+500+30+10 {
		t.Fatalf("totals = %d / %d", rows[0].UpBytes, rows[0].DownBytes)
	}
	if err := transit.RecordCounters(ctx, row.ID, -1, 0, 2); err == nil {
		t.Fatal("negative counters accepted")
	}
}

// Every booked delta also lands in the hour it was reported in, so a forward's
// today and this-month figures can be read like a listener's. The lifetime
// totals and the hours must agree: they are the same deltas.
func TestTransitRepoBooksForwardTrafficByTheHour(t *testing.T) {
	nodes, ctx := newNodeTestRepo(t)
	transit := &transitRepo{db: nodes.db}
	landing := managedLanding(t, nodes)
	row, err := transit.Ensure(ctx, landing.ID, "managed")
	if err != nil {
		t.Fatal(err)
	}
	other, err := transit.Ensure(ctx, landing.ID, "other")
	if err != nil {
		t.Fatal(err)
	}
	for _, sample := range []struct{ up, down int64 }{{100, 1000}, {150, 1500}, {150, 1500}} {
		if err := transit.RecordCounters(ctx, row.ID, sample.up, sample.down, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := transit.RecordCounters(ctx, other.ID, 7, 0, 1); err != nil {
		t.Fatal(err)
	}
	// The line moves to another entry: what the first entry relayed stays its.
	if _, err := transit.SetApplied(ctx, other.ID, domain.ManagedForward{EntryPanelID: 9, Port: 1, Target: "t", TargetPort: 2}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := transit.RecordCounters(ctx, other.ID, 10, 0, 1); err != nil {
		t.Fatal(err)
	}

	sums, err := transit.SumForwardTrafficSince(ctx, time.Now().Add(-2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got := map[[2]int64]int64{}
	for _, s := range sums {
		got[[2]int64{s.ForwardID, s.EntryPanelID}] += s.TotalBytes
	}
	if got[[2]int64{row.ID, 0}] != 150+1500 || got[[2]int64{other.ID, 0}] != 7 || got[[2]int64{other.ID, 9}] != 3 || len(got) != 3 {
		t.Fatalf("sums = %v, want 1650 for %d, and 7 then 3 by entry for %d", got, row.ID, other.ID)
	}
	// One row per forward and hour, however many samples: a replay that adds
	// nothing must not add a row either.
	var buckets int64
	// (Two only if the samples straddled the top of an hour.)
	if err := nodes.db.Model(&transitForwardHourlyRow{}).Where("forward_id = ?", row.ID).Count(&buckets).Error; err != nil || buckets > 2 {
		t.Fatalf("buckets = %d, %v; want one per hour", buckets, err)
	}
	later, err := transit.SumForwardTrafficSince(ctx, time.Now().Add(2*time.Hour))
	if err != nil || len(later) != 0 {
		t.Fatalf("a window that starts in the future = %v, %v", later, err)
	}

	deleted, err := transit.PruneForwardHourlyBefore(ctx, time.Now().Add(2*time.Hour))
	if err != nil || deleted == 0 {
		t.Fatalf("prune = %d, %v", deleted, err)
	}
	if sums, _ := transit.SumForwardTrafficSince(ctx, time.Now().Add(-2*time.Hour)); len(sums) != 0 {
		t.Fatalf("after pruning = %v", sums)
	}
	// Pruning hours never touches the lifetime totals.
	rows, _ := transit.ListByNodes(ctx, []int64{landing.ID})
	for _, r := range rows {
		if r.ID == row.ID && r.UpBytes+r.DownBytes != 1650 {
			t.Fatalf("lifetime after prune = %d", r.UpBytes+r.DownBytes)
		}
	}
}
