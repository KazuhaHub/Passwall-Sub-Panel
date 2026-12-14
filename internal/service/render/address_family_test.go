package render

import (
	"context"
	"encoding/base64"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

// ADR 0045. The fixture is the reference node "A" (host node.example.com) with
// one relay line "B", every line referenced from the proxy group so nothing is
// pruned from the document.
const (
	famV4 = "8.8.8.8"
	famV6 = "2001:4860:4860::8888"
)

func familyFixture(t *testing.T, pref string, v4, v6 string) (*Service, *domain.Node, *domain.User) {
	t.Helper()
	s, n, u, rule := referenceRenderFixture(t)
	n.AddressV4, n.AddressV6 = v4, v6
	u.SubAddressFamily = pref
	rule.ProxyGroupMembers["国外媒体"] = []domain.ProxyGroupMember{{Kind: "node", NodeID: n.ID}}
	return s, n, u
}

func familyRender(t *testing.T, s *Service, u *domain.User, ct domain.ClientType) []map[string]any {
	t.Helper()
	out, err := s.RenderForUser(context.Background(), u, ct)
	if err != nil {
		t.Fatal(err)
	}
	return subscriptionProxyMaps(t, out, ct)
}

func familyBody(t *testing.T, s *Service, u *domain.User, ct domain.ClientType) string {
	t.Helper()
	out, err := s.RenderForUser(context.Background(), u, ct)
	if err != nil {
		t.Fatal(err)
	}
	return string(out.Body)
}

func nameKey(ct domain.ClientType) string {
	if ct == domain.ClientSingBox {
		return "tag"
	}
	return "name"
}

var familyFormats = []domain.ClientType{domain.ClientMihomo, domain.ClientSingBox, domain.ClientURIList}

// Invariant 3: with both family fields empty, every preference renders the
// subscription byte for byte as it was before the feature.
func TestFamilyRegression_EmptyFieldsChangeNothing(t *testing.T) {
	for _, ct := range familyFormats {
		t.Run(string(ct), func(t *testing.T) {
			s, _, u := familyFixture(t, "", "", "")
			want := familyBody(t, s, u, ct)
			for _, pref := range []string{"auto", "v4", "v6", "both"} {
				u.SubAddressFamily = pref
				if got := familyBody(t, s, u, ct); got != want {
					t.Fatalf("pref %q changed the document with no family addresses:\n--- want\n%s\n--- got\n%s", pref, want, got)
				}
			}
			// The default preference does not change a node that has addresses
			// either: the feature is opt-in.
			s2, _, u2 := familyFixture(t, "auto", famV4, famV6)
			if got := familyBody(t, s2, u2, ct); got != want {
				t.Fatalf("auto with addresses must equal the old output")
			}
		})
	}
}

// Both: two adjacent entries, v4 then v6, distinct names, the direct line's
// credential, dialing each family's literal.
func TestFamilyBoth_TwoAdjacentEntriesShareTheDirectCredential(t *testing.T) {
	for _, ct := range []domain.ClientType{domain.ClientMihomo, domain.ClientSingBox} {
		t.Run(string(ct), func(t *testing.T) {
			s, _, u := familyFixture(t, "", "", "")
			baseline := familyRender(t, s, u, ct)
			s, _, u = familyFixture(t, "both", famV4, famV6)
			got := familyRender(t, s, u, ct)
			k := nameKey(ct)
			if len(got) != len(baseline)+1 {
				t.Fatalf("both adds exactly one entry: %d -> %d", len(baseline), len(got))
			}
			var v4, v6 map[string]any
			idx4, idx6 := -1, -1
			for i, p := range got {
				switch p[k] {
				case "A IPv4":
					v4, idx4 = p, i
				case "A IPv6":
					v6, idx6 = p, i
				}
			}
			if v4 == nil || v6 == nil || idx6 != idx4+1 {
				t.Fatalf("want adjacent \"A IPv4\" then \"A IPv6\": %v", got)
			}
			if v4["server"] != famV4 || v6["server"] != famV6 {
				t.Fatalf("servers: %v / %v", v4["server"], v6["server"])
			}
			var direct map[string]any
			for _, p := range baseline {
				if p[k] == "A" {
					direct = p
				}
			}
			if direct == nil || v4["uuid"] == nil || v4["uuid"] != v6["uuid"] || v4["uuid"] != direct["uuid"] {
				t.Fatalf("both variants must carry the direct line's credential: %v / %v / %v", direct, v4["uuid"], v6["uuid"])
			}
			// The relay line is untouched.
			for _, p := range got {
				if p[k] == "A B" && p["server"] != "relay.example" {
					t.Fatalf("relay entry changed: %v", p)
				}
			}
		})
	}
}

func TestFamilyBoth_URIListCarriesBothFamilies(t *testing.T) {
	s, _, u := familyFixture(t, "both", famV4, famV6)
	out, err := s.RenderForUser(context.Background(), u, domain.ClientURIList)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.StdEncoding.DecodeString(string(out.Body))
	text := string(raw)
	for _, want := range []string{"@" + famV4 + ":", "@[" + famV6 + "]:", "#A%20IPv4", "#A%20IPv6"} {
		if !strings.Contains(text, want) {
			t.Fatalf("uri list lacks %q:\n%s", want, text)
		}
	}
}

// A single-family preference replaces the dialed address and keeps the name:
// switching preference never renames the user's nodes.
func TestFamilySingle_KeepsNameAndDialsTheFamily(t *testing.T) {
	for _, tc := range []struct{ pref, want string }{{"v4", famV4}, {"v6", famV6}} {
		for _, ct := range []domain.ClientType{domain.ClientMihomo, domain.ClientSingBox} {
			s, _, u := familyFixture(t, tc.pref, famV4, famV6)
			var found map[string]any
			n := 0
			for _, p := range familyRender(t, s, u, ct) {
				if p[nameKey(ct)] == "A" {
					found = p
				}
				n++
			}
			if found == nil || found["server"] != tc.want {
				t.Fatalf("%s/%s: %v", tc.pref, ct, found)
			}
			s0, _, u0 := familyFixture(t, "", "", "")
			if n != len(familyRender(t, s0, u0, ct)) {
				t.Fatalf("%s/%s: a single-family preference must not change the number of entries", tc.pref, ct)
			}
		}
	}
}

// Invariant 2: a preference never removes a node; a missing family falls back
// to the original entry, and `both` needs both addresses.
func TestFamilyFallsBackToTheOriginalEntry(t *testing.T) {
	for _, tc := range []struct{ pref, v4, v6 string }{
		{"v6", famV4, ""},
		{"v4", "", famV6},
		{"both", famV4, ""},
		{"both", "", famV6},
		{"v6", "", ""},
	} {
		s, _, u := familyFixture(t, tc.pref, tc.v4, tc.v6)
		var direct map[string]any
		for _, p := range familyRender(t, s, u, domain.ClientMihomo) {
			if p["name"] == "A" {
				direct = p
			}
		}
		if direct == nil || direct["server"] != "node.example.com" {
			t.Fatalf("%+v: the original entry must stay: %v", tc, direct)
		}
	}
}

// Hidden direct stays hidden whatever the preference.
func TestFamilyHiddenDirectStaysHidden(t *testing.T) {
	s, n, u := familyFixture(t, "both", famV4, famV6)
	n.HideDirect = true
	for _, p := range familyRender(t, s, u, domain.ClientMihomo) {
		if strings.HasPrefix(p["name"].(string), "A IPv") || p["name"] == "A" {
			t.Fatalf("hidden direct line came back: %v", p)
		}
	}
}

// expandAddressFamilies on bare items: names, family markers, and the node's
// shared pointer; separators and relay items pass through.
func TestExpandAddressFamilies(t *testing.T) {
	n := &domain.Node{ID: 1, DisplayName: "N", ServerAddress: "n.example.com", AddressV4: famV4, AddressV6: famV6,
		Relays: []domain.RelayLine{{ID: "r", Name: "R", Address: "r.example", Enabled: true}}}
	items := expandRelays([]renderItem{{isSeparator: true, name: "--"}, {name: "N", node: n}})
	got := expandAddressFamilies(items, domain.AddressFamilyBoth)
	var names, fam []string
	for _, it := range got {
		names = append(names, it.name)
		fam = append(fam, it.family)
		if it.family != "" && it.lineID() != domain.DirectLineID {
			t.Fatalf("invariant 1: a family variant is the direct line, got %q", it.lineID())
		}
	}
	if !reflect.DeepEqual(names, []string{"--", "N IPv4", "N IPv6", "N R"}) || !reflect.DeepEqual(fam, []string{"", "4", "6", ""}) {
		t.Fatalf("names %q families %q", names, fam)
	}
	if got := expandAddressFamilies(items, domain.AddressFamilyAuto); !reflect.DeepEqual(got, items) {
		t.Fatal("auto must return the items untouched")
	}
	if got := expandAddressFamilies(items, ""); !reflect.DeepEqual(got, items) {
		t.Fatal("an empty preference must return the items untouched")
	}
}

// Invariant 4: the hostname the original entry implicitly used as SNI and
// transport Host is written out explicitly when the variant dials a literal.
func TestFamilyVariantKeepsImplicitSNIAndHost(t *testing.T) {
	const host = "node.example.com"
	n := &domain.Node{ID: 1, DisplayName: "L", ServerAddress: host, AddressV4: famV4, AddressV6: famV6}
	u := &domain.User{UUID: "uuid-1"}
	for _, proto := range []string{"vless", "vmess", "trojan"} {
		for _, tc := range []struct{ name, stream string }{
			{"ws", `{"network":"ws","security":"tls","tlsSettings":{"alpn":["http/1.1"]},"wsSettings":{"path":"/ws"}}`},
			{"grpc", `{"network":"grpc","security":"tls","tlsSettings":{},"grpcSettings":{"serviceName":"svc"}}`},
			{"httpupgrade", `{"network":"httpupgrade","security":"tls","tlsSettings":{},"httpupgradeSettings":{"path":"/hu"}}`},
			{"tcp", `{"network":"tcp","security":"tls","tlsSettings":{}}`},
		} {
			inb := cdnInbound(proto, tc.stream)
			orig, _ := emitProxy("x", n, u, inb, "", "", nil, "", false)
			v6, err := emitProxy("x", n, u, inb, "", "", nil, domain.FamilyV6, false)
			if err != nil || v6 == nil || orig == nil {
				t.Fatalf("%s/%s: %v %v %v", proto, tc.name, orig, v6, err)
			}
			if v6["server"] != famV6 {
				t.Fatalf("%s/%s: server %v", proto, tc.name, v6["server"])
			}
			if firstString(orig["servername"], orig["sni"]) != "" {
				t.Fatalf("%s/%s: the original entry must stay implicit: %v", proto, tc.name, orig)
			}
			if sni := firstString(v6["servername"], v6["sni"]); sni != host {
				t.Fatalf("%s/%s: variant SNI = %q, want %q (%v)", proto, tc.name, sni, host, v6)
			}
			if tc.name == "ws" || tc.name == "httpupgrade" {
				opts, _ := v6["ws-opts"].(map[string]any)
				hdr := mapStrings(opts["headers"])
				if hdr["Host"] != host {
					t.Fatalf("%s/%s: variant Host = %v, want %q (%v)", proto, tc.name, hdr, host, v6)
				}
			}
			// sing-box and the URI list say the same.
			sb, err := emitSingBoxOutbound("x", n, u, inb, "", "", nil, domain.FamilyV6)
			if err != nil || sb == nil {
				t.Fatal(err)
			}
			tls, _ := sb["tls"].(map[string]any)
			if tls["server_name"] != host {
				t.Fatalf("%s/%s: sing-box server_name = %v", proto, tc.name, tls["server_name"])
			}
			if tr, _ := sb["transport"].(map[string]any); tc.name == "ws" {
				if mapStrings(tr["headers"])["Host"] != host {
					t.Fatalf("sing-box ws Host: %v", tr)
				}
			} else if tc.name == "httpupgrade" && tr["host"] != host {
				t.Fatalf("sing-box httpupgrade host: %v", tr)
			}
			raw, err := buildURI("x", n, u, inb, "", "", nil, domain.FamilyV6)
			if err != nil || raw == "" {
				t.Fatal(err)
			}
			q := uriQuery(t, raw)
			if proto != "vmess" && q.Get("sni") != host {
				t.Fatalf("%s/%s: uri sni = %q: %s", proto, tc.name, q.Get("sni"), raw)
			}
			if proto != "vmess" && (tc.name == "ws" || tc.name == "httpupgrade") && q.Get("host") != host {
				t.Fatalf("%s/%s: uri host = %q: %s", proto, tc.name, q.Get("host"), raw)
			}
			if proto == "vmess" {
				payload, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(raw, "vmess://"))
				if !strings.Contains(string(payload), `"sni":"`+host+`"`) {
					t.Fatalf("vmess uri sni: %s", payload)
				}
			}
		}
	}
}

