package render

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/crypto"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/log"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

func (s *Service) renderSingBox(ctx context.Context, u *domain.User, tpl *domain.Template, items []renderItem, rulesCommon string, proxyGroupOrder []string, proxyGroupMembers map[string][]domain.ProxyGroupMember, proxyGroupOptions map[string]domain.ProxyGroupOptions, st ports.UISettings, lineNames *lineNameCatalog, applied appliedCredentials, preview bool, deg *personalDegradation) (*Output, error) {
	outbounds, items := s.buildSingBoxLineOutbounds(ctx, u, items, st, applied)
	generatedLines := make(map[string]bool, len(items))
	for _, item := range items {
		generatedLines[item.name] = true
	}
	lineOrigin := markGeneratedLines(outbounds, "tag", generatedLines)
	lineNames.origin = lineOrigin
	in := &singBoxBodyInput{
		template: tpl, user: u, shared: rulesCommon, order: proxyGroupOrder, members: proxyGroupMembers, options: proxyGroupOptions,
		items: items, outbounds: outbounds, lineNames: lineNames, generatedLines: generatedLines, lineOrigin: lineOrigin,
		placeholders: s.profilePlaceholders(u, st), degraded: deg,
	}
	var body string
	var err error
	if preview {
		// See the Mihomo path: a preview's rule text is not worth analysing.
		body, err = in.full()
	} else {
		body, err = s.singBoxBody(in)
	}
	if err != nil {
		return nil, err
	}

	// Build profile name for Content-Disposition header.
	profileName := buildProfileName(u, st)
	encodedName := url.PathEscape(profileName)

	updateInterval := 24
	if st.SubUpdateIntervalHours > 0 {
		updateInterval = st.SubUpdateIntervalHours
	}

	headers := map[string]string{
		"Content-Type":            "application/json; charset=utf-8",
		"Profile-Update-Interval": strconv.Itoa(updateInterval),
		"Content-Disposition":     `attachment; filename*=UTF-8''` + encodedName,
		"Profile-Title":           profileName,
	}
	if info := s.buildSubInfo(ctx, u); info != "" {
		headers["Subscription-Userinfo"] = info
	}

	return &Output{
		Body:        []byte(body),
		ContentType: "application/json; charset=utf-8",
		Headers:     headers,
	}, nil
}

func (s *Service) buildSingBoxLineOutbounds(ctx context.Context, u *domain.User, items []renderItem, st ports.UISettings, appliedCredentials appliedCredentials) ([]map[string]any, []renderItem) {
	out := []map[string]any{
		{"type": "direct", "tag": "direct"},
		{"type": "block", "tag": "block"},
	}

	// Same EmailRules resolution as mihomo's buildProxies — needed so the
	// WireGuard dispatcher can look up the user's peer entry by email.
	emailRules := domain.EmailRules{Domain: st.EmailDomain}
	nativePanels := s.nativePanelIDs(ctx, items)

	// Local snapshot for captured nodes, one batched ListInbounds per panel for
	// the un-captured transition-window remainder. See resolveInbounds.
	inboundByNode := s.resolveInbounds(ctx, items, st)
	mlkemFirstRealityByPanel := s.mlkemFirstRealityPanels(ctx, items, inboundByNode)

	selectorItems := make([]renderItem, 0, len(items))
	for _, it := range items {
		if it.isSeparator {
			// Same trick as mihomo's emitSeparator + uri-list's
			// buildSeparatorURI: emit a fake shadowsocks outbound at
			// 127.0.0.1:1 so the separator surfaces as a labeled
			// (non-connectable) entry in sing-box's selector
			// dropdown — preserving the visual grouping admins
			// configured. The item goes into selectorItems so dynamic
			// selector expansions include it in the right order.
			out = append(out, map[string]any{
				"type":        "shadowsocks",
				"tag":         it.name,
				"server":      "127.0.0.1",
				"server_port": 1,
				"method":      "chacha20-ietf-poly1305",
				"password":    "psp-separator",
			})
			selectorItems = append(selectorItems, it)
			continue
		}
		inb := inboundByNode[it.listener().ID]
		if inb == nil {
			log.Warn("render: skip node, inbound config unavailable (no local snapshot and live fetch failed)",
				"node_id", it.node.ID, "panel_id", it.node.PanelID, "inbound_id", it.node.InboundID)
			continue
		}
		if _, native := nativePanels[it.listener().PanelID]; native {
			if _, applied := credentialFor(appliedCredentials, it); !applied {
				log.Warn("render: skip native node until client credentials are confirmed applied",
					"node_id", it.node.ID, "panel_id", it.node.PanelID, "user_id", u.ID)
				continue
			}
		}
		if mlkemFirstRealityByPanel[it.listener().PanelID] && inboundUsesReality(inb) {
			// Xray 26.9.8+ hard-requires the X25519MLKEM768 key share. Current
			// sing-box filters that key share and has no equivalent opt-in, so
			// emitting this outbound would produce a green-looking dead node.
			log.Warn("render: skip REALITY node incompatible with sing-box client",
				"node_id", it.node.ID, "panel_id", it.node.PanelID)
			continue
		}
		if inboundUsesXHTTP(inb) {
			// sing-box has no XHTTP transport. Without this skip the outbound
			// would go out with no transport at all, as raw TCP, and never
			// connect.
			log.Warn("render: skip XHTTP node, sing-box has no XHTTP transport",
				"node_id", it.node.ID, "panel_id", it.node.PanelID)
			continue
		}
		renderUser, userEmail, appliedPassword := renderIdentityForNode(u, it, emailRules, appliedCredentials)
		block, err := emitSingBoxOutbound(it.name, it.listener(), renderUser, inb, userEmail, appliedPassword, it.relay, it.family)
		if err != nil {
			log.Warn("render: skip node, emit sing-box failed", "node_id", it.node.ID, "err", err)
			continue
		}
		if block == nil {
			log.Warn("render: skip node, unsupported protocol",
				"node_id", it.node.ID, "protocol", inb.Protocol)
			continue
		}
		out = append(out, block)
		selectorItems = append(selectorItems, it)
	}

	return out, selectorItems
}

