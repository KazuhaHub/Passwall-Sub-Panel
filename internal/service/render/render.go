// Package render is the subscription rendering pipeline. It composes
// per-protocol Clash proxy blocks, applies a group's layout, expands
// node-ref placeholders inside the template, and emits the final YAML
// body plus the Subscription-Userinfo header.
package render

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
	"gopkg.in/yaml.v3"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/log"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/panelpath"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/paneltz"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/xraycompat"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

// GroupResolver is the subset of group.Service the renderer needs. Declared
// here as an interface so the render package never imports group and stays
// trivially testable. It returns the group's nodes with the relay and VLESS
// route lines the group may not see already removed (ADR 0041); the renderer
// has no way to ask for the unnarrowed set.
type GroupResolver interface {
	SubscriptionNodesFor(ctx context.Context, g *domain.Group) ([]*domain.Node, error)
}

type Service struct {
	repos    ports.Repos
	pool     ports.XUIPool
	groupSvc GroupResolver
	// cache backs RenderForUserCached (the /sub polling path); now is its clock
	// seam (defaults to time.Now, overridable in tests).
	cache *renderCache
	now   func() time.Time
	// flights merges concurrent cache-miss renders of one (user, client type,
	// cache version); renderSem caps renders running at once across all keys.
	// renderFn is the test seam for the render itself (nil → RenderForUser).
	flights   singleflight.Group
	renderSem chan struct{}
	// previewSem and previewBuckets bound the interactive personal-rules
	// previews (see preview_limit.go); nil in a Service built without New.
	previewSem     chan struct{}
	previewBuckets *previewBuckets
	degradeLog     func(msg string, args ...any)
	// stageHook / bodyFault are test seams: the first sees "load" once and "body" per body run; the second makes a body run fail.
	stageHook    func(stage string)
	bodyFault    func(u *domain.User) error
	degraded     *degradeBook
	degradedOnce sync.Once
	renderFn     func(context.Context, *domain.User, domain.ClientType) (*Output, error)
	// ruleBlocks and singBoxRuleBlocks keep the shared rule text analysed across
	// renders (see ruleBlock, singBoxRuleBlock). ruleBlockCompared is a test
	// seam: it observes each comparison of a reduced assembly with the full one.
	ruleBlocks        ruleBlockCache[ruleBlock]
	singBoxRuleBlocks ruleBlockCache[singBoxRuleBlock]
	ruleBlockCompared func(same bool)
	// fullPipelineOnly turns the reduced assemblies off: every render takes the
	// full pipeline, as before they existed. See SetFullPipelineOnly.
	fullPipelineOnly bool
}

// SetFullPipelineOnly makes every render take the full pipeline. It is the
// operator's way back without a release (PSP_RENDER_FULL_PIPELINE=1, wired in
// app.Build): the reduced assemblies fall back on their own wherever they see
// a reason to, but a wrong document they do not see would otherwise be served
// until the next periodic comparison. Call it before the first render.
func (s *Service) SetFullPipelineOnly(on bool) { s.fullPipelineOnly = on }

func New(repos ports.Repos, pool ports.XUIPool, groupSvc GroupResolver) *Service {
	return &Service{
		repos:          repos,
		pool:           pool,
		groupSvc:       groupSvc,
		cache:          newRenderCache(subRenderCacheTTL),
		now:            time.Now,
		renderSem:      make(chan struct{}, renderSlots()),
		previewSem:     make(chan struct{}, previewSlots(renderSlots())),
		previewBuckets: newPreviewBuckets(),
	}
}

// Output bundles the rendered body with the headers the HTTP layer should set.
type Output struct {
	Body []byte
	// ETag is the weak validator of Body, set by RenderForUserCached so the
	// handler need not hash the body per request. Empty on uncached renders.
	ETag        string
	ContentType string
	Headers     map[string]string
}

// renderSettingsDefaults keeps preview and subscription fallback values equal.
func renderSettingsDefaults() ports.UISettings {
	return ports.UISettings{
		SiteTitle:   "Kazuha Hub Passwall",
		LogoURL:     "/images/logo-title-circle.png",
		LogoURLDark: "/images/logo-title-circle-darkmode.png",
	}
}

// loadRenderSettings resolves settings once for each subscription request.
func (s *Service) loadRenderSettings(ctx context.Context, u *domain.User) ports.UISettings {
	defaults := renderSettingsDefaults()
	// Per-user effective (global ⊕ this user's group overrides): the
	// subscription-policy fields rendered into the document — update-interval
	// header, profile-name template, region-flag prefix — are group-scoped.
	// Falls back to the global repo when ScopedSettings isn't wired (unit tests
	// that construct a bare Repos); with no overrides the two are identical.
	if s.repos.ScopedSettings != nil && u != nil {
		if st, err := s.repos.ScopedSettings.LoadForUser(ctx, u, defaults); err == nil {
			return st
		}
	}
	st, _ := s.repos.Settings.Load(ctx, defaults)
	return st
}

// RenderForUser produces the subscription document for u.
//
//	┌── 1. load default template for ct
//	├── 2. resolve user group → matched nodes
//	├── 3. apply group.Layout (sort + insert separators)
//	├── 4. fetch each inbound, emit per-protocol Clash proxy block
//	├── 5. substitute {{ proxies }} / {{ proxy_groups }} / {{ rules_common }} / {{ rules_personal }}
//	├── 6. expand @all / @region / @tag inside proxy-groups
//	└── 7. set Subscription-Userinfo header from traffic + expire
func (s *Service) RenderForUser(ctx context.Context, u *domain.User, ct domain.ClientType) (*Output, error) {
	return s.renderForContext(ctx, u, ct, nil)
}

// previewContext is internal only: subscription callers cannot opt out of
// personal credential publication gates.
type previewContext struct {
	ruleSets []*domain.RuleSet
	template *domain.Template
	// explain brackets every rule source (personal rules and each shared
	// segment) with marker rules so ExplainRoute can tell, in the finished
	// document, which source every rule came from. See explain.go.
	explain     bool
	nonce       string        // names this call's marker rules
	unconfirmed int           // filled by renderForContext when explain is set
	segments    []ruleSegment // filled by renderForContext when explain is set
	// personalOffset is how many lines of generated rules the render put in
	// front of the user's personal text (filled by renderForContext). A
	// RuleTextError's Line counts from the start of that combined text; the
	// personal-rules check subtracts this to point at the user's own line.
	personalOffset int
	// degrade makes this preview drop what /sub would drop instead of failing
	// (the portal's context, which reports it); degradation is what was dropped.
	degrade     bool
	degradation *PersonalDegradation
}