// An explicit serverName / Host is never overwritten, Reality is untouched,
// and an original address that is already an IP has nothing implicit to keep.
func TestFamilyVariantLeavesExplicitAndRealityAlone(t *testing.T) {
	n := &domain.Node{ID: 1, DisplayName: "L", ServerAddress: "node.example.com", AddressV6: famV6}
	u := &domain.User{UUID: "uuid-1"}
	explicit := cdnInbound("vless", `{"network":"ws","security":"tls","tlsSettings":{"serverName":"front.example"},"wsSettings":{"path":"/","headers":{"Host":"h.example"}}}`)
	got, _ := emitProxy("x", n, u, explicit, "", "", nil, domain.FamilyV6, false)
	if got["servername"] != "front.example" && got["sni"] != "front.example" {
		t.Fatalf("explicit SNI overwritten: %v", got)
	}
	if mapStrings(got["ws-opts"].(map[string]any)["headers"])["Host"] != "h.example" {
		t.Fatalf("explicit Host overwritten: %v", got)
	}
	reality := cdnInbound("vless", `{"network":"tcp","security":"reality","realitySettings":{"serverNames":["www.microsoft.com"],"shortIds":["ab"],"settings":{"publicKey":"pub","fingerprint":"chrome"}}}`)
	a, _ := emitProxy("x", n, u, reality, "", "", nil, "", false)
	b, _ := emitProxy("x", n, u, reality, "", "", nil, domain.FamilyV6, false)
	b["server"] = a["server"]
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("reality entry must only differ by server:\n%v\n%v", a, b)
	}
	ipNode := &domain.Node{ID: 1, DisplayName: "L", ServerAddress: "1.1.1.1", AddressV6: famV6}
	plain := cdnInbound("vless", `{"network":"tcp","security":"tls","tlsSettings":{}}`)
	got, _ = emitProxy("x", ipNode, u, plain, "", "", nil, domain.FamilyV6, false)
	if got["servername"] != nil && got["servername"] != "" || got["sni"] != nil {
		t.Fatalf("an IP original has no implicit hostname to keep: %v", got)
	}
}

