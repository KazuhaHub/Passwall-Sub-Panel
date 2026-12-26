package route

import (
	"net/netip"
	"testing"

	"github.com/KazuhaHub/passwall-protocol/protocol"
)

// A rule that names countries, or negates its source, reaches the core as one
// reference to a set written once (the node's PlanSourceSets): every copy
// carries one entry, however large the set, and the set's ranges count once.
func TestAnalyseCountsASourceSetOnce(t *testing.T) {
	var ranges []netip.Prefix
	for i := 0; i < 1000; i++ {
		ranges = append(ranges, netip.PrefixFrom(netip.AddrFrom4([4]byte{10, byte(i >> 7), byte(i << 1), 0}), 24))
	}
	packed, err := protocol.PackCountryRanges(ranges)
	if err != nil {
		t.Fatal(err)
	}
	inline := &protocol.DestinationPolicy{Rules: []protocol.DestinationRule{
		{ID: "s1", Action: protocol.RuleBlock, SourceCIDRs: []string{"198.51.100.0/24"}},
	}}
	named := &protocol.DestinationPolicy{
		Countries: []protocol.CountryRanges{{Code: "CN", Ranges: packed}},
		Rules: []protocol.DestinationRule{
			{ID: "s1", Action: protocol.RuleBlock, SourceCountries: []string{"CN"}, SourceNot: true},
		},
	}
	groups := oneGroup(protocol.RouteRule{ID: "r1", Domains: []string{"domain:a.com"}, Exit: "lnk_1"})
	for _, engine := range []string{"xray", "sing-box"} {
		t.Run(engine, func(t *testing.T) {
			of := func(p *protocol.DestinationPolicy) Analysis {
				return analyse(analysisInput{Policy: p, Engine: engine, Present: presentOf("lst_1"), Groups: groups})
			}
			// One plain range is one entry a copy, and so is a reference.
			one, set := of(inline), of(named)
			if got := set.Entries - one.Entries; got != len(ranges) {
				t.Fatalf("the set adds %d entries over a single range, want %d", got, len(ranges))
			}
			if set.ServerBytes < one.ServerBytes+int64(len(packed))/2 {
				t.Fatalf("the table is not in the server's size: %d against %d", set.ServerBytes, one.ServerBytes)
			}
		})
	}
}

// The ranges a named rule carries beside its countries are part of its set.
func TestSourceSetsCountTheExtraRanges(t *testing.T) {
	packed, err := protocol.PackCountryRanges([]netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")})
	if err != nil {
		t.Fatal(err)
	}
	policy := &protocol.DestinationPolicy{
		Countries: []protocol.CountryRanges{{Code: "CN", Ranges: packed}},
		Rules: []protocol.DestinationRule{
			{ID: "s1", Action: protocol.RuleBlock, SourceCountries: []string{"CN"}, SourceExtraCIDRs: []string{"192.0.2.0/24"}},
			{ID: "s2", Action: protocol.RuleBlock, SourceExtraCIDRs: []string{"192.0.2.0/24", "198.51.100.0/24"}, SourceNot: true},
		},
	}
	planned, _ := planRules(analysisInput{Policy: policy, Present: presentOf("lst_1")})
	if got := sourceSets(policy, planned); got != 4 {
		t.Fatalf("sets hold %d ranges, want 2 + 2", got)
	}
	for _, p := range planned {
		if p.sources != 1 {
			t.Errorf("%s carries %d source entries", p.rule.ID, p.sources)
		}
	}
}