// renderForContext renders one subscription. A subscription render (and the
// portal's context preview, which asks what /sub would drop) degrades instead of
// failing when the user's personal rules are what broke: see personal_degrade.go.
// Every other preview reports the failure as it is.
func (s *Service) renderForContext(ctx context.Context, u *domain.User, ct domain.ClientType, preview *previewContext) (*Output, error) {
	if ct == "" {
		ct = domain.ClientMihomo
	}
	if (preview != nil && !preview.degrade) || strings.TrimSpace(u.PersonalRules) == "" || ct == domain.ClientURIList {
		return s.renderOnce(ctx, u, ct, preview, nil)
	}
	deg := newPersonalDegradation(string(ct))
	attempt := u
	// A render that began before the user's rules changed must not write what it
	// found back after that change cleared it: see noteDegradation.
	version := s.cacheVersion()
	// Text that is not YAML has no line to blame, and would fail the template
	// probe before any rule is prepared: leave all of it out.
	if te := personalYAMLError(u.PersonalRules); te != nil {
		deg.All, deg.AllCode = true, te.Code
		attempt = withPersonal(u, "")
	}
	// renderOnce leaves out whatever of the personal rules cannot be used, and
	// retries only its body stage when nothing says which line it was.
	out, err := s.renderOnce(ctx, attempt, ct, preview, deg)
	if err == nil {
		if preview != nil {
			preview.degradation = &deg.PersonalDegradation
		} else {
			s.noteDegradation(u.ID, string(ct), &deg.PersonalDegradation, version)
		}
	}
	return out, err
}