// Hysteria2 reads its SNI outside the stream settings.
func TestFamilyVariantHysteria2KeepsImplicitSNI(t *testing.T) {
	n := &domain.Node{ID: 1, DisplayName: "L", ServerAddress: "node.example.com", AddressV4: famV4}
	u := &domain.User{UUID: "uuid-1"}
	inb := cdnInbound("hysteria2", `{"network":"hysteria","security":"tls","tlsSettings":{}}`)
	inb.Settings = `{"version":2}`
	orig, _ := emitProxy("x", n, u, inb, "", "", nil, "", false)
	if orig == nil || orig["sni"] != nil {
		t.Skipf("hysteria2 not carried in this fixture: %v", orig)
	}
	v4, _ := emitProxy("x", n, u, inb, "", "", nil, domain.FamilyV4, false)
	if v4["server"] != famV4 || v4["sni"] != "node.example.com" {
		t.Fatalf("hysteria2 variant: %v", v4)
	}
	sb, _ := emitSingBoxOutbound("x", n, u, inb, "", "", nil, domain.FamilyV4)
	if tls, _ := sb["tls"].(map[string]any); tls["server_name"] != "node.example.com" {
		t.Fatalf("sing-box hysteria2: %v", sb)
	}
	raw, _ := buildURI("x", n, u, inb, "", "", nil, domain.FamilyV4)
	if uriQuery(t, raw).Get("sni") != "node.example.com" {
		t.Fatalf("uri hysteria2: %s", raw)
	}
}

