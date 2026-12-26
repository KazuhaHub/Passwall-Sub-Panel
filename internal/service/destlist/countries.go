package destlist

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/oschwald/maxminddb-golang"

	"github.com/KazuhaHub/passwall-protocol/protocol"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// ErrGeoIPUnavailable means a country cannot be expanded because there is no
// usable GeoIP database. A rule that needs the expansion is SKIPPED and the
// status says so; it is never treated as compiled, because an unexpanded
// "deny CN" that looks active is the silent fail-open this exists to prevent.
// It classifies as ErrUnavailable (HTTP 503).
var ErrGeoIPUnavailable = fmt.Errorf("%w: geoip database unavailable", domain.ErrUnavailable)

// MMDBLocator names the GeoIP database in use. The geo service implements it,
// so a country is expanded from the very file the risk center places addresses
// with — one database, never two that could disagree.
type MMDBLocator interface {
	// ActiveMMDBPath is the absolute path of the active .mmdb, "" when there
	// is none.
	ActiveMMDBPath(ctx context.Context) string
}

// maxCachedExpansions bounds the cache: one entry per distinct country set in
// use, and the sets in use are the handful of source rules an admin has made.
const maxCachedExpansions = 32

// CountryExpander turns ISO country codes into the merged, canonical address
// ranges a GeoIP database maps to them, caching the result by the database's
// digest and the country set. Safe for concurrent use; expansions are
// serialised (one walk of a database at a time is plenty).
type CountryExpander struct {
	locator MMDBLocator

	mu        sync.Mutex
	hash      fileHash
	cache     map[string][]string
	order     []string
	expansion int
	// tables holds each country of the database whose digest is tablesSum in
	// the wire's packed form (DestinationPolicy.Countries): "" for a country
	// the database does not hold, unpackable for one the form cannot carry.
	// The walk that expands a set fills it, so the two forms of a country never
	// cost two walks. It holds packed strings, not prefixes, and no more
	// entries than there are countries.
	tables    map[string]string
	tablesSum string
}

// unpackable marks a country whose ranges PackCountryRanges refused. It is not
// base64, so it cannot be a packed table.
const unpackable = "!"

type fileHash struct {
	path string
	size int64
	mod  time.Time
	sum  string
}

// NewCountryExpander returns an expander reading the database loc names. A nil
// locator is "no database".
func NewCountryExpander(loc MMDBLocator) *CountryExpander {
	return &CountryExpander{locator: loc, cache: map[string][]string{}}
}

// Expansions is how many full walks of a database this expander has made, for
// tests of the cache.
func (e *CountryExpander) Expansions() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.expansion
}

func (e *CountryExpander) path(ctx context.Context) (string, error) {
	if e == nil || e.locator == nil {
		return "", ErrGeoIPUnavailable
	}
	p := e.locator.ActiveMMDBPath(ctx)
	if p == "" {
		return "", ErrGeoIPUnavailable
	}
	return p, nil
}

// digestLocked hashes the active database, remembering the answer for as long
// as the file's path, size and modification time do not change: hashing tens
// of megabytes at every compile would be wasted work, and a file that changed
// in any of those three has to be re-read anyway.
func (e *CountryExpander) digestLocked(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return "", fmt.Errorf("%w: %v", ErrGeoIPUnavailable, err)
	}
	if e.hash.path == path && e.hash.size == fi.Size() && e.hash.mod.Equal(fi.ModTime()) && e.hash.sum != "" {
		return e.hash.sum, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrGeoIPUnavailable, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("%w: %v", ErrGeoIPUnavailable, err)
	}
	e.hash = fileHash{path: path, size: fi.Size(), mod: fi.ModTime(), sum: hex.EncodeToString(h.Sum(nil))}
	return e.hash.sum, nil
}

// ActivePath is the path of the database in use, "" when there is none. A
// caller that must tell "no database" from "a database that cannot be read"
// asks here first.
func (e *CountryExpander) ActivePath(ctx context.Context) string {
	if e == nil || e.locator == nil {
		return ""
	}
	return e.locator.ActiveMMDBPath(ctx)
}

