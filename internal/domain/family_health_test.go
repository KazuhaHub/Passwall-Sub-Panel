package domain

import "testing"

// A FamilyHealth snapshot is only rewritten by the next health pass (and never
// for a disabled node), so an entry whose address the admin has since cleared
// or changed must not be shown as if it described the node's current address.
func TestCurrentFamilyHealthDropsEntriesForChangedAddresses(t *testing.T) {
	n := &Node{AddressV4: "203.0.113.7", AddressV6: "", FamilyHealth: []AddressFamilyHealth{
		{Family: "v4", Address: "203.0.113.7", State: NodeHealthOK},
		{Family: "v6", Address: "2001:db8::7", State: NodeHealthUnreachable},
	}}
	got := n.CurrentFamilyHealth()
	if len(got) != 1 || got[0].Family != "v4" {
		t.Fatalf("cleared v6 must be dropped, got %+v", got)
	}

	n.AddressV4 = "203.0.113.8"
	if got := n.CurrentFamilyHealth(); len(got) != 0 {
		t.Fatalf("changed v4 must be dropped, got %+v", got)
	}

	if (&Node{}).CurrentFamilyHealth() != nil {
		t.Fatal("no snapshot must stay nil")
	}
}