func TestNodeAddressDirectRulesFollowTheFamilyVariants(t *testing.T) {
	n := &domain.Node{ID: 1, ServerAddress: "node.example.com", AddressV4: famV4, AddressV6: famV6}
	both := expandAddressFamilies([]renderItem{{name: "N", node: n}}, domain.AddressFamilyBoth)
	want := []string{
		"- IP-CIDR,8.8.8.8/32,DIRECT,no-resolve",
		"- IP-CIDR6,2001:4860:4860::8888/128,DIRECT,no-resolve",
	}
	if got := nodeAddressDirectRules(both); !reflect.DeepEqual(got, want) {
		t.Fatalf("rules = %q, want %q", got, want)
	}
	// Auto still names the hostname.
	if got := nodeAddressDirectRules([]renderItem{{name: "N", node: n}}); !reflect.DeepEqual(got, []string{"- DOMAIN,node.example.com,DIRECT"}) {
		t.Fatalf("auto rules = %q", got)
	}
}

// A proxy-group member naming the node, or its direct line, selects both
// variants; the group sees one line identity.
func TestProxyGroupMembersSelectBothFamilyVariants(t *testing.T) {
	n := &domain.Node{ID: 1, DisplayName: "N", ServerAddress: "n.example.com", AddressV4: famV4, AddressV6: famV6}
	items := expandAddressFamilies([]renderItem{{name: "N", node: n}}, domain.AddressFamilyBoth)
	for _, m := range []domain.ProxyGroupMember{
		{Kind: "line", NodeID: 1, LineID: domain.DirectLineID},
		{Kind: "node", NodeID: 1},
	} {
		if got := resolveConfiguredMembers([]domain.ProxyGroupMember{m}, items); !reflect.DeepEqual(got, []string{"N IPv4", "N IPv6"}) {
			t.Fatalf("%+v selects %q", m, got)
		}
	}
}