func (s *Service) renderOnce(ctx context.Context, u *domain.User, ct domain.ClientType, preview *previewContext, deg *personalDegradation) (*Output, error) {
	if s.stageHook != nil {
		s.stageHook("load")
	}
	var st ports.UISettings
	if preview == nil {
		st = s.loadRenderSettings(ctx, u)
	} else {
		var err error
		if s.repos.ScopedSettings != nil {
			st, err = s.repos.ScopedSettings.LoadForGroup(ctx, u.GroupID, renderSettingsDefaults())
		} else {
			st, err = s.repos.Settings.Load(ctx, renderSettingsDefaults())
		}
		if err != nil {
			return nil, err
		}
	}
	g, err := s.repos.Group.GetByID(ctx, u.GroupID)
	if err != nil {
		return nil, fmt.Errorf("load group: %w", err)
	}
	nodes, err := s.groupSvc.SubscriptionNodesFor(ctx, g)
	if err != nil {
		return nil, fmt.Errorf("resolve nodes: %w", err)
	}

	// Separators are loaded fresh per-render; the table is small (single-
	// digit rows in practice) so we don't memoize, and a stale list would
	// make a freshly-added separator invisible until restart. Visibility
	// is decided by SeparatorEntry.VisibleForNodes — global separators
	// always pass; node-bound ones pass when this group's node set
	// intersects their NodeIDs.
	groupNodeIDs := make([]int64, len(nodes))
	for i, n := range nodes {
		groupNodeIDs[i] = n.ID
	}
	separators, err := s.resolveSeparators(ctx, groupNodeIDs)
	if err != nil {
		return nil, fmt.Errorf("resolve separators: %w", err)
	}

	items := applyLayout(nodes, separators, g.Layout)
	// Expand each node into its direct entry + one entry per enabled relay
	// BEFORE the flag prefix, so each entry is
	// flagged by its own Region (ADR 0040). Lines the group may not see were
	// already removed by SubscriptionNodesFor (ADR 0041).
	items = expandRelays(items)
	// The subscriber's address-family preference (user > group > global; the
	// settings loaded above are already group-over-global) turns each direct
	// entry into its IPv4 / IPv6 spelling(s). Before placeLines so a variant
	// stays where its direct entry was, and before the flag prefix so both
	// variants carry the same flag (ADR 0045).
	items = expandAddressFamilies(items, domain.ResolveAddressFamily(u.SubAddressFamily, st.SubAddressFamily))
	// Lines an administrator dragged elsewhere move to their stored place; with
	// none stored this is a no-op (see placeLines).
	items = placeLines(items)
	applyFactorPlaceholder(items)
	if ct == domain.ClientURIList {
		applyLegacyLineNames(items)
	}
	var applied appliedCredentials
	if preview == nil {
		applied = s.appliedClientCredentialsByNode(ctx, u)
	}
	if st.SubRegionFlagPrefix {
		applyRegionFlagPrefix(items)
	}

	// URI list path is template-free — V2rayN / Passwall / Shadowrocket
	// only consume nodes and do their own local routing. Short-circuit
	// BEFORE Template.GetDefault so a missing uri-list template (which
	// is the seeded default — only mihomo + sing-box templates ship)
	// doesn't propagate ErrNotFound up to the sub handler and produce
	// a misleading 404 to UAs that match a uri-list rule.
	if ct == domain.ClientURIList {
		return s.renderURIListWithCredentials(ctx, u, items, st, applied)
	}

	var tpl *domain.Template
	if preview == nil {
		tpl, err = s.repos.Template.GetDefault(ctx, ct)
	} else {
		tpl = preview.template
	}
	if err != nil {
		return nil, fmt.Errorf("load template: %w", err)
	}
	var overrides []*domain.RuleSet
	if preview != nil {
		overrides = preview.ruleSets
	}
	bundle, err := s.resolveRuleBundle(ctx, tpl, st, ct, overrides...)
	if err != nil {
		return nil, fmt.Errorf("resolve rules: %w", err)
	}
	if len(bundle.ProxyGroupOrder) == 0 {
		bundle.ProxyGroupOrder = tpl.ProxyGroupOrder
	}
	// Everything above came from the database and is loaded once. What follows
	// builds the body from it, and is what runs again, without the personal
	// rules, when nothing says which of them broke it.
	hasPersonal := strings.TrimSpace(u.PersonalRules) != ""
	baseItems := items
	run := func(u *domain.User, deg *personalDegradation) (*Output, error) {
		if s.stageHook != nil {
			s.stageHook("body")
		}
		if s.bodyFault != nil {
			if err := s.bodyFault(u); err != nil {
				return nil, err
			}
		}
		items := baseItems
		var err error
		// DIRECT rules for the addresses this user's entries dial go ahead of the
		// personal rules. They ride in the personal slot rather than in the shared
		// rules: they differ per node set, and the shared rule text is the key the
		// analysed rule blocks are cached under (ruleBlockCache), which would
		// otherwise churn with every group.
		// The one place the user's text is read for rendering: everything below (the
		// node-rule join, the explain markers, the template probe, both clients)
		// sees it dedented, and the stored text is untouched.
		if d := dedentPersonalRules(u.PersonalRules); d != u.PersonalRules {
			dedented := *u
			dedented.PersonalRules = d
			u = &dedented
		}
		var nodeRules string
		if bundle.DirectNodeAddresses {
			nodeRules = strings.Join(nodeAddressDirectRules(items), "\n")
		}
		switch {
		case preview != nil && preview.explain:
			segments := bundle.Segments
			marked := *u
			marked.PersonalRules = explainMarkPersonal(preview.nonce, u.PersonalRules)
			if nodeRules != "" {
				// Marker index 1 is the generated node rules; the rule sets follow.
				segments = append([]ruleSegment{{Kind: ruleSourceNodeAddresses, Content: nodeRules}}, segments...)
				marked.PersonalRules = explainMarkSegment(preview.nonce, 1, nodeRules) + "\n" + marked.PersonalRules
				bundle.SharedRules = explainMarkSegmentsFrom(preview.nonce, bundle.Segments, 2)
			} else {
				bundle.SharedRules = explainMarkSegments(preview.nonce, bundle.Segments)
			}
			preview.segments = segments
			u = &marked
		case nodeRules != "":
			withNodes := *u
			withNodes.PersonalRules = nodeRules
			if preview != nil {
				preview.personalOffset = strings.Count(nodeRules, "\n") + 1
			}
			if deg != nil {
				deg.offset = strings.Count(nodeRules, "\n") + 1
			}
			if personal := strings.TrimRight(u.PersonalRules, "\n"); strings.TrimSpace(personal) != "" {
				withNodes.PersonalRules += "\n" + personal
			}
			u = &withNodes
		}
		lineNames, internalItems := newLineNameCatalog(items, st.SubRegionFlagPrefix, nodes)
		items = internalItems
		if ct == domain.ClientSingBox {
			return s.renderSingBox(ctx, u, tpl, items, bundle.SharedRules, bundle.ProxyGroupOrder, bundle.ProxyGroupMembers, bundle.ProxyGroupOptions, st, lineNames, applied, preview != nil, deg)
		}
		if preview != nil && preview.explain {
			preview.unconfirmed = s.explainUnconfirmedLines(ctx, u, items)
		}
		proxies := s.buildProxiesForContext(ctx, u, items, st, preview != nil, applied)
		generatedLines := emittedProxyNames(proxies, "name")
		items = emittedRenderItems(items, generatedLines)
		lineOrigin := markGeneratedLines(proxies, "name", generatedLines)
		lineNames.origin = lineOrigin
		proxies, err = appendMihomoRematchOutbounds(proxies, bundle.RematchOutbounds)
		if err != nil {
			return nil, err
		}
		proxiesYAML, err := yaml.Marshal(proxies)
		if err != nil {
			return nil, fmt.Errorf("marshal proxies: %w", err)
		}
		in := &mihomoBodyInput{
			template: tpl, user: u, bundle: bundle, items: items,
			proxiesYAML: string(proxiesYAML), lineNames: lineNames, generatedLines: generatedLines, lineOrigin: lineOrigin,
			placeholders: s.profilePlaceholders(u, st), degraded: deg,
		}
		var body string
		if preview != nil {
			// A preview renders a draft once, and an explanation marks every rule
			// with a per-request nonce: neither has rule text worth keeping analysed.
			body, err = in.full()
		} else {
			body, err = s.mihomoBody(in)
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
			"Content-Type":            "text/yaml; charset=utf-8",
			"Profile-Update-Interval": strconv.Itoa(updateInterval),
			"Content-Disposition":     `attachment; filename*=UTF-8''` + encodedName,
			"Profile-Title":           profileName,
		}
		if preview == nil {
			if info := s.buildSubInfo(ctx, u); info != "" {
				headers["Subscription-Userinfo"] = info
			}
		}

		return &Output{
			Body:        []byte(body),
			ContentType: "text/yaml; charset=utf-8",
			Headers:     headers,
		}, nil
	}
	out, err := run(u, deg)
	var te *RuleTextError
	siteError := errors.As(err, &te) && !te.Personal
	if err != nil && deg != nil && !deg.All && hasPersonal && !siteError && ctx.Err() == nil {
		// The subscription is the main service: try once without the personal
		// rules. If that fails too the cause is not theirs, and the first error
		// is the one reported.
		fresh := newPersonalDegradation(deg.client)
		if out2, err2 := run(withPersonal(u, ""), fresh); err2 == nil {
			fresh.All, fresh.AllCode = true, RuleErrOther
			*deg = *fresh
			return out2, nil
		}
	}
	return out, err
}

