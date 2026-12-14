package node

import (
	"errors"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// ADR 0045: whatever reaches the service, a stored family address is a public
// IP literal of its family in canonical form.
func TestNormalizeFamilyAddresses(t *testing.T) {
	n := &domain.Node{AddressV4: " 8.8.8.8 ", AddressV6: "2001:4860:4860:0:0:0:0:8888"}
	if err := normalizeFamilyAddresses(n); err != nil || n.AddressV4 != "8.8.8.8" || n.AddressV6 != "2001:4860:4860::8888" {
		t.Fatalf("canonical form: %+v %v", n, err)
	}
	for _, bad := range []domain.Node{{AddressV4: "host.example"}, {AddressV6: "8.8.8.8"}, {AddressV4: "192.168.1.1"}} {
		bad := bad
		if err := normalizeFamilyAddresses(&bad); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%+v: err = %v, want ErrValidation", bad, err)
		}
	}
	if err := normalizeFamilyAddresses(&domain.Node{}); err != nil {
		t.Errorf("unset must pass: %v", err)
	}
}
