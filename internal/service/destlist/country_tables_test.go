package destlist

import (
	"context"
	"net/netip"
	"slices"
	"testing"

	"github.com/KazuhaHub/passwall-protocol/protocol"
)

func unpacked(t *testing.T, packed string) []string {
	t.Helper()
	ps, err := protocol.UnpackCountryRanges(packed)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range ps {
		out = append(out, p.String())
	}
	return out
}

func TestCountryExpander_TablesPacksEachCountryOnItsOwn(t *testing.T) {
	path := buildMMDB(t, t.TempDir(), "t.mmdb", map[string]string{
		"1.0.0.0/24": "CN", "1.0.1.0/24": "CN", "2400::/32": "CN", "1.0.2.0/23": "US",
	}, maxmindRecord)
	e := NewCountryExpander(&fixedLocator{path: path})
	ctx := context.Background()
	cidrs, tables, err := e.Tables(ctx, []string{"us", "CN", "ZZ"})
	if err != nil {
		t.Fatal(err)
	}
	// The expansion is the one CIDRs gives, merged across countries.
	if want := []string{"1.0.0.0/22", "2400::/32"}; !slices.Equal(cidrs, want) {
		t.Fatalf("cidrs = %v, want %v", cidrs, want)
	}
	// A country the database does not hold has no entry.
	if len(tables) != 2 {
		t.Fatalf("tables = %v", tables)
	}
	if got, want := unpacked(t, tables["CN"]), []string{"1.0.0.0/23", "2400::/32"}; !slices.Equal(got, want) {
		t.Fatalf("CN = %v, want %v", got, want)
	}
	if got, want := unpacked(t, tables["US"]), []string{"1.0.2.0/23"}; !slices.Equal(got, want) {
		t.Fatalf("US = %v, want %v", got, want)
	}
	// One walk serves the expansion and the tables, and a later set of known
	// countries too.
	if _, err := e.CIDRs(ctx, []string{"CN", "US", "ZZ"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.Tables(ctx, []string{"CN", "US", "ZZ"}); err != nil {
		t.Fatal(err)
	}
	if got := e.Expansions(); got != 1 {
		t.Fatalf("expansions = %d, want 1", got)
	}
}

// A new database drops the tables of the old one.
func TestCountryExpander_TablesFollowTheDatabase(t *testing.T) {
	dir := t.TempDir()
	loc := &fixedLocator{path: buildMMDB(t, dir, "a.mmdb", map[string]string{"1.0.0.0/24": "CN"}, maxmindRecord)}
	e := NewCountryExpander(loc)
	ctx := context.Background()
	if _, _, err := e.Tables(ctx, []string{"CN"}); err != nil {
		t.Fatal(err)
	}
	first := loc.path
	loc.path = buildMMDB(t, dir, "b.mmdb", map[string]string{"9.9.9.0/24": "CN"}, maxmindRecord)
	_, tables, err := e.Tables(ctx, []string{"CN"})
	if err != nil {
		t.Fatal(err)
	}
	if got := unpacked(t, tables["CN"]); !slices.Equal(got, []string{"9.9.9.0/24"}) {
		t.Fatalf("CN = %v", got)
	}
	loc.path = first
	_, tables, err = e.Tables(ctx, []string{"CN"})
	if err != nil {
		t.Fatal(err)
	}
	if got := unpacked(t, tables["CN"]); !slices.Equal(got, []string{"1.0.0.0/24"}) {
		t.Fatalf("CN after going back = %v", got)
	}
}

// DenyOutside rounds a country's IPv6 the loose way: a /56 it only partly has is
// let in, so no address of the set is ever refused.
func TestDenyOutside_NeverRefusesAnAddressOfTheSet(t *testing.T) {
	countries := prefixes(t, "1.0.0.0/24", "2a00:1::/64")
	got := DenyOutside(countries, prefixes(t, "203.0.113.9/32"))
	refused := func(ip string) bool {
		addr := netip.MustParseAddr(ip)
		return slices.ContainsFunc(got, func(p netip.Prefix) bool { return p.Contains(addr) })
	}
	for ip, want := range map[string]bool{
		"1.0.0.1": false, "203.0.113.9": false, "2a00:1::5": false,
		"2a00:1:0:1::5":  false, // the rest of the /56 the country is in
		"2a00:1:0:100::": true, "8.8.8.8": true, "203.0.113.8": true,
	} {
		if refused(ip) != want {
			t.Errorf("refused(%s) = %v, want %v", ip, !want, want)
		}
	}
	if countries[1].Bits() != 64 {
		t.Fatal("the input was changed")
	}
}