// resolveSeparators returns the separators that should appear when the
// group being rendered contains the supplied node IDs. Backed by the
// SeparatorRepo.ListEnabled hot path (returns enabled rows in sort_order);
// we then filter via SeparatorEntry.VisibleForNodes:
//   - global separators always pass
//   - node-bound separators pass when groupNodeIDs intersects their NodeIDs
//
// Returns nil (not an error) when the repo isn't wired — tests that
// construct Service without a SeparatorRepo still work.
func (s *Service) resolveSeparators(ctx context.Context, groupNodeIDs []int64) ([]*domain.SeparatorEntry, error) {
	if s.repos.Separator == nil {
		return nil, nil
	}
	all, err := s.repos.Separator.ListEnabled(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*domain.SeparatorEntry, 0, len(all))
	for _, e := range all {
		if e.VisibleForNodes(groupNodeIDs) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (s *Service) profilePlaceholders(u *domain.User, st ports.UISettings) map[string]string {
	if st.SiteTitle == "" {
		st.SiteTitle = "Kazuha Hub Passwall"
	}
	if st.LogoURL == "" {
		st.LogoURL = "/images/logo-title-circle.png"
	}
	if st.LogoURLDark == "" {
		st.LogoURLDark = st.LogoURL
	}
	base := panelpath.PanelBase(strings.TrimRight(st.SubBaseURL, "/"), st.PanelPath)
	logo := absoluteURL(base, st.LogoURL)
	logoDark := absoluteURL(base, st.LogoURLDark)
	displayName := u.DisplayName
	if displayName == "" {
		displayName = u.UPN
	}
	expireAt := "permanent"
	if u.ExpireAt != nil {
		expireAt = u.ExpireAt.Format("2006-01-02 15:04")
	}
	return map[string]string{
		"site_title":    st.SiteTitle,
		"logo_url":      logo,
		"logo_url_dark": logoDark,
		"generated_at":  time.Now().Format("2006-01-02 15:04:05"),
		"upn":           u.UPN,
		"display_name":  displayName,
		"expire_at":     expireAt,
	}
}

func absoluteURL(base, raw string) string {
	if raw == "" || strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") || strings.HasPrefix(raw, "data:") {
		return raw
	}
	if base == "" {
		return raw
	}
	if strings.HasPrefix(raw, "/") {
		return base + raw
	}
	return base + "/" + raw
}

func (s *Service) buildProxies(ctx context.Context, u *domain.User, items []renderItem, st ports.UISettings) []map[string]any {
	return s.buildProxiesForContext(ctx, u, items, st, false, s.appliedClientCredentialsByNode(ctx, u))
}

func (s *Service) buildProxiesForContext(ctx context.Context, u *domain.User, items []renderItem, st ports.UISettings, preview bool, appliedCredentials appliedCredentials) []map[string]any {
	// Pre-resolve EmailRules once per render. ClientEmail is per-(user,
	// node), so the rules can be reused across the loop.
	emailRules := domain.EmailRules{Domain: st.EmailDomain}
	nativePanels := s.nativePanelIDs(ctx, items)

	// Captured nodes render from the local snapshot (zero 3X-UI calls), so a
	// subscription still renders while 3X-UI is unreachable; un-captured nodes
	// (transition window) batch into one ListInbounds per panel. See
	// resolveInbounds.
	inboundByNode := s.resolveInbounds(ctx, items, st)
	mlkemFirstRealityByPanel := s.mlkemFirstRealityPanels(ctx, items, inboundByNode)

	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		if it.isSeparator {
			out = append(out, emitSeparator(it.name))
			continue
		}
		inb := inboundByNode[it.listener().ID]
		if inb == nil {
			log.Warn("render: skip node, inbound config unavailable (no local snapshot and live fetch failed)",
				"node_id", it.node.ID, "panel_id", it.node.PanelID, "inbound_id", it.node.InboundID)
			continue
		}
		// A preview skips this gate; ExplainRoute reports the difference as the
		// unconfirmed_lines warning (explainUnconfirmedLines).
		if _, native := nativePanels[it.listener().PanelID]; native && !preview {
			if _, applied := credentialFor(appliedCredentials, it); !applied {
				log.Warn("render: skip native node until client credentials are confirmed applied",
					"node_id", it.node.ID, "panel_id", it.node.PanelID, "user_id", u.ID)
				continue
			}
		}
		renderUser, userEmail, appliedPassword := renderIdentityForNode(u, it, emailRules, appliedCredentials)
		block, err := emitProxy(it.name, it.listener(), renderUser, inb, userEmail, appliedPassword, it.relay, it.family,
			mlkemFirstRealityByPanel[it.listener().PanelID])
		if err != nil {
			log.Warn("render: skip node, emit failed", "node_id", it.node.ID, "err", err)
			continue
		}
		if block == nil {
			log.Warn("render: skip node, unsupported protocol",
				"node_id", it.node.ID, "protocol", inb.Protocol)
			continue
		}
		out = append(out, block)
	}
	// Fall back to a sentinel when the loop produced nothing (no nodes
	// matched the group, every inbound fetch failed, every protocol was
	// unsupported, …). Without this the rendered template's "proxies:"
	// key serializes to "[]", which CMfA rejects with "profile does not
	// contain `proxies` or `proxy-providers`". See sentinel.go.
	if len(out) == 0 {
		log.Warn("render: no usable proxies, injecting sentinel",
			"user_id", u.ID, "items_considered", len(items))
	}
	return withSentinelIfEmpty(out)
}

// nativePanelIDs resolves the panels whose data plane is managed by Passwall
// Node. Unlike legacy panel adapters, a native node has no independently
// provisioned fallback credential: until its roster receipt confirms this
// user's attachment, rendering user.UUID would publish an identity the node
// has never accepted. Panel lookup is local DB I/O and deduplicated per render.
func (s *Service) nativePanelIDs(ctx context.Context, items []renderItem) map[int64]struct{} {
	result := make(map[int64]struct{})
	if s.repos.XUIPanel == nil {
		return result
	}
	wanted := make(map[int64]struct{})
	for _, item := range items {
		if !item.isSeparator && item.node != nil {
			wanted[item.listener().PanelID] = struct{}{}
		}
	}
	for panelID := range wanted {
		panel, err := s.repos.XUIPanel.GetByID(ctx, panelID)
		if err != nil {
			log.Warn("render: cannot resolve panel kind for credential convergence gate",
				"panel_id", panelID, "err", err)
			continue
		}
		if domain.NormalizePanelKind(panel.Kind) == domain.PanelKindPSP {
			result[panelID] = struct{}{}
		}
	}
	return result
}

// mlkemFirstRealityPanels resolves only panels that contribute a REALITY
// outbound to this render. Mihomo uses the result to opt in to ML-KEM; sing-box
// uses it to omit a known-incompatible outbound. The version snapshot is
// refreshed by the existing boot/manual/post-upgrade probes, so subscription
// generation stays local and does not turn into a live panel call. Unknown
// versions preserve the legacy output instead of guessing a release.
func (s *Service) mlkemFirstRealityPanels(ctx context.Context, items []renderItem, inbounds map[int64]*ports.Inbound) map[int64]bool {
	if s.repos.XUIPanel == nil {
		return nil
	}
	wanted := make(map[int64]struct{})
	for _, item := range items {
		if item.isSeparator || item.node == nil {
			continue
		}
		inbound := inbounds[item.listener().ID]
		if inbound == nil {
			continue
		}
		if !inboundUsesReality(inbound) {
			continue
		}
		wanted[item.listener().PanelID] = struct{}{}
	}
	result := make(map[int64]bool, len(wanted))
	for panelID := range wanted {
		panel, err := s.repos.XUIPanel.GetByID(ctx, panelID)
		if err != nil {
			log.Warn("render: cannot resolve Xray version for REALITY client compatibility",
				"panel_id", panelID, "err", err)
			continue
		}
		result[panelID] = xraycompat.MihomoNeedsMLKEM(panel.XrayVersion)
	}
	return result
}