// DatabaseSHA256 is the digest of the active database: the half of the cache
// key that says "this data", and what a change detector compares to learn that
// a database update changed what a country means.
func (e *CountryExpander) DatabaseSHA256(ctx context.Context) (string, error) {
	path, err := e.path(ctx)
	if err != nil {
		return "", err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.digestLocked(path)
}

// CIDRs returns the canonical ranges of every given country, merged together
// and sorted bytewise (the order the wire policy validates). Codes are
// case-insensitive and repeats ignored; a code that is not two letters is a
// validation error; a country the database does not hold contributes nothing.
// With no database the error is ErrGeoIPUnavailable. The slice is the
// caller's own.
func (e *CountryExpander) CIDRs(ctx context.Context, countries []string) ([]string, error) {
	cidrs, _, err := e.Tables(ctx, countries)
	return cidrs, err
}

// Tables is CIDRs plus each country on its own in the wire's packed form
// (protocol.PackCountryRanges), both read from one version of the database. A
// country the database does not hold has no entry. tables is nil, with the
// expansion intact, when a country cannot be packed: the caller then has only
// the expanded form to send. Both results are the caller's own.
func (e *CountryExpander) Tables(ctx context.Context, countries []string) (cidrs []string, tables map[string]string, err error) {
	set, ok := domain.NormalizeDestCountries(countries)
	if !ok {
		return nil, nil, fmt.Errorf("%w: countries must be ISO 3166-1 alpha-2 codes", domain.ErrValidation)
	}
	if len(set) == 0 {
		return nil, nil, nil
	}
	path, err := e.path(ctx)
	if err != nil {
		return nil, nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	sum, err := e.digestLocked(path)
	if err != nil {
		return nil, nil, err
	}
	if e.tablesSum != sum {
		e.tables, e.tablesSum = map[string]string{}, sum
	}
	key := sum + "|" + strings.Join(set, ",")
	out, hit := e.cache[key]
	if !hit || slices.ContainsFunc(set, func(c string) bool { _, ok := e.tables[c]; return !ok }) {
		var each map[string][]netip.Prefix
		if out, each, err = expandCountries(path, set); err != nil {
			return nil, nil, err
		}
		e.expansion++
		for _, code := range set {
			e.tables[code] = packCountry(each[code])
		}
		if !hit {
			if len(e.order) >= maxCachedExpansions {
				delete(e.cache, e.order[0])
				e.order = e.order[1:]
			}
			e.order = append(e.order, key)
		}
		e.cache[key] = out
	}
	tables = make(map[string]string, len(set))
	for _, code := range set {
		switch packed := e.tables[code]; packed {
		case "":
		case unpackable:
			return slices.Clone(out), nil, nil
		default:
			tables[code] = packed
		}
	}
	return slices.Clone(out), tables, nil
}

// packCountry is one country's entry of CountryExpander.tables. IPv4-mapped
// prefixes are left out, as ComplementPrefixes leaves them out: they name IPv4
// hosts and the wire refuses them.
func packCountry(prefixes []netip.Prefix) string {
	prefixes = slices.DeleteFunc(prefixes, func(p netip.Prefix) bool { return p.Addr().Is4In6() })
	if len(prefixes) == 0 {
		return ""
	}
	packed, err := protocol.PackCountryRanges(prefixes)
	if err != nil {
		return unpackable
	}
	return packed
}

// expandCountries walks every network of the database at path and collects
// those whose country is in set.
//
// The record is read as MaxMind's schema first (country.iso_code), which is
// what GeoLite2, DB-IP and the like use; the first record that does not fit
// (ipinfo Lite keeps the NAME in country and the code in country_code) restarts
// the walk with the flat reader. SkipAliasedNetworks, or an IPv6 database would
// yield its IPv4 subtree several times over.
func expandCountries(path string, set []string) ([]string, map[string][]netip.Prefix, error) {
	r, err := maxminddb.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrGeoIPUnavailable, err)
	}
	defer r.Close()
	want := make(map[string]bool, len(set))
	for _, c := range set {
		want[c] = true
	}
	for _, flat := range []bool{false, true} {
		each, retry, err := walkNetworks(r, want, flat)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %v", ErrGeoIPUnavailable, err)
		}
		if retry {
			continue
		}
		var picked []netip.Prefix
		for _, ps := range each {
			picked = append(picked, ps...)
		}
		merged := MergePrefixes(picked)
		out := make([]string, 0, len(merged))
		for _, p := range merged {
			out = append(out, p.String())
		}
		slices.Sort(out)
		return out, each, nil
	}
	return nil, nil, fmt.Errorf("%w: the database has no country records this panel can read", ErrGeoIPUnavailable)
}

