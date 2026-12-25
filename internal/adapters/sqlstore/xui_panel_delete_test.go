package sqlstore

import (
	"context"
	"errors"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// Nothing can read or reach a deleted server's clients again, so their rows go
// with it; a refused deletion and another server's rows are left alone.
func TestPanelDeleteRemovesItsSharedClients(t *testing.T) {
	r := newPanelRepo(t)
	ctx := context.Background()
	clients := &pspClientRepo{db: r.db}
	gone := seedPanel(t, r)
	kept := &domain.XUIPanel{Kind: domain.PanelKind3XUI, Name: "osaka", URL: "https://o.example", APIToken: "t"}
	if err := r.Save(ctx, kept); err != nil {
		t.Fatal(err)
	}
	add := func(panelID, nodeID int64) int64 {
		t.Helper()
		id, err := clients.Create(ctx, &domain.PSPClient{UserID: 18, PanelID: panelID, Email: "u18@psp.local"})
		if err != nil {
			t.Fatal(err)
		}
		if err := clients.SetInbounds(ctx, id, []domain.PSPClientInbound{{ClientID: id, NodeID: nodeID}}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	goneID, keptID := add(gone.ID, 101), add(kept.ID, 102)

	node := &nodeRow{PanelID: gone.ID, InboundID: 1, DisplayName: "n"}
	if err := r.db.Create(node).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(ctx, gone.ID); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("delete with a node attached = %v, want ErrValidation", err)
	}
	if _, err := clients.GetByID(ctx, goneID); err != nil {
		t.Fatalf("a refused deletion must keep the rows: %v", err)
	}
	if err := r.db.Delete(node).Error; err != nil {
		t.Fatal(err)
	}

	if err := r.Delete(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := clients.GetByID(ctx, goneID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("the deleted server's client row: err = %v, want ErrNotFound", err)
	}
	if atts, err := clients.ListInbounds(ctx, goneID); err != nil || len(atts) != 0 {
		t.Errorf("the deleted server's attachments = %v, %v; want none", atts, err)
	}
	if _, err := clients.GetByID(ctx, keptID); err != nil {
		t.Errorf("another server's client row: %v", err)
	}
	if atts, err := clients.ListInbounds(ctx, keptID); err != nil || len(atts) != 1 {
		t.Errorf("another server's attachments = %v, %v; want one", atts, err)
	}
}