type appliedClientCredential struct {
	Email    string
	UUID     string
	Password string
}

// appliedCredentials maps each line to the credential snapshot the backend
// has confirmed for that line's client (ADR 0043).
type appliedCredentials = map[domain.LineKey]appliedClientCredential

// appliedClientCredentialsByNode resolves the credential snapshot the backend
// has actually confirmed for each of the user's lines. PSPClient contains
// desired credentials and may already have advanced to a new rotation; reading
// it here would let a subscription publish the new credential before the node
// can accept it. A legacy row (no line) still attached to several nodes is the
// direct line of each.
func (s *Service) appliedClientCredentialsByNode(ctx context.Context, u *domain.User) appliedCredentials {
	if u == nil || s.repos.PSPClient == nil {
		return nil
	}
	clients, err := s.repos.PSPClient.ListByUser(ctx, u.ID)
	if err != nil {
		log.Warn("render: list PSP clients for email resolution", "user_id", u.ID, "err", err)
		return nil
	}
	out := make(appliedCredentials)
	tunnelListeners := map[int64]*domain.Node{}
	for _, client := range clients {
		if client == nil {
			continue
		}
		attachments, err := s.repos.PSPClient.ListInbounds(ctx, client.ID)
		if err != nil {
			log.Warn("render: list PSP client attachments for email resolution", "client_id", client.ID, "err", err)
			continue
		}
		line, hasLine := client.Line()
		for _, attachment := range attachments {
			// The current convergence state may already be pending/rejected for
			// a newer desired roster. Keep serving the last confirmed snapshot;
			// replacing it with current desired credentials would bypass the
			// version gate precisely while the newer apply is outstanding.
			if attachment.AppliedUUID == "" && attachment.AppliedPassword == "" {
				continue
			}
			// A row converted at upgrade keeps its old attachments until its
			// resync narrows it to its own line: until then it is the direct
			// line of every node it is attached to.
			key := domain.DirectLine(attachment.NodeID)
			if hasLine && attachment.NodeID == line.NodeID {
				key = line
			} else if hasLine && !line.IsDirect() && s.isTunnelListenerOf(ctx, attachment.NodeID, line, tunnelListeners) {
				// A tunnel line's client is attached to the line's own listener
				// on the entry server, not to its landing node.
				key = line
			}
			out[key] = appliedClientCredential{
				Email: attachment.AppliedEmail, UUID: attachment.AppliedUUID,
				Password: attachment.AppliedPassword,
			}
		}
	}
	return out
}

// isTunnelListenerOf reports whether the node is the hidden listener of the
// tunnel-mode line. Lookups are cached for one resolution.
func (s *Service) isTunnelListenerOf(ctx context.Context, nodeID int64, line domain.LineKey, cache map[int64]*domain.Node) bool {
	if s.repos.Node == nil {
		return false
	}
	node, seen := cache[nodeID]
	if !seen {
		var err error
		if node, err = s.repos.Node.GetByID(ctx, nodeID); err != nil {
			node = nil
		}
		cache[nodeID] = node
	}
	return node != nil && node.ParentNodeID == line.NodeID && node.ParentLineID == line.LineID
}

// credentialFor is the applied credential an entry renders with: its own
// line's, and nothing else. A relay line whose own identity is not applied yet
// is not published, because the landing refuses the direct identity when it
// arrives through a relay's source (ADR 0044): borrowing it would hand out a
// line that does not connect, and where the guard cannot run it would bill the
// traffic at the wrong line's factor.
func credentialFor(applied appliedCredentials, it renderItem) (appliedClientCredential, bool) {
	c, ok := applied[domain.LineKey{NodeID: it.node.ID, LineID: it.lineID()}]
	return c, ok
}

// renderIdentityForNode freezes subscription credentials at the last applied
// roster version. UUID is the source for every currently rendered credential;
// Password is retained in the snapshot as the exact server-side value for
// future independently-rotatable password fields.
func renderIdentityForNode(u *domain.User, it renderItem, rules domain.EmailRules, applied appliedCredentials) (*domain.User, string, string) {
	nodeID := it.node.ID
	credential, ok := credentialFor(applied, it)
	if !ok {
		return u, u.ClientEmail(nodeID, rules), ""
	}
	copy := *u
	copy.UUID = credential.UUID
	email := credential.Email
	if email == "" {
		email = u.ClientEmail(nodeID, rules)
	}
	return &copy, email, credential.Password
}