type maxmindCountry struct {
	Country struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
	CountryCode string `maxminddb:"country_code"`
}

type flatCountry struct {
	CountryCode string `maxminddb:"country_code"`
}

// walkNetworks collects the wanted countries' networks, by country code.
func walkNetworks(r *maxminddb.Reader, want map[string]bool, flat bool) (picked map[string][]netip.Prefix, retry bool, err error) {
	picked = map[string][]netip.Prefix{}
	nets := r.Networks(maxminddb.SkipAliasedNetworks)
	first := true
	for nets.Next() {
		var code string
		var ipnet interface {
			String() string
		}
		if flat {
			var rec flatCountry
			n, derr := nets.Network(&rec)
			if derr != nil {
				return nil, false, derr
			}
			code, ipnet = rec.CountryCode, n
		} else {
			var rec maxmindCountry
			n, derr := nets.Network(&rec)
			if derr != nil {
				if first {
					return nil, true, nil
				}
				return nil, false, derr
			}
			code = rec.Country.ISOCode
			if code == "" {
				code = rec.CountryCode
			}
			ipnet = n
		}
		first = false
		code = strings.ToUpper(code)
		if !want[code] {
			continue
		}
		p, perr := netip.ParsePrefix(ipnet.String())
		if perr != nil {
			continue
		}
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		picked[code] = append(picked[code], p)
	}
	if err := nets.Err(); err != nil {
		return nil, false, err
	}
	return picked, false, nil
}

// MergePrefixes returns the smallest canonical set covering exactly the same
// addresses as in: masked, sorted by address, overlaps and contained prefixes
// removed, and every pair of sibling prefixes (the two halves of one larger
// prefix) joined, repeatedly. Sorted by address (IPv4 before IPv6); callers
// that need the wire's bytewise order sort the strings.
func MergePrefixes(in []netip.Prefix) []netip.Prefix {
	if len(in) == 0 {
		return nil
	}
	ps := make([]netip.Prefix, 0, len(in))
	for _, p := range in {
		ps = append(ps, p.Masked())
	}
	slices.SortFunc(ps, func(a, b netip.Prefix) int {
		if c := a.Addr().Compare(b.Addr()); c != 0 {
			return c
		}
		return a.Bits() - b.Bits() // the larger prefix first
	})
	var out []netip.Prefix
	for _, p := range ps {
		if n := len(out); n > 0 && out[n-1].Bits() <= p.Bits() && out[n-1].Contains(p.Addr()) {
			continue
		}
		out = append(out, p)
		// Siblings are adjacent in address order, so joining only ever has to
		// look at the top of the stack; a join can make the new top a sibling
		// of the one beneath it, hence the loop.
		for n := len(out); n >= 2; n = len(out) {
			a, b := out[n-2], out[n-1]
			if !siblings(a, b) {
				break
			}
			out = append(out[:n-2], netip.PrefixFrom(a.Addr(), a.Bits()-1))
		}
	}
	return out
}

// siblings reports whether a and b are the two halves of one prefix: the same
// length, a the lower half (aligned to the parent), b starting right after a.
func siblings(a, b netip.Prefix) bool {
	if a.Bits() != b.Bits() || a.Bits() == 0 || a.Addr().BitLen() != b.Addr().BitLen() {
		return false
	}
	parent := netip.PrefixFrom(a.Addr(), a.Bits()-1)
	if parent.Masked().Addr() != a.Addr() {
		return false
	}
	return lastAddr(a).Next() == b.Addr()
}

// lastAddr is the highest address of p.
func lastAddr(p netip.Prefix) netip.Addr {
	b := p.Addr().AsSlice()
	for i := p.Bits(); i < len(b)*8; i++ {
		b[i/8] |= 1 << (7 - i%8)
	}
	a, _ := netip.AddrFromSlice(b)
	return a
}