// The catalog token distinguishes the variants, a single-family preference
// does not make the plain node name ambiguous against the retired direct
// definition, and under `both` the plain name keeps resolving to the IPv4
// variant: a rule written before the user switched to `both` must not fail
// the whole subscription.
func TestLineNameCatalogDistinguishesFamilyVariants(t *testing.T) {
	n := &domain.Node{ID: 1, DisplayName: "N", ServerAddress: "n.example.com", AddressV4: famV4, AddressV6: famV6}
	both := expandAddressFamilies([]renderItem{{name: "N", node: n}}, domain.AddressFamilyBoth)
	cat, internal := newLineNameCatalog(both, false, []*domain.Node{n})
	if len(internal) != 2 || internal[0].name == internal[1].name {
		t.Fatalf("variants share a token: %q / %q", internal[0].name, internal[1].name)
	}
	if !strings.HasSuffix(internal[0].name, "1:direct@4") || !strings.HasSuffix(internal[1].name, "1:direct@6") {
		t.Fatalf("tokens: %q / %q", internal[0].name, internal[1].name)
	}
	available := map[string]bool{internal[0].name: true, internal[1].name: true}
	if got, err := cat.resolve("N", nil, available); err != nil || got != internal[0].name {
		t.Fatalf("the plain name of a node shown as two lines resolves to its IPv4 variant: %q %v", got, err)
	}
	if got, err := cat.resolve("N IPv6", nil, available); err != nil || got != internal[1].name {
		t.Fatalf("the suffixed name resolves to its variant: %q %v", got, err)
	}
	names := cat.allocate(available, nil)
	if names[internal[0].name] == names[internal[1].name] {
		t.Fatalf("allocated names collide: %v", names)
	}

	single := expandAddressFamilies([]renderItem{{name: "N", node: n}}, domain.AddressFamilyV6)
	cat, internal = newLineNameCatalog(single, false, []*domain.Node{n})
	available = map[string]bool{internal[0].name: true}
	if got, err := cat.resolve("N", nil, available); err != nil || got != internal[0].name {
		t.Fatalf("single-family: the plain name must resolve to the one entry, got %q %v", got, err)
	}
}

func TestApplyLegacyLineNamesKeepsVariantsApart(t *testing.T) {
	n := &domain.Node{ID: 1, DisplayName: "N", ServerAddress: "n.example.com", AddressV4: famV4, AddressV6: famV6}
	items := expandAddressFamilies([]renderItem{{name: "N", node: n}}, domain.AddressFamilyBoth)
	// Force the same visible name on both, as a collision with another line would.
	items[0].name, items[1].name = "same", "same"
	applyLegacyLineNames(items)
	if items[0].name == items[1].name {
		t.Fatalf("variants must not be merged into one name: %q", items[0].name)
	}
}

