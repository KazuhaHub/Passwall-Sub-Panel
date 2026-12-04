package node

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

// ProcessDueBatch reports how many tasks it ran and how many did not succeed.
func TestProcessDueBatchCountsRunAndFailed(t *testing.T) {
	node := &domain.Node{ID: 7, PanelID: 1, InboundID: 11, ConfigSyncState: domain.ConfigSyncPending}
	tasks := &dueTasks{task: &domain.SyncTask{ID: 1, Type: domain.SyncTaskNodeUpdate, TargetID: 7}}
	// An unreachable pool makes runNodeTask fail the way a dead panel does.
	svc := &Service{nodes: &stateRepo{node: node}, tasks: tasks, pool: unreachablePool{}}

	ran, failed, err := svc.ProcessDueBatch(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if ran != 1 || failed != 1 {
		t.Fatalf("ran=%d failed=%d, want 1 and 1", ran, failed)
	}
}

type panickingPool struct{ ports.XUIPool }

func (panickingPool) Get(int64) (ports.XUIClient, error) {
	var m map[string]int
	m["x"] = 1
	return nil, nil
}

type retryRecordingTasks struct {
	dueTasks
	retried map[int64]string
}

func (r *retryRecordingTasks) MarkRetry(_ context.Context, id int64, msg string, _ time.Time) error {
	if r.retried == nil {
		r.retried = map[int64]string{}
	}
	r.retried[id] = msg
	return nil
}

// A node task whose run panics takes the retry path (short "panic: ..." text)
// instead of staying "running" until the next boot.
func TestProcessDueBatchTurnsATaskPanicIntoARetry(t *testing.T) {
	node := &domain.Node{ID: 7, PanelID: 1, InboundID: 11, ConfigSyncState: domain.ConfigSyncPending}
	tasks := &retryRecordingTasks{dueTasks: dueTasks{task: &domain.SyncTask{ID: 1, Type: domain.SyncTaskNodeUpdate, TargetID: 7}}}
	svc := &Service{nodes: &stateRepo{node: node}, tasks: tasks, pool: panickingPool{}}

	ran, failed, err := svc.ProcessDueBatch(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if ran != 1 || failed != 1 {
		t.Fatalf("ran=%d failed=%d, want 1 and 1", ran, failed)
	}
	if msg := tasks.retried[1]; !strings.HasPrefix(msg, "panic: ") || len(msg) > 200 {
		t.Fatalf("retry error = %q, want a short \"panic: ...\" text", msg)
	}
}