// ComplementPrefixes returns the smallest canonical set covering exactly the
// IPv4 and IPv6 addresses that in does not, sorted by address. IPv4-mapped
// prefixes are left out: they name IPv4 hosts, which the IPv4 half already
// decides, and the wire refuses them.
func ComplementPrefixes(in []netip.Prefix) []netip.Prefix {
	merged := MergePrefixes(in)
	v6 := slices.IndexFunc(merged, func(p netip.Prefix) bool { return p.Addr().Is6() })
	if v6 < 0 {
		v6 = len(merged)
	}
	out := appendComplement(nil, netip.PrefixFrom(netip.IPv4Unspecified(), 0), merged[:v6])
	out = appendComplement(out, netip.PrefixFrom(netip.IPv6Unspecified(), 0), merged[v6:])
	return slices.DeleteFunc(out, func(p netip.Prefix) bool { return p.Addr().Is4In6() })
}

// appendComplement appends the part of root that holes leaves. holes are merged,
// sorted and all inside root.
func appendComplement(out []netip.Prefix, root netip.Prefix, holes []netip.Prefix) []netip.Prefix {
	if len(holes) == 0 {
		return append(out, root)
	}
	if holes[0].Bits() == root.Bits() {
		return out
	}
	low := netip.PrefixFrom(root.Addr(), root.Bits()+1)
	high := netip.PrefixFrom(lastAddr(low).Next(), root.Bits()+1)
	split, _ := slices.BinarySearchFunc(holes, high.Addr(), func(p netip.Prefix, at netip.Addr) int { return p.Addr().Compare(at) })
	out = appendComplement(out, low, holes[:split])
	return appendComplement(out, high, holes[split:])
}

// countryV6Bits is the finest IPv6 prefix a country is judged at when only it is
// allowed: a /56, the smallest network a provider commonly gives one customer. A
// GeoIP database places single /64s, each of which costs dozens of ranges in the
// complement: that of CN is 64,762 ranges exactly and 40,420 at /56, against the
// wire's limit of 60,000.
const countryV6Bits = 56

// DenyAllBut returns the ranges to refuse so that only the addresses of the given
// country ranges and cidrs get in, sorted by address. cidrs and the countries'
// IPv4 are exact. A country's IPv6 is judged a /56 at a time, and one that is not
// wholly the countries' is refused, so the rounding never lets anyone in.
func DenyAllBut(countries, cidrs []netip.Prefix) []netip.Prefix {
	denied := ComplementPrefixes(countries)
	for i, p := range denied {
		if p.Addr().Is6() && p.Bits() > countryV6Bits {
			denied[i] = netip.PrefixFrom(p.Addr(), countryV6Bits)
		}
	}
	if len(cidrs) == 0 {
		return MergePrefixes(denied)
	}
	return ComplementPrefixes(append(ComplementPrefixes(denied), cidrs...))
}

// DenyOutside returns the ranges outside the given country ranges and cidrs,
// rounding the loose way: a country's IPv6 is widened to its /56s, so a /56 it
// has any part of is let in whole and no address of the set is ever refused.
// DenyAllBut rounds the other way. This one is for loosening a rule that
// refused exactly, where refusing one address of the set would block what the
// new definitions allow.
func DenyOutside(countries, cidrs []netip.Prefix) []netip.Prefix {
	allowed := make([]netip.Prefix, 0, len(countries)+len(cidrs))
	for _, p := range countries {
		if p.Addr().Is6() && p.Bits() > countryV6Bits {
			p = netip.PrefixFrom(p.Addr(), countryV6Bits).Masked()
		}
		allowed = append(allowed, p)
	}
	return ComplementPrefixes(append(allowed, cidrs...))
}

// IntersectPrefixes returns the smallest canonical set covering exactly the
// addresses that are in both a and b, sorted by address.
func IntersectPrefixes(a, b []netip.Prefix) []netip.Prefix {
	a, b = MergePrefixes(a), MergePrefixes(b)
	var out []netip.Prefix
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch {
		case a[i].Overlaps(b[j]) && a[i].Bits() >= b[j].Bits():
			out = append(out, a[i])
			i++
		case a[i].Overlaps(b[j]):
			out = append(out, b[j])
			j++
		case a[i].Addr().Less(b[j].Addr()):
			i++
		default:
			j++
		}
	}
	return MergePrefixes(out)
}
