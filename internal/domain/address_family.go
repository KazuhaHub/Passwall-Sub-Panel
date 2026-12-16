package domain

import (
	"fmt"
	"net/netip"
	"strings"

	nodeprotocol "github.com/KazuhaHub/passwall-protocol/protocol"
)

// Dual-stack address lines (ADR 0045).
//
// A node may carry one literal address per IP family next to its ServerAddress.
// Which of them a subscriber dials is the subscriber's preference. The family
// is a spelling of the direct line, not a line of its own: it has no identity,
// factor or visibility of its own.

// Address families of a rendered direct entry. The empty string is the
// original entry that dials ServerAddress.
const (
	FamilyV4 = "4"
	FamilyV6 = "6"
)

// Subscription address-family preference values.
const (
	// AddressFamilyAuto keeps the single original entry (ServerAddress).
	AddressFamilyAuto = "auto"
	// AddressFamilyV4 / V6 dial that family's address where the node has one.
	AddressFamilyV4 = "v4"
	AddressFamilyV6 = "v6"
	// AddressFamilyBoth publishes an IPv4 and an IPv6 entry next to each other
	// on a node that has both addresses.
	AddressFamilyBoth = "both"
)

// ValidAddressFamily reports whether s is exactly one of the four preference
// values (the empty string is not one: it is the user column's "inherit").
func ValidAddressFamily(s string) bool {
	switch s {
	case AddressFamilyAuto, AddressFamilyV4, AddressFamilyV6, AddressFamilyBoth:
		return true
	}
	return false
}

// NormalizeUserAddressFamily canonicalises a user's stored preference: a valid
// value in lower case, anything else (including "") meaning "inherit". An
// explicit "auto" is kept: it is how a user opts back out of a group's "both".
func NormalizeUserAddressFamily(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if ValidAddressFamily(s) {
		return s
	}
	return ""
}

// NormalizeDefaultAddressFamily canonicalises the settings value: a valid
// value in lower case, anything else "auto".
func NormalizeDefaultAddressFamily(s string) string {
	if v := NormalizeUserAddressFamily(s); v != "" {
		return v
	}
	return AddressFamilyAuto
}

// ResolveAddressFamily is the user > group > global order. scoped is the
// already group-over-global resolved setting.
func ResolveAddressFamily(user, scoped string) string {
	if v := NormalizeUserAddressFamily(user); v != "" {
		return v
	}
	return NormalizeDefaultAddressFamily(scoped)
}

// NormalizeFamilyAddress validates one family address of a node and returns it
// in canonical form. Only an IP literal of the stated family is accepted: a
// hostname resolves to whichever family the client picks, which is what a
// family variant exists to avoid. A zone, an IPv4-mapped IPv6 address and a
// non-public address (private, shared CGNAT, loopback, link-local,
// documentation) are refused, the same test the source guard applies to
// addresses (nodeprotocol.IsPublicSourceAddr). Empty means unset.
func NormalizeFamilyAddress(family, s string) (string, error) {
	text := strings.TrimSpace(s)
	if text == "" {
		return "", nil
	}
	if family != FamilyV4 && family != FamilyV6 {
		return "", fmt.Errorf("%w: unknown address family %q", ErrValidation, family)
	}
	label := "address_v" + family
	addr, err := netip.ParseAddr(text)
	if err != nil {
		return "", fmt.Errorf("%w: %s %q is not an IP address (hostnames are not accepted)", ErrValidation, label, text)
	}
	if addr.Zone() != "" || addr.Is4In6() {
		return "", fmt.Errorf("%w: %s %q must not carry a zone or be an IPv4-mapped address", ErrValidation, label, text)
	}
	if (family == FamilyV4) != addr.Is4() {
		return "", fmt.Errorf("%w: %s %q is not an IPv%s address", ErrValidation, label, text, family)
	}
	if !nodeprotocol.IsPublicSourceAddr(addr) {
		return "", fmt.Errorf("%w: %s %q is not a public address", ErrValidation, label, text)
	}
	return addr.String(), nil
}

// FamilyAddress returns the node's address for a family ("4" / "6"), or "" when
// the node has none (or the family is the original entry).
func (n *Node) FamilyAddress(family string) string {
	switch family {
	case FamilyV4:
		return n.AddressV4
	case FamilyV6:
		return n.AddressV6
	}
	return ""
}

// CurrentFamilyHealth returns the FamilyHealth entries that still describe the
// node's current AddressV4 / AddressV6. The snapshot is rewritten only by the
// next health pass, and never for a disabled node, so after an admin clears or
// changes an address the old entry would otherwise keep showing — to users as
// an IPv6 badge for a variant their subscription no longer carries. Readers
// (admin DTO, user status) go through this; the health worker writes the raw
// field.
func (n *Node) CurrentFamilyHealth() []AddressFamilyHealth {
	var out []AddressFamilyHealth
	for _, fh := range n.FamilyHealth {
		current := ""
		switch fh.Family {
		case "v4":
			current = n.AddressV4
		case "v6":
			current = n.AddressV6
		}
		if current != "" && fh.Address == current {
			out = append(out, fh)
		}
	}
	return out
}