// prefetchInboundsForRender pulls every inbound the proxy-block builder
// will need in one ListInboundsSlim call per panel, then returns a node→
// inbound map. This collapses the previous "fetchInbound on every node"
// N+1 pattern: for a 10-node user spread across 2 panels, render now
// makes 2 list calls instead of 10 GetInbound calls. Slim is sufficient
// because the renderer reads only inbound-level config (protocol/port/
// settings root keys/streamSettings) — per-user credentials derive from
// the user's UUID, never from settings.clients[]. Failures (panel
// unreachable, inbound deleted server-side) leave the affected entries
// absent from the map; the caller logs and skips them, matching the prior
// fall-through behaviour.
func (s *Service) prefetchInboundsForRender(ctx context.Context, items []renderItem, st ports.UISettings) map[int64]*ports.Inbound {
	// Bucket node IDs by their owning panel so each panel is touched once.
	panelInboundIDs := map[int64]map[int]struct{}{}
	for _, it := range items {
		if it.isSeparator || it.node == nil {
			continue
		}
		ids, ok := panelInboundIDs[it.listener().PanelID]
		if !ok {
			ids = map[int]struct{}{}
			panelInboundIDs[it.listener().PanelID] = ids
		}
		ids[it.listener().InboundID] = struct{}{}
	}
	if len(panelInboundIDs) == 0 {
		return nil
	}

	// One ListInbounds per panel. Errors degrade gracefully — affected
	// inbounds just don't appear in the result, and the caller treats
	// "missing" as "skip this node + warn", same as the old fetchInbound
	// failure path.
	type panelResult struct {
		panelID     int64
		byInboundID map[int]*ports.Inbound
		err         error
	}
	// Bound the per-render fan-out with the same semaphore size every
	// other panel-touching loop uses. MaxPanelConcurrency is read from
	// the per-request UISettings handed in by RenderForUser (loaded
	// once at the top of the request — see loadRenderSettings). /sub
	// is the only public endpoint, so a coordinated polling fleet
	// could otherwise pile up N concurrent ListInbounds against 3X-UI
	// per render; the cap matches the background loops' established
	// load ceiling.
	maxConcurrency := paneltz.ResolveMaxPanelConcurrency(st.MaxPanelConcurrency)
	sem := make(chan struct{}, maxConcurrency)
	resultsCh := make(chan panelResult, len(panelInboundIDs))
	for pid := range panelInboundIDs {
		// Acquire the semaphore BEFORE launching the goroutine so the
		// goroutine count itself is bounded — pre-fix the loop would
		// spawn all N goroutines (one per panel), each then blocking on
		// `sem <- struct{}{}` inside. With many panels that wastes
		// goroutine allocations + channel-send wakeups before any work
		// can actually run.
		sem <- struct{}{}
		go func(p int64) {
			// The receiver below is counter-based (waits for exactly
			// len(panelInboundIDs) sends), so EVERY exit path of this
			// goroutine must send exactly one panelResult — otherwise
			// /sub deadlocks. defer the send so even a recovered panic
			// inside pool.Get / ListInbounds still produces a result.
			result := panelResult{panelID: p, err: fmt.Errorf("render: prefetch goroutine exited unexpectedly")}
			defer func() {
				if r := recover(); r != nil {
					result = panelResult{panelID: p, err: fmt.Errorf("render: prefetch panic: %v", r)}
				}
				<-sem
				resultsCh <- result
			}()
			c, err := s.pool.Get(p)
			if err != nil {
				result = panelResult{panelID: p, err: err}
				return
			}
			list, lerr := c.ListInboundsSlim(ctx)
			if lerr != nil {
				result = panelResult{panelID: p, err: lerr}
				return
			}
			idx := make(map[int]*ports.Inbound, len(list))
			for i := range list {
				idx[list[i].ID] = &list[i]
			}
			result = panelResult{panelID: p, byInboundID: idx}
		}(pid)
	}

	byPanel := make(map[int64]map[int]*ports.Inbound, len(panelInboundIDs))
recv:
	for i := 0; i < len(panelInboundIDs); i++ {
		// Select on ctx.Done so a shutdown during a slow ListInbounds
		// (dead 3X-UI panel, 30s HTTP timeout) doesn't block the
		// receiver indefinitely. Goroutines already in flight will
		// finish on their own; abandoning their late results is
		// acceptable — partial byPanel flows into the flatten step
		// below, missing panels fall through as "skip + warn", same
		// path as a real prefetch error.
		select {
		case <-ctx.Done():
			log.Warn("render: prefetch cancelled, returning partial inbound map",
				"received", i, "expected", len(panelInboundIDs), "err", ctx.Err())
			break recv
		case r := <-resultsCh:
			if r.err != nil {
				log.Warn("render: panel inbound prefetch failed",
					"panel_id", r.panelID, "err", r.err)
				continue
			}
			byPanel[r.panelID] = r.byInboundID
		}
	}

	out := make(map[int64]*ports.Inbound, len(items))
	for _, it := range items {
		if it.isSeparator || it.node == nil {
			continue
		}
		if panel, ok := byPanel[it.listener().PanelID]; ok {
			if inb, found := panel[it.listener().InboundID]; found {
				out[it.listener().ID] = inb
			}
		}
	}
	return out
}

type resolvedRuleBundle struct {
	SharedRules string
	// DirectNodeAddresses: an enabled rule set asked for DIRECT rules for the
	// user's node addresses (domain.RuleSet.DirectNodeAddresses).
	DirectNodeAddresses bool
	ProxyGroupOrder     []string
	ProxyGroupMembers   map[string][]domain.ProxyGroupMember
	ProxyGroupOptions   map[string]domain.ProxyGroupOptions
	SubRules            []domain.MihomoSubRule
	RematchOutbounds    []domain.MihomoRematchOutbound
	// Segments lists, in SharedRules order, where each part of it came from.
	Segments []ruleSegment
}

// ruleSegment is one contiguous part of the shared rule stream: either the
// generated subscription-domain rule or the content of one rule set.
type ruleSegment struct {
	Kind    string // ruleSourceSubscriptionDomain, ruleSourceNodeAddresses (explain only) or ruleSourceRuleSet
	Slug    string // rule set slug
	Name    string // rule set name, for what a person is shown
	Content string
}