// user > group > global. The scoped repo already resolves group over global;
// the user's own value wins over what it returns.
type scopedFamilySettings struct{ pref string }

func (r scopedFamilySettings) Load(context.Context, ports.UISettings) (ports.UISettings, error) {
	return ports.UISettings{SubAddressFamily: r.pref}, nil
}
func (r scopedFamilySettings) LoadForGroup(context.Context, int64, ports.UISettings) (ports.UISettings, error) {
	return ports.UISettings{SubAddressFamily: r.pref}, nil
}
func (r scopedFamilySettings) LoadForUser(context.Context, *domain.User, ports.UISettings) (ports.UISettings, error) {
	return ports.UISettings{SubAddressFamily: r.pref}, nil
}

func TestFamilyPreferenceResolutionUserOverGroupOverGlobal(t *testing.T) {
	names := func(s *Service, u *domain.User) map[string]bool {
		out := map[string]bool{}
		for _, p := range familyRender(t, s, u, domain.ClientMihomo) {
			out[p["name"].(string)] = true
		}
		return out
	}
	s, _, u := familyFixture(t, "", famV4, famV6)
	// The group (via the scoped repo) says both; the user inherits.
	s.repos.ScopedSettings = scopedFamilySettings{pref: "both"}
	if got := names(s, u); !got["A IPv4"] || !got["A IPv6"] {
		t.Fatalf("inherited group preference not applied: %v", got)
	}
	// The user's own v6 wins over the group's both.
	u.SubAddressFamily = "v6"
	if got := names(s, u); got["A IPv4"] || got["A IPv6"] || !got["A"] {
		t.Fatalf("user preference must win: %v", got)
	}
	// An explicit auto opts out of the group's both.
	u.SubAddressFamily = "auto"
	if got := names(s, u); got["A IPv4"] || !got["A"] {
		t.Fatalf("user auto must win: %v", got)
	}
	// With no scoped repo the global setting is what applies.
	s.repos.ScopedSettings = nil
	s.repos.Settings = fakeSettings{s: ports.UISettings{SubAddressFamily: "both"}}
	u.SubAddressFamily = ""
	if got := names(s, u); !got["A IPv4"] {
		t.Fatalf("global preference not applied: %v", got)
	}
}

// The region flag goes on both variants alike, after expansion.
func TestFamilyBothSharesTheRegionFlag(t *testing.T) {
	s, n, u := familyFixture(t, "both", famV4, famV6)
	n.Region = "US"
	s.repos.Settings = fakeSettings{s: ports.UISettings{SubRegionFlagPrefix: true}}
	flag := "\U0001F1FA\U0001F1F8"
	seen := 0
	for _, p := range familyRender(t, s, u, domain.ClientMihomo) {
		name := p["name"].(string)
		if strings.HasSuffix(name, "IPv4") || strings.HasSuffix(name, "IPv6") {
			seen++
			if !strings.HasPrefix(name, flag) {
				t.Fatalf("variant %q lacks the flag", name)
			}
		}
	}
	if seen != 2 {
		t.Fatalf("found %d variants", seen)
	}
}