func inboundUsesReality(inbound *ports.Inbound) bool {
	if inbound == nil {
		return false
	}
	var stream xuiStreamSettings
	return json.Unmarshal([]byte(inbound.StreamSettings), &stream) == nil && strings.EqualFold(stream.Security, "reality")
}

// inboundUsesXHTTP reports whether the inbound's transport is XHTTP (or its
// legacy splithttp name).
func inboundUsesXHTTP(inbound *ports.Inbound) bool {
	if inbound == nil {
		return false
	}
	var stream xuiStreamSettings
	return json.Unmarshal([]byte(inbound.StreamSettings), &stream) == nil && stream.usesXHTTP()
}

func emitSingBoxOutbound(tag string, n *domain.Node, u *domain.User, inb *ports.Inbound, userEmail, appliedPassword string, relay *domain.RelayLine, family string) (map[string]any, error) {
	var settings xuiInboundSettings
	_ = json.Unmarshal([]byte(inb.Settings), &settings)
	var stream xuiStreamSettings
	_ = json.Unmarshal([]byte(inb.StreamSettings), &stream)

	protocol := crypto.DetectProtocol(inb.Protocol, settings.Method)
	if protocol == "" || !relaySupportsInbound(relay, n, inb, protocol) {
		return nil, nil
	}
	// Relay variant dials the transit front (and overrides SNI / Host on
	// `stream` in place); direct entry uses the node's own address + port.
	server, port := effectiveEndpoint(relay, family, n, inb.Port, &stream)
	if server == "" {
		return nil, fmt.Errorf("node %d (%s) missing server_address", n.ID, n.DisplayName)
	}

	base := map[string]any{
		"tag":         tag,
		"server":      server,
		"server_port": port,
	}

	switch protocol {
	case domain.ProtoVLESS:
		base["type"] = "vless"
		base["uuid"] = u.UUID
		if n.Flow != "" {
			base["flow"] = n.Flow
		}
		applySingBoxTLS(base, stream)
		applySingBoxTransport(base, stream)
		return base, nil
	case domain.ProtoVMess:
		base["type"] = "vmess"
		base["uuid"] = u.UUID
		base["security"] = "auto"
		base["alter_id"] = 0
		applySingBoxTLS(base, stream)
		applySingBoxTransport(base, stream)
		return base, nil
	case domain.ProtoTrojan:
		base["type"] = "trojan"
		base["password"] = renderPassword(u.UUID, appliedPassword, protocol, settings.Method)
		applySingBoxTLS(base, stream)
		applySingBoxTransport(base, stream)
		return base, nil
	case domain.ProtoSS:
		base["type"] = "shadowsocks"
		base["method"] = settings.Method
		base["password"] = renderPassword(u.UUID, appliedPassword, protocol, settings.Method)
		return base, nil
	case domain.ProtoSS2022:
		base["type"] = "shadowsocks"
		base["method"] = settings.Method
		base["password"] = settings.Password + ":" + renderPassword(u.UUID, appliedPassword, protocol, settings.Method)
		return base, nil
	case domain.ProtoHysteria2:
		// buildSingBoxHysteria2Outbound takes its own base map shape, so
		// we hand it the (relay-resolved) tag/server/port directly rather
		// than mutating the shared base map.
		opts := parseHysteria2Opts(inb.Settings, inb.StreamSettings)
		applyHysteria2SNI(&opts, relay, family, n)
		return buildSingBoxHysteria2Outbound(tag, server, port, u.UUID, opts), nil
	case domain.ProtoAnyTLS:
		base["type"] = "anytls"
		base["password"] = renderPassword(u.UUID, appliedPassword, protocol, settings.Method)
		applySingBoxTLS(base, stream)
		return base, nil
	case domain.ProtoTUIC:
		base["type"] = "tuic"
		base["uuid"] = u.UUID
		base["password"] = renderPassword(u.UUID, appliedPassword, protocol, settings.Method)
		base["congestion_control"] = defaultStr(settings.CongestionControl, "cubic")
		if settings.ZeroRTTHandshake {
			base["zero_rtt_handshake"] = true
		}
		if settings.Heartbeat != "" {
			base["heartbeat"] = settings.Heartbeat
		}
		applySingBoxTLS(base, stream)
		return base, nil
	case domain.ProtoNaive:
		base["type"] = "naive"
		base["username"] = userEmail
		base["password"] = renderPassword(u.UUID, appliedPassword, protocol, settings.Method)
		if settings.QUICCongestionControl != "" {
			base["quic"] = true
			base["quic_congestion_control"] = normalizedNaiveCongestion(settings.QUICCongestionControl)
		}
		applySingBoxTLS(base, stream)
		return base, nil
	}
	return nil, nil
}