func (s *Service) resolveRuleBundle(ctx context.Context, tpl *domain.Template, st ports.UISettings, clientType domain.ClientType, overrides ...*domain.RuleSet) (resolvedRuleBundle, error) {
	slugs := tpl.RuleSets
	if len(slugs) == 0 {
		log.Debug("render: no rule_sets configured for template", "template", tpl.Slug)
		return resolvedRuleBundle{}, nil
	}
	sharedParts := make([]string, 0, len(slugs))
	segments := make([]ruleSegment, 0, len(slugs))
	directSubscriptionRule := subscriptionDirectRule(st.SubBaseURL)
	directSubscriptionRequested := false
	directNodeAddresses := false
	proxyGroupOrder := []string{}
	seenOrder := map[string]bool{}
	proxyGroupMembers := map[string][]domain.ProxyGroupMember{}
	proxyGroupOptions := map[string]domain.ProxyGroupOptions{}
	subRules := []domain.MihomoSubRule{}
	rematchOutbounds := []domain.MihomoRematchOutbound{}
	seenSubRules := map[string]string{}
	seenRematchOutbounds := map[string]string{}
	for _, slug := range slugs {
		var rs *domain.RuleSet
		var err error
		for _, draft := range overrides {
			if draft != nil && draft.Slug == slug {
				rs = draft
				break
			}
		}
		if rs == nil {
			rs, err = s.repos.RuleSet.GetBySlug(ctx, slug)
		}
		if err != nil {
			log.Warn("render: skip rule_set, lookup failed", "slug", slug, "err", err)
			continue
		}
		if !rs.Enabled {
			log.Debug("render: skip disabled rule_set", "slug", slug)
			continue
		}
		if rs.DirectSubscriptionDomain && directSubscriptionRule != "" {
			directSubscriptionRequested = true
		}
		directNodeAddresses = directNodeAddresses || rs.DirectNodeAddresses
		content := strings.TrimRight(rs.Content, "\n")
		if content == "" && len(rs.MihomoSubRules) == 0 && len(rs.MihomoRematchOutbounds) == 0 {
			log.Warn("render: rule_set content is empty", "slug", slug)
			continue
		}
		if content != "" {
			sharedParts = append(sharedParts, content)
			segments = append(segments, ruleSegment{Kind: ruleSourceRuleSet, Slug: slug, Name: rs.Name, Content: rs.Content})
		}
		if clientType == domain.ClientMihomo {
			for _, subRule := range rs.MihomoSubRules {
				name := strings.TrimSpace(subRule.Name)
				if owner, exists := seenSubRules[name]; exists {
					return resolvedRuleBundle{}, fmt.Errorf("duplicate Mihomo sub-rule %q in rule sets %s and %s", name, owner, slug)
				}
				seenSubRules[name] = slug
				subRule.Name = name
				subRules = append(subRules, subRule)
			}
			for _, outbound := range rs.MihomoRematchOutbounds {
				name := strings.TrimSpace(outbound.Name)
				if owner, exists := seenRematchOutbounds[name]; exists {
					return resolvedRuleBundle{}, fmt.Errorf("duplicate Mihomo rematch outbound %q in rule sets %s and %s", name, owner, slug)
				}
				seenRematchOutbounds[name] = slug
				outbound.Name = name
				outbound.TargetRematchName = strings.TrimSpace(outbound.TargetRematchName)
				outbound.TargetSubRule = strings.TrimSpace(outbound.TargetSubRule)
				rematchOutbounds = append(rematchOutbounds, outbound)
			}
		}
		for _, target := range rs.ProxyGroupOrder {
			target = strings.TrimSpace(target)
			if target == "" || seenOrder[target] {
				continue
			}
			seenOrder[target] = true
			proxyGroupOrder = append(proxyGroupOrder, target)
		}
		// Templates define rule-set precedence. The first enabled rule set
		// providing a member layout for a group wins, matching the existing
		// first-occurrence semantics of proxy_group_order.
		for _, target := range mergeFirstProxyGroupMembers(proxyGroupMembers, rs.ProxyGroupMembers) {
			if target != "" {
				log.Warn("render: duplicate proxy-group member config; first rule_set wins", "group", target, "rule_set", slug)
			}
		}
		for _, target := range mergeFirstProxyGroupOptions(proxyGroupOptions, rs.ProxyGroupOptions) {
			log.Warn("render: duplicate proxy-group options; first rule_set wins", "group", target, "rule_set", slug)
		}
		log.Debug("render: loaded rule_set", "slug", slug, "lines", strings.Count(content, "\n")+1)
	}
	if directSubscriptionRequested {
		// Keep the generated exception at the head of the common rules. Personal
		// rules still remain ahead of rules_common by template design, while this
		// rule always wins over a later MATCH or broad catch-all in a ruleset.
		sharedParts = append([]string{directSubscriptionRule}, sharedParts...)
		segments = append([]ruleSegment{{Kind: ruleSourceSubscriptionDomain, Content: directSubscriptionRule}}, segments...)
	}
	shared := strings.Join(sharedParts, "\n")
	log.Debug("render: rules_common resolved", "total_length", len(shared), "rule_sets", len(sharedParts))
	return resolvedRuleBundle{
		SharedRules: shared, DirectNodeAddresses: directNodeAddresses,
		ProxyGroupOrder: proxyGroupOrder, ProxyGroupMembers: proxyGroupMembers, ProxyGroupOptions: proxyGroupOptions,
		SubRules: subRules, RematchOutbounds: rematchOutbounds, Segments: segments,
	}, nil
}

// resolveRulesCommon retains the narrow helper used by subscription-domain
// tests and older call sites. It exposes the shared rule stream; Mihomo render
// uses resolveRuleBundle directly.
func (s *Service) resolveRulesCommon(ctx context.Context, tpl *domain.Template, st ports.UISettings) (string, []string, map[string][]domain.ProxyGroupMember, map[string]domain.ProxyGroupOptions, error) {
	bundle, err := s.resolveRuleBundle(ctx, tpl, st, domain.ClientSingBox)
	return bundle.SharedRules, bundle.ProxyGroupOrder, bundle.ProxyGroupMembers, bundle.ProxyGroupOptions, err
}

// subscriptionDirectRule returns the client rule that keeps the PSP
// subscription endpoint reachable without the proxy when a bound ruleset asks
// for it. The URL is read from the live settings at render time, so the rule
// follows a public subscription-domain change without editing every ruleset.
// An empty or malformed base URL produces no rule; relative subscription URLs
// have no hostname that can be matched by a client rule.
func subscriptionDirectRule(baseURL string) string {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" || strings.ContainsAny(host, ", \t\r\n") {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			return fmt.Sprintf("- IP-CIDR,%s/32,DIRECT,no-resolve", ip4.String())
		}
		return fmt.Sprintf("- IP-CIDR6,%s/128,DIRECT,no-resolve", ip.String())
	}
	return "- DOMAIN-SUFFIX," + host + ",DIRECT"
}

// mergeFirstProxyGroupMembers applies template rule-set precedence: once a
// group has a layout, later rule sets cannot replace it. The returned names are
// duplicates so the caller can surface deterministic conflict diagnostics.
func mergeFirstProxyGroupMembers(dst, src map[string][]domain.ProxyGroupMember) []string {
	duplicates := []string{}
	for target, configured := range src {
		if _, exists := dst[target]; exists {
			duplicates = append(duplicates, target)
			continue
		}
		dst[target] = append([]domain.ProxyGroupMember(nil), configured...)
	}
	sort.Strings(duplicates)
	return duplicates
}