func firstString(vs ...any) string {
	for _, v := range vs {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func mapStrings(v any) map[string]string {
	out := map[string]string{}
	switch m := v.(type) {
	case map[string]string:
		return m
	case map[string]any:
		for k, x := range m {
			if s, ok := x.(string); ok {
				out[k] = s
			}
		}
	}
	return out
}

func uriQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return u.Query()
}

// Under a single-family preference the entry is the node's one direct entry,
// only dialing another address: its identity, legacy suffix and every explicit
// reference form stay what they were, so a rule written as "Tokyo [12:direct]"
// or "Tokyo [直连:12]" keeps resolving after a user switches to v4 or v6.
func TestFamilySingle_KeepsTheDirectIdentity(t *testing.T) {
	a := &domain.Node{ID: 12, DisplayName: "Tokyo", ServerAddress: "a.example.com", AddressV4: famV4, AddressV6: famV6}
	b := &domain.Node{ID: 13, DisplayName: "Tokyo", ServerAddress: "b.example.com"}
	for _, pref := range []string{domain.AddressFamilyV4, domain.AddressFamilyV6} {
		items := expandAddressFamilies([]renderItem{{name: "Tokyo", node: a}, {name: "Tokyo", node: b}}, pref)
		legacy := append([]renderItem(nil), items...)
		applyLegacyLineNames(legacy)
		if legacy[0].name != "Tokyo [12:direct]" {
			t.Fatalf("%s: legacy name = %q", pref, legacy[0].name)
		}
		cat, internal := newLineNameCatalog(items, false, []*domain.Node{a, b})
		available := map[string]bool{internal[0].name: true, internal[1].name: true}
		for _, ref := range []string{"Tokyo [12:direct]", "Tokyo [直连:12]"} {
			if got, err := cat.resolve(ref, nil, available); err != nil || got != internal[0].name {
				t.Fatalf("%s: %q resolves to %q %v, want %q", pref, ref, got, err, internal[0].name)
			}
		}
	}
}

// An inbound that says security "tls" but carries no tlsSettings object still
// has an implicit SNI; the variant must make it explicit all the same.
func TestFamilyVariantKeepsImplicitSNIWithoutTLSSettings(t *testing.T) {
	stream := &xuiStreamSettings{Network: "tcp", Security: "tls"}
	keepImplicitHostname("node.example.com", stream)
	if stream.TLSSettings == nil || stream.TLSSettings.ServerName != "node.example.com" {
		t.Fatalf("tlsSettings = %+v", stream.TLSSettings)
	}
}

// A suffixed name another entry already carries (a node called "Osaka IPv4",
// or the "Tokyo IPv6" relay line the pre-ADR workaround produced) is not
// taken: the node stays one original entry, so a rule naming the existing
// entry neither turns ambiguous nor fails the subscription.
func TestFamilyBoth_DoesNotTakeAnExistingName(t *testing.T) {
	taken := &domain.Node{ID: 14, DisplayName: "Osaka IPv4", ServerAddress: "o.example.com"}
	dual := &domain.Node{ID: 15, DisplayName: "Osaka", ServerAddress: "d.example.com", AddressV4: famV4, AddressV6: famV6}
	other := &domain.Node{ID: 16, DisplayName: "Nagoya", ServerAddress: "n.example.com", AddressV4: famV4, AddressV6: famV6}
	items := expandAddressFamilies([]renderItem{{name: "Osaka IPv4", node: taken}, {name: "Osaka", node: dual}, {name: "Nagoya", node: other}}, domain.AddressFamilyBoth)
	var names []string
	for _, it := range items {
		names = append(names, it.name)
	}
	want := []string{"Osaka IPv4", "Osaka", "Nagoya IPv4", "Nagoya IPv6"}
	if strings.Join(names, "|") != strings.Join(want, "|") {
		t.Fatalf("names = %v, want %v", names, want)
	}
	cat, internal := newLineNameCatalog(items, false, []*domain.Node{taken, dual, other})
	available := map[string]bool{}
	for _, it := range internal {
		available[it.name] = true
	}
	if got, err := cat.resolve("Osaka IPv4", nil, available); err != nil || got != internal[0].name {
		t.Fatalf("existing name: %q %v", got, err)
	}
}

// Under `both` the explicit forms written against the direct line before it
// split keep resolving, to the IPv4 entry, like the plain name does.
func TestFamilyBoth_ExplicitDirectReferencesResolveToIPv4(t *testing.T) {
	a := &domain.Node{ID: 12, DisplayName: "Tokyo", ServerAddress: "a.example.com", AddressV4: famV4, AddressV6: famV6}
	b := &domain.Node{ID: 13, DisplayName: "Tokyo", ServerAddress: "b.example.com"}
	items := expandAddressFamilies([]renderItem{{name: "Tokyo", node: a}, {name: "Tokyo", node: b}}, domain.AddressFamilyBoth)
	cat, internal := newLineNameCatalog(items, false, []*domain.Node{a, b})
	available := map[string]bool{}
	for _, it := range internal {
		available[it.name] = true
	}
	for _, ref := range []string{"Tokyo [12:direct]", "Tokyo [直连:12]"} {
		if got, err := cat.resolve(ref, nil, available); err != nil || got != internal[0].name {
			t.Fatalf("%q resolves to %q %v, want the IPv4 entry %q", ref, got, err, internal[0].name)
		}
	}
}
