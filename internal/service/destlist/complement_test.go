package destlist

import (
	"fmt"
	"net/netip"
	"slices"
	"testing"
)

func complementStrings(t *testing.T, in ...string) []string {
	t.Helper()
	var out []string
	for _, p := range ComplementPrefixes(prefixes(t, in...)) {
		out = append(out, p.String())
	}
	return out
}

func TestComplementPrefixes(t *testing.T) {
	for _, c := range []struct {
		name string
		in   []string
		want []string
	}{
		{"nothing leaves both families whole", nil, []string{"0.0.0.0/0", "::/0"}},
		{"an IPv4 set leaves IPv6 whole", []string{"0.0.0.0/1"}, []string{"128.0.0.0/1", "::/0"}},
		{"an IPv6 set leaves IPv4 whole", []string{"8000::/1"}, []string{"0.0.0.0/0", "::/1"}},
		{"everything leaves nothing", []string{"0.0.0.0/0", "::/0"}, nil},
		{"halves of everything leave nothing", []string{"0.0.0.0/1", "128.0.0.0/1", "::/0"}, nil},
		{"a prefix leaves its siblings up to the root", []string{"64.0.0.0/3", "::/0"}, []string{"0.0.0.0/2", "96.0.0.0/3", "128.0.0.0/1"}},
		{"unmerged, overlapping and unmasked input", []string{"64.0.0.9/3", "65.0.0.0/8", "64.0.0.0/4", "::/0"}, []string{"0.0.0.0/2", "96.0.0.0/3", "128.0.0.0/1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := complementStrings(t, c.in...); !slices.Equal(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

// The two sets share no address and together are every address, down to a
// single host.
func TestComplementPrefixes_IsExact(t *testing.T) {
	in := prefixes(t, "1.0.1.0/24", "1.0.2.0/23", "203.0.113.9/32", "0.0.0.0/32", "255.255.255.255/32", "2400::/20", "2001:db8::1/128", "::1/128")
	out := ComplementPrefixes(in)
	for _, a := range in {
		for _, b := range out {
			if a.Overlaps(b) {
				t.Fatalf("%v is in the complement as %v", a, b)
			}
		}
	}
	all := MergePrefixes(append(slices.Clone(in), out...))
	if len(all) != 2 || all[0] != netip.MustParsePrefix("0.0.0.0/0") || all[1] != netip.MustParsePrefix("::/0") {
		t.Fatalf("the set and its complement do not cover everything: %v", all)
	}
	if got := MergePrefixes(out); !slices.Equal(got, out) {
		t.Fatal("the complement is not already minimal")
	}
}

// The wire refuses an IPv4-mapped prefix (the core matches a mapped address as
// IPv4, so it would never hit): the complement never contains one.
func TestComplementPrefixes_NeverYieldsAnIPv4MappedPrefix(t *testing.T) {
	for _, p := range ComplementPrefixes(prefixes(t, "::fffe:0:0/96")) {
		if p.Addr().Is4In6() {
			t.Fatalf("the complement holds %v", p)
		}
	}
}

func TestIntersectPrefixes(t *testing.T) {
	for _, c := range []struct {
		name string
		a, b []string
		want []string
	}{
		{"disjoint", []string{"1.0.0.0/24"}, []string{"2.0.0.0/24"}, nil},
		{"the narrower of two nested", []string{"1.0.0.0/8", "2400::/32"}, []string{"1.2.0.0/16", "1.3.0.0/16", "2400::/16"}, []string{"1.2.0.0/15", "2400::/32"}},
		{"identical", []string{"1.0.0.0/24", "9.0.0.0/8"}, []string{"9.0.0.0/8", "1.0.0.0/24"}, []string{"1.0.0.0/24", "9.0.0.0/8"}},
		{"families do not mix", []string{"0.0.0.0/0"}, []string{"::/0"}, nil},
		{"with nothing", []string{"1.0.0.0/24"}, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, got := range [][]netip.Prefix{
				IntersectPrefixes(prefixes(t, c.a...), prefixes(t, c.b...)),
				IntersectPrefixes(prefixes(t, c.b...), prefixes(t, c.a...)),
			} {
				if !slices.Equal(got, prefixes(t, c.want...)) {
					t.Fatalf("got %v, want %v", got, c.want)
				}
			}
		})
	}
}

// What an allow-only rule refuses. A GeoIP database cuts IPv6 into single /64s,
// which would take the complement of a large country past the wire's limit, so a
// country's IPv6 is judged a /56 at a time, and one that is only partly the
// country's is refused: it never lets in an address from elsewhere. IPv4, and the
// ranges the admin wrote, are exact.
func TestDenyAllBut(t *testing.T) {
	denied := DenyAllBut(
		prefixes(t, "1.0.0.0/25", "2400::/33", "2400:0:8000::/49", "2a00::/64", "2a00:0:0:200::/56"),
		prefixes(t, "203.0.113.9/32", "2a02::7/128"),
	)
	refused := func(ip string) bool {
		return slices.ContainsFunc(denied, func(p netip.Prefix) bool { return p.Contains(netip.MustParseAddr(ip)) })
	}
	for ip, want := range map[string]bool{
		"1.0.0.127": false, "1.0.0.128": true,
		"2400::1": false, "2400:0:8000:1::1": false, "2400:0:8000:8000::1": true,
		"2a00::1":         true, // a lone /64 of the country in somebody else's /56
		"2a00:0:0:1::1":   true,
		"2a00:0:0:200::1": false, // a whole /56
		"203.0.113.9":     false,
		"203.0.113.8":     true,
		"2a02::7":         false,
		"2a02::8":         true,
		"10.0.0.1":        true,
	} {
		if refused(ip) != want {
			t.Errorf("%s refused = %v, want %v", ip, !want, want)
		}
	}
	if got := MergePrefixes(denied); !slices.Equal(got, denied) {
		t.Fatal("the ranges are not minimal")
	}
}

// Thousands of lone /64s cost nothing: this is the shape that put the complement
// of CN over the wire's limit.
func TestDenyAllBut_ScatteredSubnetsDoNotMultiplyTheRanges(t *testing.T) {
	country := prefixes(t, "1.0.0.0/8", "2400::/12")
	for i := range 8000 {
		country = append(country, netip.MustParsePrefix(fmt.Sprintf("2a00:%x::/64", i)))
	}
	exact, got := len(ComplementPrefixes(country)), len(DenyAllBut(country, nil))
	if exact < 60000 {
		t.Fatalf("setup: the exact complement is only %d ranges", exact)
	}
	if got > 100 {
		t.Fatalf("%d ranges", got)
	}
}