// mergeFirstProxyGroupOptions mirrors member precedence without coupling the
// two maps: one rule set may define a type while another supplies the layout.
func mergeFirstProxyGroupOptions(dst, src map[string]domain.ProxyGroupOptions) []string {
	duplicates := []string{}
	for target, configured := range src {
		if _, exists := dst[target]; exists {
			duplicates = append(duplicates, target)
			continue
		}
		dst[target] = cloneProxyGroupOptions(configured)
	}
	sort.Strings(duplicates)
	return duplicates
}

func cloneProxyGroupOptions(src domain.ProxyGroupOptions) domain.ProxyGroupOptions {
	out := src
	if src.Interval != nil {
		out.Interval = intPointer(*src.Interval)
	}
	if src.Lazy != nil {
		out.Lazy = boolPointer(*src.Lazy)
	}
	if src.Timeout != nil {
		out.Timeout = intPointer(*src.Timeout)
	}
	if src.Tolerance != nil {
		out.Tolerance = intPointer(*src.Tolerance)
	}
	return out
}

// DefaultSubProfileNameTemplate is the compiled-in fallback for
// UISettings.SubProfileNameTemplate. Mirrored by the frontend's
// MeView so the deep-link &name= and the response Profile-Title /
// Content-Disposition headers stay in sync.
const DefaultSubProfileNameTemplate = "{{ site_title }} - {{ user }}"

// RenderProfileName resolves the admin-configured profile-name template
// against a user. Pure (no DB / network), so both the render layer and
// the /api/user/me handler call it directly to avoid drift between the
// Content-Disposition / Profile-Title strings on the subscription
// response and the &name= value baked into one-click-import deep links.
//
// Supported placeholders:
//
//	{{ site_title }}   — admin's panel SiteTitle (falls back to a hard
//	                     default if both settings and arg are empty)
//	{{ app_title }}    — short brand name
//	{{ display_name }} — user's display name (may be empty)
//	{{ upn }}          — user's UPN
//	{{ user }}         — display_name with UPN fallback (the most
//	                     useful placeholder — covers the 99% case)
//
// Result is post-processed to strip characters that would break
// filename safety (forward slash, quote, etc.) and to collapse runs
// of whitespace introduced by an empty placeholder.
func RenderProfileName(settings ports.UISettings, u *domain.User) string {
	siteTitle := settings.SiteTitle
	if siteTitle == "" {
		siteTitle = "Kazuha Hub Passwall"
	}
	appTitle := settings.AppTitle
	if appTitle == "" {
		appTitle = "Passwall"
	}
	displayName := u.DisplayName
	user := displayName
	if user == "" {
		user = u.UPN
	}
	tpl := strings.TrimSpace(settings.SubProfileNameTemplate)
	if tpl == "" {
		tpl = DefaultSubProfileNameTemplate
	}
	name := tpl
	for from, to := range map[string]string{
		"{{ site_title }}":   siteTitle,
		"{{ app_title }}":    appTitle,
		"{{ display_name }}": displayName,
		"{{ upn }}":          u.UPN,
		"{{ user }}":         user,
	} {
		name = strings.ReplaceAll(name, from, to)
	}
	// Filename safety — only stripped, not URL-escaped. Callers wrap
	// with url.PathEscape before emitting via Content-Disposition.
	name = strings.ReplaceAll(name, "/", "-")
	name = strings.ReplaceAll(name, `\`, "-")
	name = strings.ReplaceAll(name, `"`, "")
	name = strings.ReplaceAll(name, "?", "")
	name = strings.ReplaceAll(name, "*", "")
	name = strings.ReplaceAll(name, ":", " -")
	name = strings.Join(strings.Fields(name), " ")
	return name
}

// buildProfileName is the render-layer convenience wrapper that delegates
// to RenderProfileName. Takes the per-request UISettings to avoid a
// repeat Settings.Load — the value was already loaded once at the top
// of RenderForUser. RenderProfileName itself fills the SiteTitle / AppTitle
// defaults when st has them blank, so the empty struct path works the same.
func buildProfileName(u *domain.User, st ports.UISettings) string {
	return RenderProfileName(st, u)
}

// buildSubInfo produces the Subscription-Userinfo header value. Usage follows
// the user's period baseline, not cumulative traffic snapshots. The user only
// stores a total baseline, so report aggregate period usage as download and
// upload as zero; their sum matches quota enforcement. total reflects the user's
// configured cap (0 = unlimited); expire is appended ONLY when the user
// has a real expiry — both ClashMi and ClashMetaForAndroid parse a literal
// "expire=0" as the Unix epoch (1969/1970 in negative-offset timezones)
// rather than as "no expiry", so the field must be absent entirely when
// there's nothing to communicate.
//
// Format spec: https://github.com/Dreamacro/clash/wiki/managing-providers
func (s *Service) buildSubInfo(_ context.Context, u *domain.User) string {
	out := fmt.Sprintf("upload=0; download=%d; total=%d", u.PeriodUsed(), u.TrafficLimitBytes)
	if u.ExpireAt != nil && !u.ExpireAt.IsZero() {
		out += fmt.Sprintf("; expire=%d", u.ExpireAt.Unix())
	}
	return out
}

// dedentPersonalRules takes the list's own indent off a personal text that is a
// YAML sequence ("- " items) indented as a whole, which the editor stores as
// typed. yaml.v3 reads "- x\n  - a\n  - b" (the generated node rules joined to
// an indented list, or the placeholder's own line followed by one) as ONE item
// holding the rest as text, so the rules after the first would silently go.
//
// The indent R is the plain-space run of the first line that is neither blank
// nor a comment; it is removed from every line that starts with it, but only
// when EVERY non-blank, non-comment line does and the first one is a "- " item.
// Anything else (a line-by-line text, a ragged indent, a tab) is returned as
// is. No line is added or removed, so line numbers do not move.
func dedentPersonalRules(text string) string {
	lines := strings.Split(text, "\n")
	run := ""
	found := false
	for _, l := range lines {
		body := strings.TrimLeft(l, " ")
		if strings.TrimSpace(body) == "" || strings.HasPrefix(body, "#") {
			continue
		}
		if !found {
			if !strings.HasPrefix(body, "- ") && body != "-" {
				return text
			}
			run = l[:len(l)-len(body)]
			if run == "" {
				return text
			}
			found = true
		} else if !strings.HasPrefix(l, run) {
			return text
		}
	}
	if !found {
		return text
	}
	for i, l := range lines {
		lines[i] = strings.TrimPrefix(l, run)
	}
	return strings.Join(lines, "\n")
}