// buildSingBoxHysteria2Outbound emits the sing-box outbound JSON per
// https://sing-box.sagernet.org/configuration/outbound/hysteria2/. Obfs
// is encoded as a nested object and only included when configured —
// passing `obfs: {}` would enable salamander with an empty password,
// which the server rejects.
func buildSingBoxHysteria2Outbound(tag, server string, port int, password string, opts hysteria2Opts) map[string]any {
	out := map[string]any{
		"tag":         tag,
		"type":        "hysteria2",
		"server":      server,
		"server_port": port,
		"password":    password,
	}
	if opts.ObfsType != "" {
		obfs := map[string]any{"type": opts.ObfsType}
		if opts.ObfsPassword != "" {
			obfs["password"] = opts.ObfsPassword
		}
		out["obfs"] = obfs
	}
	tls := map[string]any{
		"enabled":  true,
		"insecure": opts.Insecure,
	}
	if opts.SNI != "" {
		tls["server_name"] = opts.SNI
	}
	if len(opts.ALPN) > 0 {
		tls["alpn"] = opts.ALPN
	}
	out["tls"] = tls
	return out
}

func applySingBoxTLS(base map[string]any, stream xuiStreamSettings) {
	switch stream.Security {
	case "reality":
		tls := map[string]any{"enabled": true}
		if stream.RealitySettings != nil {
			tls["server_name"] = first(stream.RealitySettings.ServerNames)
			fp := defaultStr(stream.RealitySettings.Settings.Fingerprint, "chrome")
			tls["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
			pub := stream.RealitySettings.Settings.PublicKey
			if pub == "" && stream.RealitySettings.PrivateKey != "" {
				if derived, err := derivePublicKey(stream.RealitySettings.PrivateKey); err == nil {
					pub = derived
				}
			}
			tls["reality"] = map[string]any{
				"enabled":    true,
				"public_key": pub,
				"short_id":   first(stream.RealitySettings.ShortIds),
			}
		}
		base["tls"] = tls
	case "tls":
		tls := map[string]any{"enabled": true}
		if stream.TLSSettings != nil {
			tls["server_name"] = stream.TLSSettings.ServerName
			tls["insecure"] = stream.TLSSettings.AllowInsecure
			if len(stream.TLSSettings.ALPN) > 0 {
				tls["alpn"] = stream.TLSSettings.ALPN
			}
			if fingerprint := stream.TLSSettings.Settings.Fingerprint; fingerprint != "" {
				tls["utls"] = map[string]any{"enabled": true, "fingerprint": fingerprint}
			}
		}
		base["tls"] = tls
	}
}

func normalizedNaiveCongestion(value string) string {
	switch value {
	case "bbr_standard":
		return "bbr"
	case "bbr2_variant":
		return "bbr2"
	default:
		return value
	}
}

func applySingBoxTransport(base map[string]any, stream xuiStreamSettings) {
	switch stream.Network {
	case "httpupgrade":
		if h := stream.HTTPUpgradeSettings; h != nil {
			transport := map[string]any{"type": "httpupgrade", "path": defaultStr(h.Path, "/")}
			if host := h.host(); host != "" {
				transport["host"] = host
			}
			base["transport"] = transport
		}
	case "ws":
		if stream.WSSettings != nil {
			transport := map[string]any{
				"type": "ws",
				"path": defaultStr(stream.WSSettings.Path, "/"),
			}
			if len(stream.WSSettings.Headers) > 0 {
				transport["headers"] = stream.WSSettings.Headers
			}
			base["transport"] = transport
		}
	case "grpc":
		if stream.GRPCSettings != nil {
			base["transport"] = map[string]any{
				"type":         "grpc",
				"service_name": stream.GRPCSettings.ServiceName,
			}
		}
	}
}

func buildSingBoxSelectorOutbounds(rules string, nodeTags []string, preferredOrder []string) []map[string]any {
	items := make([]renderItem, 0, len(nodeTags))
	for _, tag := range nodeTags {
		items = append(items, renderItem{name: tag})
	}
	return buildSingBoxSelectorOutboundsWithMembers(rules, items, preferredOrder, nil)
}

func buildSingBoxSelectorOutboundsWithMembers(rules string, items []renderItem, preferredOrder []string, memberConfigs map[string][]domain.ProxyGroupMember) []map[string]any {
	return compileSingBoxGroups(rules, items, preferredOrder, memberConfigs, nil, nil).Outbounds
}

type singBoxGroupCompilation struct {
	Outbounds   []map[string]any
	PassThrough map[string]bool
}

func compileSingBoxGroups(rules string, items []renderItem, preferredOrder []string, memberConfigs map[string][]domain.ProxyGroupMember, optionConfigs map[string]domain.ProxyGroupOptions, templateTargets map[string]bool) singBoxGroupCompilation {
	groups, _ := compileSingBoxGroupsFromLines(nil, subscriptionRuleLines(rules), items, preferredOrder, memberConfigs, optionConfigs, templateTargets)
	return groups
}

// compileSingBoxGroupsFromLines compiles the groups of already parsed rules.
// With blockTargets, a rule equal to ruleBlockGroupMarker stands for a compiled
// rule block (see ruleLineTargets); the second result counts the markers read.
func compileSingBoxGroupsFromLines(blockTargets []string, ruleLines []string, items []renderItem, preferredOrder []string, memberConfigs map[string][]domain.ProxyGroupMember, optionConfigs map[string]domain.ProxyGroupOptions, templateTargets map[string]bool) (singBoxGroupCompilation, int) {
	declared, standIns := ruleLineTargets(blockTargets, ruleLines, proxyTargetExclusions(items, templateTargets), false)
	targets := withEffectiveProxyGroupDependencies(declared, memberConfigs)
	targets = applyProxyGroupOrder(targets, preferredOrder)
	groupNames := proxyGroupNameSet(targets)
	resolvedByTarget := make(map[string][]string, len(targets))
	for _, target := range targets {
		if templateTargets[target] {
			continue
		}
		members := defaultMembersForTarget(target)
		if configured, ok := memberConfigs[target]; ok {
			members = configured
		}
		resolvedByTarget[target] = resolveConfiguredMembers(availableProxyGroupMembers(members, groupNames, nil), items)
	}
	passThroughGroups := singBoxPassThroughGroups(resolvedByTarget, targets)
	out := make([]map[string]any, 0, len(targets))
	for _, target := range targets {
		if templateTargets[target] {
			continue
		}
		groupOptions := domain.ProxyGroupOptions{Type: ProxyGroupTypeSelect}
		if configured, ok := optionConfigs[target]; ok {
			groupOptions = EffectiveProxyGroupOptions(configured)
		}
		// sing-box only has a native equivalent for url-test. Built-in exits and
		// Mihomo-only Rematch outbounds cannot participate in its health check.
		// Keep fallback/load-balance as manual selectors, including their normal
		// selector choices.
		resolved := slices.Clone(resolvedByTarget[target])
		if groupOptions.Type == ProxyGroupTypeURLTest {
			resolved = withoutBuiltinExits(resolved)
		}
		// sing-box has no PASS outbound. When PASS is the effective default,
		// route compilation omits rules targeting this group so matching really
		// continues. Do not emit an unreachable selector whose displayed default
		// would misleadingly become the next non-PASS member.
		if passThroughGroups[target] && groupOptions.Type != ProxyGroupTypeURLTest {
			continue
		}
		resolved = slices.DeleteFunc(resolved, func(choice string) bool { return passThroughGroups[choice] })
		choices := singBoxResolvedChoices(resolved)
		if len(choices) == 0 {
			choices = []string{"direct"}
			groupOptions = domain.ProxyGroupOptions{Type: ProxyGroupTypeSelect}
		}
		if groupOptions.Type == ProxyGroupTypeURLTest {
			out = append(out, map[string]any{
				"type":      "urltest",
				"tag":       target,
				"outbounds": choices,
				"url":       groupOptions.URL,
				"interval":  strconv.Itoa(*groupOptions.Interval) + "s",
				"tolerance": *groupOptions.Tolerance,
			})
			continue
		}
		selector := map[string]any{
			"type":      "selector",
			"tag":       target,
			"outbounds": choices,
			"default":   choices[0],
		}
		out = append(out, selector)
	}
	return singBoxGroupCompilation{Outbounds: retainSingBoxGroupDependencies(out, declared), PassThrough: passThroughGroups}, standIns
}

// A PASS-default group is omitted for this client. Its implicit dependencies
// must not survive as orphan selectors that pull in otherwise unused lines.
// Explicitly declared, emitted groups remain selectable roots.
func retainSingBoxGroupDependencies(groups []map[string]any, declared []string) []map[string]any {
	byName := make(map[string]map[string]any, len(groups))
	for _, group := range groups {
		name, _ := group["tag"].(string)
		byName[name] = group
	}
	used := map[string]bool{}
	var visit func(string)
	visit = func(name string) {
		group := byName[name]
		if group == nil || used[name] {
			return
		}
		used[name] = true
		members, _ := group["outbounds"].([]string)
		for _, member := range members {
			visit(member)
		}
	}
	for _, name := range declared {
		visit(name)
	}
	out := make([]map[string]any, 0, len(groups))
	for _, group := range groups {
		name, _ := group["tag"].(string)
		if used[name] {
			out = append(out, group)
		}
	}
	return out
}

func singBoxResolvedChoices(raw []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, item := range raw {
		tag := singBoxOutboundTag(item)
		if tag == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
	}
	return out
}

func buildSingBoxRouteRules(ruleParts ...string) ([]map[string]any, string) {
	return buildSingBoxRouteRulesWithPassThrough(nil, ruleParts...)
}

// A selector defaults to PASS when its first effective dependency does.
func singBoxPassThroughGroups(resolvedByTarget map[string][]string, targets []string) map[string]bool {
	result := make(map[string]bool)
	visiting := make(map[string]bool)
	var defaultsToPass func(string) bool
	defaultsToPass = func(target string) bool {
		if result[target] {
			return true
		}
		if visiting[target] {
			return false
		}
		resolved := resolvedByTarget[target]
		if len(resolved) == 0 {
			return false
		}
		if resolved[0] == "PASS" {
			result[target] = true
			return true
		}
		if _, group := resolvedByTarget[resolved[0]]; !group {
			return false
		}
		visiting[target] = true
		pass := defaultsToPass(resolved[0])
		delete(visiting, target)
		if pass {
			result[target] = true
		}
		return pass
	}
	for _, target := range targets {
		defaultsToPass(target)
	}
	return result
}

func buildSingBoxRouteRulesWithPassThrough(passThroughGroups map[string]bool, ruleParts ...string) ([]map[string]any, string) {
	// Legacy inbound `sniff: true` was deprecated in sing-box 1.11.0
	// and removed in 1.13.0; the migration is a global sniff action
	// at the head of route.rules — match-all, runs before subsequent
	// route rules. See
	// https://sing-box.sagernet.org/migration/#migrate-legacy-inbound-fields-to-rule-actions
	rules := []map[string]any{{"action": "sniff"}}
	finalOutbound := "direct"
	for _, part := range ruleParts {
		matched := false
		if rules, finalOutbound, matched = appendSingBoxRouteRules(rules, finalOutbound, passThroughGroups, part); matched {
			break
		}
	}
	return rules, finalOutbound
}

// appendSingBoxRouteRules compiles one rule fragment onto rules. It reports
// true when the fragment held a MATCH: that sets the final outbound and ends
// the route rules, so nothing after it is compiled.
func appendSingBoxRouteRules(rules []map[string]any, finalOutbound string, passThroughGroups map[string]bool, part string) ([]map[string]any, string, bool) {
	for _, rawLine := range subscriptionRuleLines(part) {
		kind, value, target, ok := parseClashRuleLine(rawLine)
		if !ok {
			continue
		}
		if passThroughGroups[target] {
			continue
		}
		outbound := singBoxOutboundTag(target)
		// PASS means "continue rule matching" in Mihomo and is not an
		// outbound in sing-box. Dropping the rule/member preserves that
		// behavior; mapping it to direct would silently bypass the proxy.
		if outbound == "" {
			continue
		}
		if kind == "MATCH" {
			return rules, outbound, true
		}
		rule := singBoxRouteRule(kind, value)
		if len(rule) == 0 {
			continue
		}
		// Explicit "action":"route" is the canonical sing-box rule form;
		// the bare-outbound shorthand still works but emits a deprecation
		// warning as the rule-action migration continues.
		rule["action"] = "route"
		rule["outbound"] = outbound
		rules = append(rules, rule)
	}
	return rules, finalOutbound, false
}

func parseClashRuleLine(rawLine string) (kind, value, target string, ok bool) {
	line := strings.TrimSpace(rawLine)
	line = strings.TrimPrefix(line, "- ")
	if line == "" || strings.HasPrefix(line, "#") || strings.Contains(line, "{{") {
		return "", "", "", false
	}
	parts := splitCSVLine(line)
	if len(parts) < 2 {
		return "", "", "", false
	}
	kind = strings.ToUpper(normalizeRulePart(parts[0]))
	if kind == "MATCH" {
		target = normalizeRulePart(parts[1])
		return kind, "", target, target != ""
	}
	value = normalizeRulePart(parts[1])
	// Share Mihomo's target selection (it skips trailing `no-resolve` / `src`
	// options case-insensitively) instead of keeping a second copy of the
	// option list: the two used to diverge, which compiled
	// `IP-CIDR,x,DIRECT,src` with the non-existent outbound "src".
	index := ruleOutboundTargetIndex(parts)
	if index < 0 {
		return kind, value, "", false
	}
	target = normalizeRulePart(parts[index])
	// Options sit after the target. `src` flips the rule to match the SOURCE
	// address (Mihomo's common.ParseParams -> WithIPCIDRSourceIP), i.e. the
	// SRC-* rule type; it is ignored by rule types that do not read it. Mihomo
	// compares options exactly (ParseParams: slices.Contains(params, "src")),
	// so `SRC` is not `src` there and must not be one here. Target selection
	// above still skips options case-insensitively, which does not change which
	// field is the target for any line whose options follow it (Mihomo reads
	// the target positionally, as the field after the value).
	for _, option := range parts[index+1:] {
		if normalizeRulePart(option) != "src" {
			continue
		}
		switch kind {
		case "IP-CIDR", "IP-CIDR6":
			kind = "SRC-IP-CIDR"
		case "GEOIP", "IP-ASN", "IP-SUFFIX":
			// Mihomo honours `src` here too, but sing-box has no source-side
			// equivalent (rule_sets match the destination). Renaming to the
			// SRC-* type routes the line through singBoxRouteRule's default
			// "unsupported, drop" path rather than silently matching the
			// destination instead.
			kind = "SRC-" + kind
		}
		break
	}
	return kind, value, target, value != "" && target != ""
}

func splitCSVLine(line string) []string {
	// encoding/csv cannot understand commas nested inside Clash logical-rule
	// parentheses. Split those at depth zero so an expression such as
	// AND,((NETWORK,UDP),(DST-PORT,443)),⚡ QUIC控制 remains three fields.
	if strings.ContainsAny(line, "()") {
		return splitTopLevelRuleFields(line)
	}
	// Without a quote there is nothing for the CSV reader to interpret, and
	// without a line break there is one record: the fields are the text between
	// the commas. The reader allocates a 4 KB buffer per call, which for the
	// shipped rule set was a quarter of a sing-box render's allocation.
	if line != "" && !strings.ContainsAny(line, "\"\r\n") {
		return strings.Split(line, ",")
	}
	r := csv.NewReader(strings.NewReader(line))
	r.FieldsPerRecord = -1
	parts, err := r.Read()
	if err == nil {
		return parts
	}
	if err != nil && err != io.EOF {
		return strings.Split(line, ",")
	}
	return parts
}

func splitTopLevelRuleFields(line string) []string {
	parts := []string{}
	for _, span := range ruleFieldSpans(line) {
		parts = append(parts, line[span[0]:span[1]])
	}
	return parts
}

func singBoxRouteRule(kind, value string) map[string]any {
	switch kind {
	case "AND":
		return singBoxAndRouteRule(value)
	case "NETWORK":
		// Clash NETWORK,tcp|udp → sing-box rule "network" field. Lets a rule
		// match purely by transport (e.g. route all UDP to the UDP-control
		// selector). sing-box wants lowercase "tcp"/"udp".
		net := strings.ToLower(strings.TrimSpace(value))
		if net != "tcp" && net != "udp" {
			return nil
		}
		return map[string]any{"network": net}
	case "DOMAIN":
		return map[string]any{"domain": []string{value}}
	case "DOMAIN-SUFFIX":
		return map[string]any{"domain_suffix": []string{value}}
	case "DOMAIN-KEYWORD":
		return map[string]any{"domain_keyword": []string{value}}
	case "IP-CIDR", "IP-CIDR6":
		return map[string]any{"ip_cidr": []string{value}}
	case "SRC-IP-CIDR", "SOURCE-IP-CIDR":
		return map[string]any{"source_ip_cidr": []string{value}}
	case "GEOSITE":
		// sing-box 1.8.0 deprecated the inline `geosite` key and 1.12.0
		// removed it; the migration is a remote rule_set reference whose
		// definition assembleSingBoxRuleSets emits. `geosite-<category>`
		// maps to SagerNet's sing-geosite .srs files. Attribute-filtered
		// categories (e.g. `microsoft@cn`) have no standalone .srs, so we
		// still drop those rather than emit a reference that 404s on
		// download.
		cat := strings.ToLower(strings.TrimSpace(value))
		if cat == "" || strings.Contains(cat, "@") {
			return nil
		}
		return map[string]any{"rule_set": []string{"geosite-" + cat}}
	case "GEOIP":
		// Same rule_set migration as GEOSITE; `geoip-<country>` maps to
		// SagerNet's sing-geoip .srs files. Restores IP-based CN routing
		// that the old silent-drop behavior lost on sing-box 1.12+.
		cc := strings.ToLower(strings.TrimSpace(value))
		if cc == "" {
			return nil
		}
		return map[string]any{"rule_set": []string{"geoip-" + cc}}
	case "PROCESS-NAME":
		return map[string]any{"process_name": []string{value}}
	case "DST-PORT":
		if before, after, isRange := strings.Cut(value, "-"); isRange {
			// sing-box port_range uses colon syntax ("8000:9000"), NOT Clash's
			// hyphen ("8000-9000") — emitting the hyphen made sing-box reject the
			// rule. Convert, and validate both bounds parse as ints.
			lo, hi := strings.TrimSpace(before), strings.TrimSpace(after)
			if _, e1 := strconv.Atoi(lo); e1 == nil {
				if _, e2 := strconv.Atoi(hi); e2 == nil {
					return map[string]any{"port_range": []string{lo + ":" + hi}}
				}
			}
			return nil
		}
		if port, err := strconv.Atoi(value); err == nil {
			return map[string]any{"port": []int{port}}
		}
	}
	return nil
}

func singBoxAndRouteRule(value string) map[string]any {
	value = strings.TrimSpace(value)
	if len(value) < 2 || value[0] != '(' || value[len(value)-1] != ')' {
		return nil
	}
	operands := splitTopLevelRuleFields(value[1 : len(value)-1])
	if len(operands) < 2 {
		return nil
	}
	result := map[string]any{}
	for _, operand := range operands {
		operand = strings.TrimSpace(operand)
		if len(operand) < 2 || operand[0] != '(' || operand[len(operand)-1] != ')' {
			return nil
		}
		fields := splitTopLevelRuleFields(operand[1 : len(operand)-1])
		if len(fields) != 2 {
			return nil
		}
		child := singBoxRouteRule(strings.ToUpper(normalizeRulePart(fields[0])), normalizeRulePart(fields[1]))
		if len(child) == 0 {
			return nil
		}
		for key, childValue := range child {
			if _, duplicate := result[key]; duplicate {
				return nil
			}
			result[key] = childValue
		}
	}
	return result
}

func singBoxOutboundTag(target string) string {
	switch target {
	case "DIRECT":
		return "direct"
	case "REJECT", "REJECT-DROP":
		return "block"
	case "PASS":
		return ""
	default:
		return target
	}
}

const (
	singGeositeRuleSetBase = "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/"
	singGeoipRuleSetBase   = "https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/"
)

// assembleSingBoxRuleSets fills the `{{ rule_sets }}` placeholder with the
// route.rule_set definitions the config needs. It collects every rule_set tag
// referenced anywhere in the body — both the template's dns.rules split and the
// route rules emitted from GEOSITE/GEOIP — so definitions stay in lockstep with
// whatever is actually referenced, with no hardcoded category list to drift.
func assembleSingBoxRuleSets(body, downloadDetour string) (string, error) {
	// Empty the rule_set array first so the body parses as JSON, then collect
	// references and emit the real definitions.
	probe := substituteBlockPlaceholders(body, map[string]string{"rule_sets": "[]"})
	tags, err := collectSingBoxRuleSetRefs(probe)
	if err != nil {
		return "", err
	}
	defsJSON, err := marshalJSONBlock(buildSingBoxRuleSetDefs(tags, downloadDetour))
	if err != nil {
		return "", err
	}
	return substituteBlockPlaceholders(body, map[string]string{"rule_sets": defsJSON}), nil
}

// collectSingBoxRuleSetRefs walks the parsed config and returns the sorted,
// deduped set of tags referenced by `rule_set: [...]` fields. The route-level
// rule_set DEFINITION array holds objects (not strings) under the same key, so
// it is naturally skipped — only string references are collected.
func collectSingBoxRuleSetRefs(jsonStr string) ([]string, error) {
	var root any
	if err := json.Unmarshal([]byte(jsonStr), &root); err != nil {
		return nil, err
	}
	set := map[string]bool{}
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			for k, val := range t {
				if k == "rule_set" {
					if arr, ok := val.([]any); ok {
						for _, e := range arr {
							if s, ok := e.(string); ok {
								set[s] = true
							}
						}
					}
				}
				walk(val)
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(root)
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out, nil
}

// buildSingBoxRuleSetDefs turns rule_set tags into remote rule_set definitions.
// `geosite-*` / `geoip-*` tags resolve to SagerNet's compiled .srs files;
// unknown prefixes are skipped (no URL to point at). download_detour routes the
// .srs download through the proxy so it works from behind the GFW. We use
// download_detour (not the newer http_client.detour) because the current STABLE
// line is 1.13.x — http_client only exists in 1.14-alpha, and sing-box's strict
// DisallowUnknownFields parser would make it a FATAL load error on stable.
// download_detour stays valid through 1.15 (deprecated in 1.14, removed in 1.16).
func buildSingBoxRuleSetDefs(tags []string, downloadDetour string) []map[string]any {
	sorted := append([]string(nil), tags...)
	sort.Strings(sorted)
	out := make([]map[string]any, 0, len(sorted))
	for _, tag := range sorted {
		var srcURL string
		switch {
		case strings.HasPrefix(tag, "geosite-"):
			srcURL = singGeositeRuleSetBase + tag + ".srs"
		case strings.HasPrefix(tag, "geoip-"):
			srcURL = singGeoipRuleSetBase + tag + ".srs"
		default:
			continue
		}
		out = append(out, map[string]any{
			"tag":             tag,
			"type":            "remote",
			"format":          "binary",
			"url":             srcURL,
			"download_detour": downloadDetour,
			"update_interval": "1d",
		})
	}
	return out
}

// singBoxRuleSetDetour picks the outbound used to download remote rule_sets:
// the ruleset's primary proxy group (first non-empty entry of the declared
// proxy-group order), falling back to the conventional main selector. It must
// name a real selectable proxy outbound so the .srs download reaches GitHub.
func singBoxRuleSetDetour(proxyGroupOrder []string) string {
	for _, g := range proxyGroupOrder {
		if strings.TrimSpace(g) != "" {
			return g
		}
	}
	return "🚀 节点选择"
}

// A configured group may no longer depend on the canonical node selector.
// Downloads must use an emitted outbound rather than resurrecting that selector
// (and all its lines) solely to satisfy a stale preferred order or default name.
func singBoxAvailableRuleSetDetour(order []string, outbounds []map[string]any) string {
	preferred := singBoxRuleSetDetour(order)
	for _, outbound := range outbounds {
		if outbound["tag"] == preferred {
			return preferred
		}
	}
	for _, outbound := range outbounds {
		if outbound["type"] == "selector" || outbound["type"] == "urltest" {
			name, _ := outbound["tag"].(string)
			return name
		}
	}
	return "direct"
}

func marshalJSONBlock(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func marshalJSONString(v string) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func mergePlaceholders(base map[string]string, extra map[string]string) map[string]string {
	out := make(map[string]string, len(base))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}
