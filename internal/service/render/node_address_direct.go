package render

import (
	"fmt"
	"net"
	"sort"
	"strings"
)

// nodeAddressDirectRules returns one DIRECT rule per distinct address the
// rendered entries dial, sorted so the same node set always yields the same
// text. The address is what emitProxy / emitSingBoxOutbound put in `server`:
// the relay's front when a line names one, the node's family address for a
// family variant, otherwise the listener's own server (the node, or the hidden
// listener of a tunnel line).
//
// A domain is matched exactly (DOMAIN, not DOMAIN-SUFFIX): a node hostname is
// often a subdomain of a site the subscriber still wants routed by the rules.
// An IP never triggers a lookup. The rule line is written into the document
// unquoted, so anything but a parsed IP or a plain hostname (letters, digits,
// '.', '-', '_') is left out rather than risk breaking the subscription.
//
// Entries a later step drops (an unsupported protocol, an unapplied line) may
// still contribute a rule; that only sends an address the user can already see
// in their own subscription DIRECT.
func nodeAddressDirectRules(items []renderItem) []string {
	seen := map[string]bool{}
	rules := []string{}
	for _, it := range items {
		if it.isSeparator || it.node == nil {
			continue
		}
		// A CDN line dials a shared anycast front or a public "optimised"
		// domain; sending that DIRECT would take unrelated sites with it.
		if it.relay != nil && it.relay.CDN() {
			continue
		}
		// The same resolution effectiveEndpoint makes (dialAddress), so the rule
		// names what the entry's `server` says: for a family variant that is its
		// IP literal, and a node published in both families gets one rule each.
		host := ""
		if listener := it.listener(); listener != nil {
			host = dialAddress(it.relay, it.family, listener)
		}
		rule := directAddressRule(host)
		if rule == "" || seen[rule] {
			continue
		}
		seen[rule] = true
		rules = append(rules, rule)
	}
	sort.Strings(rules)
	return rules
}

// directAddressRule is the DIRECT rule for one dialed address, or "" when the
// address is empty or cannot be written into a rule line.
func directAddressRule(address string) string {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(address)), ".")
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if host == "" {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			return fmt.Sprintf("- IP-CIDR,%s/32,DIRECT,no-resolve", ip4.String())
		}
		return fmt.Sprintf("- IP-CIDR6,%s/128,DIRECT,no-resolve", ip.String())
	}
	for _, c := range host {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_') {
			return ""
		}
	}
	return "- DOMAIN," + host + ",DIRECT"
}
