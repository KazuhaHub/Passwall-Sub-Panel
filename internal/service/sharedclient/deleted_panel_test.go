package sharedclient

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

// mapPool answers ErrPanelNotRegistered for every panel it holds no client for,
// as the production pool does.
type mapPool struct {
	ports.XUIPool
	byID map[int64]ports.XUIClient
}

func (p mapPool) Get(id int64) (ports.XUIClient, error) {
	if c, ok := p.byID[id]; ok {
		return c, nil
	}
	return nil, fmt.Errorf("panel id %d not registered: %w", id, ports.ErrPanelNotRegistered)
}

type fakePanels struct {
	ports.XUIPanelRepo
	existing map[int64]bool
	err      error
}

func (f fakePanels) GetByID(_ context.Context, id int64) (*domain.XUIPanel, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.existing[id] {
		return &domain.XUIPanel{ID: id}, nil
	}
	return nil, domain.ErrNotFound
}

// User 18 has a row on panel 5, which the pool does not hold, and is live on
// panel 10, where one stale client of theirs waits to be cleaned up.
func unregisteredPanelFixture(panels ports.XUIPanelRepo) (*Service, *fakeClients, *fakeXUI) {
	clients := &fakeClients{attachments: []domain.PSPClientInbound{{NodeID: 1}}, byUser: []*domain.PSPClient{
		{ID: 1, UserID: 18, PanelID: 5, Email: "u18@psp.local"},
		{ID: 2, UserID: 18, PanelID: 10, Email: "u18@psp.local"},
	}}
	xui := &fakeXUI{liveClients: map[string][]int{
		"u18@psp.local":           {1},
		"u18-kf2d62608@psp.local": {1},
	}}
	svc := New(clients, mapPool{byID: map[int64]ports.XUIClient{10: xui}}, fakeNodes{})
	if panels != nil {
		svc.SetPanelRepo(panels)
	}
	return svc, clients, xui
}

func TestReconcileOrphans_DeletedPanelIsDoneAndItsRowsGo(t *testing.T) {
	svc, clients, xui := unregisteredPanelFixture(fakePanels{existing: map[int64]bool{10: true}})
	if err := svc.ReconcileOrphans(context.Background(), 18); err != nil {
		t.Fatalf("a deleted server must not fail the user's resync: %v", err)
	}
	if !slices.Equal(clients.deletedRows, []int64{1}) {
		t.Errorf("deleted rows = %v, want only the deleted server's row 1", clients.deletedRows)
	}
	if len(xui.deleted) != 1 || xui.deleted[0].email != "u18-kf2d62608@psp.local" {
		t.Errorf("the remaining server must still be cleaned, deleted = %v", xui.deleted)
	}
}

// The pool also drops a server that still exists (a conversion to Passwall Node
// whose outcome is unknown takes it out until it is resolved). Its clients may
// be live, so its rows stay and the failure is reported for the task to retry.
// The same goes for a server whose existence could not be established.
func TestUnregisteredPanelNotProvenDeletedKeepsRowsAndFails(t *testing.T) {
	lookupErr := errors.New("database is down")
	cases := map[string]ports.XUIPanelRepo{
		"still exists":  fakePanels{existing: map[int64]bool{5: true, 10: true}},
		"lookup failed": fakePanels{err: lookupErr},
		"repo unwired":  nil,
	}
	for name, panels := range cases {
		t.Run("reconcile/"+name, func(t *testing.T) {
			svc, clients, xui := unregisteredPanelFixture(panels)
			if err := svc.ReconcileOrphans(context.Background(), 18); !errors.Is(err, ports.ErrPanelNotRegistered) {
				t.Fatalf("err = %v, want ErrPanelNotRegistered", err)
			}
			if len(clients.deletedRows) != 0 {
				t.Errorf("rows deleted: %v", clients.deletedRows)
			}
			if len(xui.deleted) != 1 {
				t.Errorf("the other server must still be cleaned, deleted = %v", xui.deleted)
			}
		})
		t.Run("delete user/"+name, func(t *testing.T) {
			svc, clients, _ := unregisteredPanelFixture(panels)
			if err := svc.DeleteSharedForUser(context.Background(), 18); !errors.Is(err, ports.ErrPanelNotRegistered) {
				t.Fatalf("err = %v, want ErrPanelNotRegistered", err)
			}
			if !slices.Equal(clients.deletedRows, []int64{2}) {
				t.Errorf("deleted rows = %v, want only row 2", clients.deletedRows)
			}
		})
	}
}

// A registered server that does not answer is unavailable, not deleted.
func TestReconcileOrphans_UnreachablePanelIsStillReported(t *testing.T) {
	svc, clients, xui := unregisteredPanelFixture(fakePanels{})
	clients.byUser = clients.byUser[1:]
	xui.listErrOnCall = 1
	if err := svc.ReconcileOrphans(context.Background(), 18); err == nil {
		t.Fatal("an unreachable server must be reported")
	}
	if len(clients.deletedRows) != 0 {
		t.Fatalf("rows deleted: %v", clients.deletedRows)
	}
}

// Otherwise a user with a row on a deleted server could never be deleted.
func TestDeleteSharedForUser_DeletedPanelOnlyDropsRows(t *testing.T) {
	svc, clients, _ := unregisteredPanelFixture(fakePanels{existing: map[int64]bool{10: true}})
	if err := svc.DeleteSharedForUser(context.Background(), 18); err != nil {
		t.Fatal(err)
	}
	slices.Sort(clients.deletedRows)
	if !slices.Equal(clients.deletedRows, []int64{1, 2}) {
		t.Fatalf("deleted rows = %v, want both", clients.deletedRows)
	}
}
