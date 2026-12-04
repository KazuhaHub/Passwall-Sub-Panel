package user

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// ProcessDueBatch reports how many tasks it ran and how many did not succeed.
// Rows of another processor's type are not counted: the loop takes another
// batch only when this processor's own work filled the window.
func TestProcessDueBatchCountsRunAndFailed(t *testing.T) {
	repo := &typedDueRepo{}
	for i := 1; i <= 3; i++ {
		repo.queue = append(repo.queue, &domain.SyncTask{ID: int64(i), Type: domain.SyncTaskUserResync, TargetType: "user", TargetID: 990 + int64(i)})
	}
	svc := &Service{
		users:    &memoryUserRepo{byID: map[int64]*domain.User{}}, // users absent: each resync completes
		groups:   &bfGroupRepo{g: &domain.Group{ID: 1}},
		selector: bfSelector{},
		settings: bfSettings{},
		tasks:    repo,
	}
	svc.SetSharedMigrator(&resyncMigrator{})
	svc.SetSharedLifecycleSyncer(&failingSharedLife{})

	ran, failed, err := svc.ProcessDueBatch(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if ran != 2 || failed != 0 {
		t.Fatalf("ran=%d failed=%d, want 2 and 0", ran, failed)
	}
}

// A task whose run panics used to leave its row in "running" until the next
// boot (ResetRunning only runs then), and GetActiveByTarget deduped every later
// enqueue for that target onto a task that never ran. The panic has to take the
// processor's normal failure path: retry-pending with the attempt counted and a
// short error, and the next task in the batch still runs.
func TestProcessDueBatchTurnsATaskPanicIntoARetry(t *testing.T) {
	tasks := &dueTaskRepo{due: []*domain.SyncTask{
		{ID: 1, Type: domain.SyncTaskUserResync, TargetType: "user", TargetID: 7, Attempts: 2},
		{ID: 2, Type: domain.SyncTaskUserResync, TargetType: "user", TargetID: 8},
	}}
	svc := &Service{
		users: &memoryUserRepo{byID: map[int64]*domain.User{
			7: {ID: 7, UPN: "u7@example.com", Enabled: true, GroupID: 1},
		}}, // user 8 absent: its resync completes
		groups:   &bfGroupRepo{g: &domain.Group{ID: 1}},
		selector: bfSelector{nodes: []*domain.Node{{ID: 10, PanelID: 1, DesiredProtocol: "vless"}}},
		settings: bfSettings{},
		tasks:    tasks,
	}
	svc.SetSharedMigrator(&panickingMigrator{})
	svc.SetSharedLifecycleSyncer(&failingSharedLife{})

	ran, failed, err := svc.ProcessDueBatch(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if ran != 2 || failed != 1 {
		t.Fatalf("ran=%d failed=%d, want 2 and 1", ran, failed)
	}
	msg, ok := tasks.retried[1]
	if !ok || !strings.HasPrefix(msg, "panic: ") || len(msg) > 200 || strings.Contains(msg, "goroutine") {
		t.Fatalf("task 1 retry error = %q (retried=%v), want a short \"panic: ...\" text", msg, tasks.retried)
	}
	if !slices.Equal(tasks.succeeded, []int64{2}) {
		t.Fatalf("succeeded = %v, want the later task 2 to still run", tasks.succeeded)
	}
}

type panickingMigrator struct{ resyncMigrator }

func (*panickingMigrator) ProvisionUser(context.Context, int64) error {
	var m map[string]int
	m["x"] = 1
	return nil
}
