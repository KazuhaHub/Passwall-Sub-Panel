// Package app is the dependency-injection composition root. It assembles
// the adapter, service and transport layers into one ready-to-serve
// application. main.go is intentionally tiny — all wiring lives here.
package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/adapters/acme"
	"github.com/KazuhaHub/passwall-sub-panel/internal/adapters/localefs"
	paneladapter "github.com/KazuhaHub/passwall-sub-panel/internal/adapters/panel"
	"github.com/KazuhaHub/passwall-sub-panel/internal/adapters/pninstall"
	pspnodeadapter "github.com/KazuhaHub/passwall-sub-panel/internal/adapters/pspnode"
	"github.com/KazuhaHub/passwall-sub-panel/internal/adapters/sqlstore"
	suiadapter "github.com/KazuhaHub/passwall-sub-panel/internal/adapters/sui"
	xuiadapter "github.com/KazuhaHub/passwall-sub-panel/internal/adapters/xui"
	yamladapter "github.com/KazuhaHub/passwall-sub-panel/internal/adapters/yaml"
	"github.com/KazuhaHub/passwall-sub-panel/internal/config"
	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/idgen"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/jwtutil"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/log"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/metrics"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/operationgate"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/safego"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/subdevice"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/xraycompat"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"

	"github.com/KazuhaHub/passwall-sub-panel/internal/service/audit"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/auth"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/cert"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/clientprov"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/destaudit"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/destcatalog"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/destgroup"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/destlist"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/destpolicy"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/front"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/geo"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/group"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/health"
	legalsvc "github.com/KazuhaHub/passwall-sub-panel/internal/service/legal"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/linkprobe"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/mailer"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/node"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/nodeagentupgrade"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/nodediagnostics"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/nodemetrics"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/nodesync"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/officialrules"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/reconcile"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/render"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/risk"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/riskcenter"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/riskreview"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/rollup"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/route"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/servermigration"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/sharedclient"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/sourceguard"
	syncsvc "github.com/KazuhaHub/passwall-sub-panel/internal/service/sync"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/traffic"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/transit"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/user"
	httptransport "github.com/KazuhaHub/passwall-sub-panel/internal/transport/http"
	"github.com/KazuhaHub/passwall-sub-panel/internal/transport/http/handler"
	"github.com/KazuhaHub/passwall-sub-panel/internal/version"
	"golang.org/x/crypto/bcrypt"
)

// asyncDispatcher implements httptransport.AsyncDispatcher in terms of
// App's background context + WaitGroup. Constructed during Build so
// handlers receive the live channels at wiring time.
type asyncDispatcher struct {
	ctx  context.Context
	wg   *sync.WaitGroup
	gate *operationgate.Gate
}

// sharedMigratorAdapter adapts sharedclient.Service (whose methods return result
// structs) to the user service's error-only user.SharedMigrator interface, so the
// composition root wires the two migration phases without coupling the packages.
type sharedMigratorAdapter struct{ s *sharedclient.Service }

func (a sharedMigratorAdapter) ProvisionUser(ctx context.Context, userID int64) error {
	_, err := a.s.ProvisionUser(ctx, userID)
	return err
}

func (a sharedMigratorAdapter) DeleteLegacyForUser(ctx context.Context, userID int64) error {
	_, err := a.s.DeleteLegacyForUser(ctx, userID)
	return err
}

func (a sharedMigratorAdapter) ReconcileOrphans(ctx context.Context, userID int64) error {
	return a.s.ReconcileOrphans(ctx, userID)
}

// WithOrphanSweep is the optional sweep hook user.HealSharedClients looks for.
func (a sharedMigratorAdapter) WithOrphanSweep(ctx context.Context) context.Context {
	return a.s.WithOrphanSweep(ctx)
}

func (a sharedMigratorAdapter) DeleteSharedForUser(ctx context.Context, userID int64) error {
	return a.s.DeleteSharedForUser(ctx, userID)
}

func (a sharedMigratorAdapter) BulkProvisionNodeInbound(ctx context.Context, n *domain.Node, userIDs []int64) error {
	return a.s.BulkProvisionNodeInbound(ctx, n, userIDs)
}

func (a *asyncDispatcher) Context() context.Context { return a.ctx }

func (a *asyncDispatcher) Go(name string, fn func(ctx context.Context)) {
	if a == nil || fn == nil {
		return
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	safego.GoTracked(a.wg, name, func() {
		if err := a.gate.RunRead(ctx, func(ctx context.Context) error { fn(ctx); return nil }); err != nil && ctx.Err() == nil {
			log.Warn("background operation admission failed", "name", name)
		}
	})
}

// App holds everything assembled for serving. Run() blocks on
// ListenAndServe and runs the background workers in goroutines; Shutdown
// cancels both.
type App struct {
	operationGate *operationgate.Gate
	cfg           *config.Config
	server        *http.Server
	traffic       *traffic.Service
	reconcile     *reconcile.Service
	user          *user.Service
	group         *group.Service
	node          *node.Service
	cert          *cert.Service
	audit         *audit.Service
	mail          *mailer.Service
	health        *health.Service
	geo           *geo.Service
	// cloudflareRanges keeps Cloudflare's address ranges current (source guard).
	cloudflareRanges *sourceguard.Cloudflare
	render           *render.Service
	risk             *risk.Service
	settings         ports.SettingsRepo
	syncTasks        ports.SyncTaskRepo
	// trafficRepo / nodeTraffic kept for the retention cron — PruneBefore is
	// outside traffic.Service's surface (it's a maintenance concern, not a
	// poll-cycle concern), so app.go reaches into the repos directly.
	trafficRepo ports.TrafficRepo
	nodeTraffic ports.NodeTrafficRepo
	// transitRepo is kept for the same cron: the forwards' hourly traffic ages
	// out with the listeners'.
	transitRepo ports.TransitRepo
	rollup      *rollup.Service
	// nodeMetrics owns node host telemetry's ingest and its hourly maintenance.
	// It is kept here so the same instance serves the sync path and the
	// maintenance loop: the refresh window lives in that instance's memory, and a
	// second one would have a window nobody could close.
	nodeMetrics *nodemetrics.Service
	// connHistory is the connection_history store as the hourly cleanup
	// sees it: prune by age, purge deleted accounts. The table holds IP
	// addresses, so the cleanup is what keeps its retention a promise; a
	// nil store compiles and the table grows for ever, which
	// TestBuildPrunesConnectionHistory guards against.
	connHistory connectionHistoryPruner
	// flagRecords is the flag_records store as the hourly cleanup sees it,
	// for the same two passes. Nothing else keeps that history bounded, so a
	// nil store compiles and it grows for ever: TestBuildPrunesFlagRecords.
	flagRecords flagRecordPruner
	// riskReviews is the risk_reviews store as the hourly cleanup sees it:
	// the orphan purge only. A review row is current state, not history, so
	// it has no retention; but it has no foreign key either, and a deleted
	// account's row — an admin's note about somebody nobody can open — would
	// otherwise stay for ever: TestBuildPrunesRiskReviewOrphans.
	riskReviews riskReviewPruner
	// legalConsents is the legal_consents store as the hourly cleanup sees it:
	// the orphan purge only (a consent record has no retention and no foreign
	// key, so a deleted account's row would stay for ever):
	// TestBuildPrunesLegalConsentOrphans. legal is the privacy and terms
	// service, kept so the tests can read what Build wired.
	legalConsents legalConsentPruner
	legal         *legalsvc.Service
	// destRepos is the destination-policy store family (access control):
	// lists, policies, exemptions, source rules, publish state, snapshots and
	// per-agent delivery state. Concrete, like flagRecords: each consumer is
	// handed the narrow view it declares. TestBuildWiresTheDestinationRepos.
	destRepos *sqlstore.DestRepos
	// destLists owns the lists (parsing, refresh, geosite data, country
	// expansion) and destCatalog the built-in rule groups.
	destLists *destlist.Service
	// officialRules updates the official rule set from the rules repository:
	// on request from the page, and by itself in automatic mode
	// (runOfficialRulesLoop). One instance, so the two never write at once.
	officialRules *officialrules.Service
	destCatalog   *destcatalog.Service
	destPolicy    *destpolicy.Service
	// destGroups is the allowlist groups' admin side (TestBuildWiresTheAllowlistGroupAPI).
	destGroups *destgroup.Service
	// destAudit is the hit-ingest queue and its worker (the dest-audit-ingest
	// loop). Without the worker nothing drains the queue and a node's hits are
	// dropped with the batch: TestBuildStoresAReportedHitBatch.
	destAudit  *destaudit.Service
	nativeSync *nodesync.Service
	saml       *auth.SAMLService
	// repos kept around so Run() can call initAdminIfNeeded AFTER the
	// listen socket is bound — that way a bind failure (port busy / TLS
	// misconfig / EACCES) doesn't leave the user staring at a closed
	// terminal that just printed the bootstrap admin password.
	repos ports.Repos

	// Resolved at startup from the settings DB. Loops/handlers using these
	// see "restart required to change" semantics for the underlying setting.
	trafficInterval   time.Duration
	reconcileInterval time.Duration
	healthInterval    time.Duration

	bgCancel  context.CancelFunc
	bgRootCtx context.Context
	bgWG      sync.WaitGroup

	// compatProbeInflight guards probePanelVersionsOnce so two ticks
	// can't run the per-panel loop concurrently — if cycle N's probe
	// is still walking (e.g. one panel is timing out at 10s each), the
	// next traffic tick should skip enqueuing another rather than pile
	// up. Atomic-bool flip via CompareAndSwap; the loser logs Debug and
	// returns immediately.
	compatProbeInflight atomic.Bool

	// ipLimitWarnedOnce keeps the "this node cannot enforce the IP cap"
	// warning to once per panel per process for a STEADY state, while a
	// change of state always logs. Without the first half the warning would
	// repeat on every probe tick forever; without the second half a node that
	// lost fail2ban after boot would never say so, because the stored state
	// and the probed state agree at start-up and only differ on transition.
	ipLimitWarnedOnce sync.Map

	// xuiPool kept so Run() can fire a one-shot boot version probe across
	// every configured 3X-UI panel — services already hold their own
	// pool reference for their hot paths, this field is just for the
	// app-level lifecycle hook.
	xuiPool ports.XUIPool
}

// Build assembles the App from the loaded Config. It does NOT start any
// goroutines or listeners; call Run() for that.
func Build(ctx context.Context, cfg *config.Config) (*App, error) {
	// Wire the version-compat on-disk cache to PSP's DataDir BEFORE any
	// RefreshRemoteCompat could fire, so the first refresh persists to the right
	// place and a same-process load picks up the cached snapshot.
	// LoadPolicySnapshot replays the last VALIDATED policy document through the
	// same apply path a fetch uses, so a cold boot with no network still has the
	// range it had before the restart — and a document that no longer applies to
	// this build installs nothing rather than being trusted for having been
	// stored.
	version.SetCacheDir(cfg.DataDir)
	if err := version.LoadPolicySnapshot(); err != nil {
		log.Warn("load compat policy snapshot (will recover on first refresh)", "err", err)
	}
	// Same boot pattern for the centralized "latest 3X-UI release tag"
	// snapshot: cold-boot off the cache so the ⋮ kebab "update available"
	// badge can render immediately, then the first RefreshLatestXUI call
	// (boot probe / Servers Test piggyback) overwrites it from upstream.
	if err := version.LoadLatestXUICache(); err != nil {
		log.Warn("load latest-xui cache (will recover on first refresh)", "err", err)
	}
	if err := version.LoadLatestSUICache(); err != nil {
		log.Warn("load latest-sui cache (will recover on first refresh)", "err", err)
	}

	// --- adapter layer ---
	db, err := sqlstore.Open(cfg.DBKind(), cfg.DBDSN())
	if err != nil {
		return nil, fmt.Errorf("db open: %w", err)
	}
	if err := sqlstore.EnsureSchema(db); err != nil {
		return nil, fmt.Errorf("db schema: %w", err)
	}
	sqlstore.ConfigureSecretKey(cfg.SecretKeyMaterial())
	// The key for the subscription device digest comes from the same panel
	// secret, under its own label (subdevice.NewHasher), so it is neither
	// the at-rest AES key just configured nor anything a JWT signature can
	// equal. Rotating the secret therefore changes every device id; old and
	// new ids coexist until sub_logs retention ages the old ones out. A
	// blank secret yields nil, which the /sub handler treats as capture off.
	deviceHasher := subdevice.NewHasher(cfg.SecretKeyMaterial())
	// Surface advisory key-material warnings (weak jwt_secret/encryption_key,
	// or the coupled-key fallback where jwt_secret doubles as the at-rest key).
	for _, w := range cfg.SecurityWarnings() {
		log.Warn("config security", "warning", w)
	}
	// Boot-time secrets audit: walk the rows that hold encrypted creds
	// and WARN if any are still plaintext. Catches the silent-downgrade
	// case where ConfigureSecretKey("") makes encryptSecret a no-op.
	sqlstore.AuditSecretsAtRest(db)
	sqlstore.AuditUPNCanonicalization(db)
	dbRepos := sqlstore.NewRepos(db)
	if err := dbRepos.SyncTask.ResetRunning(ctx); err != nil {
		return nil, fmt.Errorf("reset sync tasks: %w", err)
	}
	// Note: pre-v3 we ran syncPanelNameCaches here to refresh the
	// (now-deleted) panel_name columns on nodes / user_xui_clients. v3
	// resolves panel names at render time from the in-memory pool, so
	// there's no cache to sync at startup.

	templateRepo, err := yamladapter.NewTemplateRepo(cfg.ConfigDir)
	if err != nil {
		return nil, fmt.Errorf("template repo: %w", err)
	}
	ruleSetRepo, err := yamladapter.NewRuleSetRepo(cfg.ConfigDir)
	if err != nil {
		return nil, fmt.Errorf("ruleset repo: %w", err)
	}
	localeRepo, err := localefs.NewLocaleRepo(cfg.ConfigDir)
	if err != nil {
		return nil, fmt.Errorf("locale repo: %w", err)
	}

	samlCfg, err := dbRepos.SAMLConfig.Load(ctx)
	if err != nil {
		return nil, fmt.Errorf("load saml config: %w", err)
	}

	oidcCfg, err := dbRepos.OIDCConfig.Load(ctx)
	if err != nil {
		return nil, fmt.Errorf("load oidc config: %w", err)
	}

	// Start from the full DB repo set and override only the three file-backed
	// repos (rule sets, templates and locales live in ConfigDir subdirectories,
	// not the DB). The old
	// field-by-field copy here was a second source of truth that silently
	// dropped a newly-added repo — AuthEvent ended up nil, so the auth-events
	// handler panicked (nil-interface method call) and login emit no-op'd.
	// Deriving from dbRepos makes that whole class of omission impossible.
	repos := dbRepos
	repos.RuleSet = ruleSetRepo
	repos.Template = templateRepo
	repos.Locale = localeRepo

	// Admin bootstrap is deferred to Run() — see the comment on App.repos.
	// We must NOT print the initial password before knowing the listen
	// socket can actually bind; the user would lose it to a crash dump.

	panelRegistry := paneladapter.NewRegistry()
	nodeMetrics, err := nodemetrics.New(nodemetrics.Options{Repo: repos.NodeHostMetric, Now: time.Now})
	if err != nil {
		return nil, fmt.Errorf("node metrics: %w", err)
	}
	// THE RELEASE CATALOG AND THE CORE CATALOG ARE BUILT FIRST, before anything that
	// reads them: the node-sync service takes the core catalog, the PSP panel factory
	// closure captures it, and a name declared below its first use is not in scope.
	// Both need nothing but the stamped version, so nothing is being reordered.
	nodeReleases, err := newNodeReleaseCatalog()
	if err != nil {
		return nil, err
	}
	coreCatalog, err := newCoreCatalog(nodeReleases, cfg.DataDir)
	if err != nil {
		return nil, err
	}
	// THE OFFLINE CONVERSION GATE READS THE SAME CATALOG. It lives inside the store
	// adapter, where it is the last check before a converted server is persisted, and
	// it is configured here rather than passed through NewRepos because that
	// constructor has a dozen callers that have no business naming a core catalog.
	sqlstore.ConfigureCoreCatalog(coreCatalog)
	nativeSync, err := nodesync.New(nodesync.Options{
		Desired: repos.NativeDesired, Agents: repos.NodeAgent, Issues: repos.NodeAgentIssue, Tasks: repos.NodeAgentTask, Users: repos.User,
		Clients: repos.PSPClient, Nodes: repos.Node, Settings: repos.ScopedSettings, Panels: repos.XUIPanel,
		// The node-sync path re-checks each node's configured core against the
		// review that is current now, which is what stops a withdrawn release from
		// being dispatched to the fleet.
		CoreCatalog: coreCatalog,
		Host:        nodeMetrics,
	})
	if err != nil {
		return nil, fmt.Errorf("native node sync: %w", err)
	}
	transitSvc := transit.New(repos.Node, repos.Transit).WithLinks(repos.TransitLinks, repos.NodeAgent).
		WithPanelCheck(func(ctx context.Context, panelID int64) bool {
			// Only a server that is known not to exist: a failed read is not that.
			_, err := repos.XUIPanel.GetByID(ctx, panelID)
			return errors.Is(err, domain.ErrNotFound)
		})
	nativeSync.SetTransit(transitSvc)
	// SOURCE GUARD (ADR 0044): the Cloudflare ranges a CDN line defaults to, the
	// sets and guards a landing that can enforce them is sent, and where the
	// sources it refused are kept. Auto-fetch is read from settings before every
	// attempt, so the switch takes effect without a restart; a settings outage
	// leaves it on, the default.
	cloudflareRanges := sourceguard.NewCloudflare(repos.SourceGuard, func(ctx context.Context) bool {
		set, err := repos.Settings.Load(ctx, ports.UISettings{})
		return err != nil || !set.SourceGuardCloudflareFetchOff
	})
	guardPlanner := sourceguard.NewPlanner(repos.NodeAgent, cloudflareRanges)
	nativeSync.SetSourceGuard(guardPlanner)
	// A loaded node withholds a line by the same ranges the landing is sent.
	sqlstore.SetCloudflareRanges(func(ctx context.Context) []string { return cloudflareRanges.Current(ctx).CIDRs })
	nativeSync.SetSourceGuardHits(repos.SourceGuard)
	nativeSync.SetProbes(linkprobe.New(repos.ScopedSettings, repos.TransitProbe, nil))
	// ONE front service for the sync, the node saves and the HTTP handlers: it
	// owns the per-server lock that serializes everything touching a server's
	// shared ports.
	frontSvc := front.New(repos.TransitFronts, repos.Node, repos.XUIPanel, repos.NodeAgent, repos.Transit, repos.TransitLinks, nil)
	transitSvc.WithServerLock(frontSvc.Lock)
	transitSvc.WithFrontLinkPorts(frontSvc.SavedLinkPorts)
	frontSvc.WithReservations(transitSvc.ReservedPorts).WithProbePorts(repos.TransitProbe.ListProbePorts)
	// A link's port also avoids the shared ports and loopbacks of the exit server;
	// a port that cannot be checked counts as taken.
	transitSvc.WithPortCheck(func(ctx context.Context, panelID int64, port int) bool {
		usage, err := frontSvc.Usage(ctx, panelID)
		if err != nil {
			return true
		}
		for _, entry := range usage {
			if entry.Port == port || (entry.RangeHigh != 0 && port >= entry.Port && port <= entry.RangeHigh) {
				return true
			}
		}
		return false
	})
	nativeSync.SetFronts(frontSvc)
	upgradeIDs, err := idgen.NewTaskIDMinter()
	if err != nil {
		return nil, fmt.Errorf("native agent upgrade task identity: %w", err)
	}
	nativeUpgrade, err := nodeagentupgrade.New(nodeagentupgrade.Options{
		Panels: repos.XUIPanel, Agents: repos.NodeAgent, Tasks: repos.NodeAgentTask, Settings: repos.Settings, IDs: upgradeIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("native agent upgrade service: %w", err)
	}
	nodeDiagnostics, err := nodediagnostics.New(nodediagnostics.Options{
		Panels: repos.XUIPanel, Agents: repos.NodeAgent, Tasks: repos.NodeAgentTask, Settings: repos.Settings, IDs: upgradeIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("node diagnostics service: %w", err)
	}
	if err := panelRegistry.Register(domain.PanelKind3XUI, func(p *domain.Panel) (ports.PanelClient, error) {
		return xuiadapter.New(p)
	}); err != nil {
		return nil, fmt.Errorf("register 3X-UI adapter: %w", err)
	}
	if err := panelRegistry.Register(domain.PanelKindSUI, func(p *domain.Panel) (ports.PanelClient, error) {
		return suiadapter.New(p)
	}); err != nil {
		return nil, fmt.Errorf("register S-UI adapter: %w", err)
	}
	if err := panelRegistry.Register(domain.PanelKindPSP, func(p *domain.Panel) (ports.PanelClient, error) {
		return pspnodeadapter.New(p, nativeSync, repos.Node, repos.NodeAgent, coreCatalog)
	}); err != nil {
		return nil, fmt.Errorf("register PSP native adapter: %w", err)
	}
	pool, err := paneladapter.NewPool(ctx, repos.XUIPanel, panelRegistry)
	if err != nil {
		return nil, fmt.Errorf("panel pool: %w", err)
	}

	// --- service layer ---
	// This load supplies boot values to services and the traffic ticker. Most
	// runtime settings are re-read by their consumers; notably JWT TTLs and
	// rate limits are live, while the traffic interval still requires restart.
	sysSettings, err := repos.Settings.Load(ctx, ports.UISettings{})
	if err != nil {
		return nil, fmt.Errorf("load settings: %w", err)
	}
	issuer := jwtutil.NewIssuer(cfg.JWTSecret, func() jwtutil.Params {
		s, err := repos.Settings.Load(context.Background(), ports.UISettings{})
		if err != nil {
			// Settings load failed (DB blip?). Fall back to the hardcoded
			// defaults baked into settings_repo so logins keep working.
			return jwtutil.Params{
				// Keep in lockstep with settings_kv_repo.go defaults (60min / 1d).
				AccessTTL:  60 * time.Minute,
				RefreshTTL: 24 * time.Hour,
				Issuer:     "passwall-sub-panel",
			}
		}
		return jwtutil.Params{
			AccessTTL:  time.Duration(s.JWTAccessTTLMinutes) * time.Minute,
			RefreshTTL: time.Duration(s.JWTRefreshTTLMinutes) * time.Minute,
			Issuer:     s.JWTIssuer,
		}
	})
	authSvc := auth.New(issuer)
	samlSvc, err := auth.NewSAML(samlCfg)
	if err != nil {
		return nil, fmt.Errorf("init saml: %w", err)
	}
	// Durable assertion-replay set — the ONLY replay authority since ADR 0036
	// D1 removed the process-local fallback, so a nil store means every SSO
	// login would be refused at the first attempt rather than at boot. This is
	// an assembly error, not a runtime condition: a nil repo field has happened
	// here before (AuthEvent came out nil from a field-by-field copy and
	// handlers panicked), so it is checked where the wiring is, not trusted.
	if samlCfg != nil && samlCfg.Enabled && repos.SAMLReplay == nil {
		return nil, fmt.Errorf("saml is enabled but no durable assertion-replay store is wired")
	}
	samlSvc.SetReplayStore(repos.SAMLReplay)
	// Durable one-time login-request store. Also required, and also checked here
	// for the same reason: with no store the panel cannot prove it started a
	// login, so every attempt would fail at the ACS instead of at boot.
	if samlCfg != nil && samlCfg.Enabled && repos.SAMLRequest == nil {
		return nil, fmt.Errorf("saml is enabled but no durable login-request store is wired")
	}
	samlSvc.SetSAMLRequestStore(repos.SAMLRequest)
	// Lets the service persist and apply a configuration as one serialized
	// operation, so two concurrent saves cannot leave the stored configuration
	// ahead of the running one.
	samlSvc.SetConfigRepo(repos.SAMLConfig)

	// Boot-time configuration audit for existing installs. The new rules do not
	// block startup — a bad SAML configuration must not take the whole panel down,
	// and the provider build already leaves SSO disabled on its own — but the
	// reason has to be locatable without a shell, so it is logged with the
	// failing checks named (ADR 0036 D7).
	if samlCfg != nil && samlCfg.Enabled {
		if ui, uiErr := repos.Settings.Load(ctx, ports.UISettings{}); uiErr == nil {
			report := auth.StaticPreflight(auth.PreflightInput{
				Config:     samlCfg,
				PanelPath:  ui.PanelPath,
				PublicBase: ui.SubBaseURL,
			})
			if !report.ConfigurationValid {
				log.Error("saml: the stored configuration cannot serve a sign-in; SSO is unavailable until it is fixed",
					"failed_checks", report.FailedChecks(), "detail", report.FailureDetail())
			}
		}
	}
	oidcSvc, err := auth.NewOIDC(oidcCfg)
	if err != nil {
		return nil, fmt.Errorf("init oidc: %w", err)
	}
	auditSvc := audit.New(repos.Audit)
	groupSvc := group.New(repos.Group, repos.Node, repos.ScopeSettings)
	syncSvc := syncsvc.New(pool, repos.Ownership)
	// v3.9.0: let the inbound-deletable guard recognise shared clients as managed,
	// so node deletion isn't blocked once users are migrated off the ownership table.
	syncSvc.SetPSPClientRepo(repos.PSPClient)
	syncSvc.SetNodeRepo(repos.Node) // legacy per-node clients are priced at their direct line
	userSvc := user.New(repos.User, repos.Group, repos.Ownership, repos.SyncTask, groupSvc, syncSvc, pool, repos.ScopedSettings)
	nodeSvc := node.New(repos.Node, repos.Separator, pool, syncSvc, repos.SyncTask, repos.Group, repos.User)
	nodeSvc.SetFronts(repos.TransitFronts, frontSvc)
	// A landing can check where connections come from only on a Passwall Node
	// server whose agent declared it; 3X-UI and S-UI servers have no agent. This
	// check is the fallback when no guard inputs are wired; with
	// SetSourceGuardInputs below, a read that fails fails the save.
	nodeSvc.SetSourceGuardCheck(func(ctx context.Context, panelID int64) bool {
		agents, err := repos.NodeAgent.ListByPanelIDs(ctx, []int64{panelID})
		return err == nil && len(agents) > 0 && agents[0].CanSourceGuard()
	})
	// The save rules are judged by what the planner would send: Cloudflare, the
	// entry servers' addresses, each landing's agent and engine, the fronts.
	nodeSvc.SetSourceGuardInputs(guardPlanner.Inputs)
	// An inbound is judged by the core its configuration is compiled for, which
	// is the desired one; a server without an agent is not a Passwall Node.
	nodeSvc.SetInboundEngine(func(ctx context.Context, panelID int64) (domain.NodeCoreEngine, error) {
		agents, err := repos.NodeAgent.ListByPanelIDs(ctx, []int64{panelID})
		if err != nil || len(agents) == 0 {
			return "", err
		}
		return domain.NormalizeNodeCoreEngine(agents[0].DesiredCoreEngine), nil
	})
	nodeSvc.SetTunnelLinks(transitSvc)
	nativeSync.SetRealityFingerprintNormalizer(nodeSvc.NormalizeRealityFingerprintsForPanel)
	trafficSvc := traffic.New(repos.User, repos.Ownership, repos.Traffic, repos.Node, repos.NodeTraffic, pool, userSvc).WithSettings(repos.ScopedSettings)
	// traffic needs user to push the per-client floor into 3X-UI after each
	// poll. The reverse edge is gone: user used to take a late-wired usage
	// reader back from traffic, but that reader only ever subtracted two
	// columns already on the user row, while its nil- and error-guards both
	// resolved to "unlimited". It reads the row directly now.
	trafficSvc.SetConfigPusher(userSvc)
	// Recreate-inbound provisions the node's members' shared clients via the user
	// service (immediate, with sync-task fallback). Late-bound to avoid node→user import.
	nodeSvc.SetMemberResyncer(userSvc)
	// v3.9.0 shadow dual-write: populate the psp_client model from each
	// membership resync (best-effort; nothing reads it in production yet).
	userSvc.SetPSPProvisioner(clientprov.New(repos.PSPClient))
	// v3.9.0 cutover: the shared-client reconcile service (creates clients in
	// 3X-UI + keeps their lifecycle in lockstep). Late-bound into the user
	// service so the change-driven paths push enable/expiry onto shared clients.
	sharedClientSvc := sharedclient.New(repos.PSPClient, pool, repos.Node).WithSettings(repos.ScopedSettings)
	sharedClientSvc.SetOwnershipRepo(repos.Ownership)
	sharedClientSvc.SetPanelRepo(repos.XUIPanel)
	userSvc.SetSharedLifecycleSyncer(sharedClientSvc)
	// V3-transitional: ResyncMembership (and the user_migrate sync task) drive the
	// per-user migration through the two phases — provision, then (after the
	// lifecycle push) delete legacy. Adapter drops the result structs.
	userSvc.SetSharedMigrator(sharedMigratorAdapter{sharedClientSvc})
	// v3.9.0 Stage 3: let the traffic poll meter shared-client usage once the
	// render gate is on (otherwise post-flip traffic on u{uid}@ is uncounted).
	trafficSvc.SetPSPClientRepo(repos.PSPClient)
	mailSvc := mailer.New(repos.Mail, repos.User, repos.Traffic, repos.ScopedSettings, repos.SyncTask)
	// Late-bind the mailer into the user service: SetServiceSuspendedAndSync /
	// ResumeServiceAndSync are the single chokepoint every suspend/resume path
	// funnels through (quota poll, blocked-client, admin manual, manual override),
	// so emailing from there notifies the user uniformly — with the reason — for
	// ALL of them. (Replaces the old traffic-poll-only notify, which missed the
	// admin-manual and manual-override paths and used account-disable wording for
	// a service-only suspension.)
	userSvc.SetMailNotifier(mailSvc)
	reconcileSvc := reconcile.New(repos.User, repos.Ownership, repos.Node, repos.Group, repos.Settings, repos.Audit, pool, syncSvc)
	reconcileSvc.SetPSPClientRepo(repos.PSPClient)
	healthSvc := health.New(repos.Node)
	renderSvc := render.New(repos, pool, groupSvc)
	// The way back to the full render pipeline without a release. Read here
	// and not in config.yaml because it is an escape hatch, not a setting: it
	// should be gone again once whatever made it necessary is fixed.
	if os.Getenv("PSP_RENDER_FULL_PIPELINE") == "1" {
		renderSvc.SetFullPipelineOnly(true)
		log.Warn("render: PSP_RENDER_FULL_PIPELINE=1, every subscription takes the full pipeline")
	}
	// Node configuration confirmations and ordering changes affect both the
	// enabled-node snapshots and final subscriptions. Clear both cache layers
	// after the DB write commits so the next refresh sees the current nodes.
	invalidateSubscriptions := func() {
		groupSvc.InvalidateNodeCache()
		renderSvc.InvalidateAll()
	}
	// A user changing their own address-family preference drops only that user's
	// cached documents (ADR 0045); global and group changes ride the 60 s TTL.
	userSvc.SetSubscriptionUserInvalidator(renderSvc.InvalidateUser)
	nativeSync.SetRenderInvalidator(invalidateSubscriptions)
	nodeSvc.SetSubscriptionInvalidator(invalidateSubscriptions)
	sharedClientSvc.SetSubscriptionInvalidator(invalidateSubscriptions)
	// Geo IP resolution for access-log region display — fully offline against a
	// local .mmdb in <ConfigDir>/geoip/. No per-IP external calls. Reads
	// enabled/active-file live from settings and hot-reloads the DB on change.
	geoSvc := geo.New(repos.Settings, cfg.ConfigDir)

	// PSP-managed certificate lifecycle (v3.6.4): lego-backed ACME issuer + the
	// cert service. nodeSvc is the deploy pusher — the cert service writes the
	// inline cert into the node snapshot then enqueues a node-update push, so a
	// deploy retry never re-issues (which would burn the ACME rate limit).
	acmeIssuer := acme.NewIssuer()
	certSvc := cert.New(repos.Certificate, repos.DNSCredential, repos.ACMEAccount, acmeIssuer, repos.Node, repos.SyncTask, nodeSvc, sysSettings.CertRenewBeforeDays)
	// Late-bind the mailer so cert issuance/renewal failures email admins
	// (deduped per cert/day), mirroring the dashboard cert-failure alert.
	certSvc.SetAlerter(mailSvc)
	certSvc.SetEventRepo(repos.CertEvent)

	// --- async dispatcher for handler-spawned background work ---
	//
	// Built BEFORE the HTTP layer so handlers can capture the panel-wide
	// background context and WaitGroup at construction time. Cancel-side
	// is owned by Shutdown; the dispatcher only exposes the read-only
	// context plus a recover-safe Go() helper. The fields point into the
	// final *App allocated below — pre-allocating the context + WaitGroup
	// here keeps the dispatcher closure live the moment a handler is hit
	// (e.g. an admin POST after Build but before Run), and Shutdown will
	// fire bgCancel even if Run never started.
	bgCtx, cancel := context.WithCancel(context.Background())
	a := &App{
		operationGate: operationgate.New(),
		cfg:           cfg,
		bgCancel:      cancel,
		bgRootCtx:     bgCtx,
		render:        renderSvc,
	}
	dispatcher := &asyncDispatcher{ctx: bgCtx, wg: &a.bgWG, gate: a.operationGate}
	// Wire traffic.Service into the panel-wide WaitGroup. Its async
	// floor-push + quota-event email goroutines (`safego.GoTracked`)
	// now register with bgWG so App.Shutdown drains them before exit.
	trafficSvc.SetBgWG(&a.bgWG)
	trafficSvc.SetOperationGate(a.operationGate)
	// Route the handler-triggered group-member resync through the tracked
	// dispatcher so Shutdown drains it (it was an untracked safego.Go).
	userSvc.SetBackgroundRunner(dispatcher.Go)
	// Same for node.Service's handler-spawned background work (post-recreate
	// member provisioning + sync-existing-users) — previously untracked safego.Go.
	nodeSvc.SetBackgroundRunner(dispatcher.Go)
	// Link the geo updater's background download to the app lifecycle so
	// Shutdown cancels + drains an in-flight DB download instead of leaking it.
	geoSvc.SetBackground(bgCtx, &a.bgWG)
	// Concurrent-location detection on the traffic poll. Late-bound like the
	// shared-client repo: without it the poll still meters, and every verdict
	// reads Unknown rather than Clean — the honest answer when nothing can be
	// placed. By default it only observes (the Geo tab); a group can arm the
	// time-boxed automatic suspension (geo_auto), wired below.
	trafficSvc.SetGeoResolver(geoSvc)
	trafficSvc.SetGeoPolicy(domain.DefaultGeoPolicy())
	// The hysteresis state has to outlive the process. The detector latches a
	// flag deliberately — over tolerance for N consecutive checks to raise it,
	// within tolerance for M to clear it — and keeping that only in memory
	// would make every deploy a free acquittal for anyone being watched.
	geoStreaks := sqlstore.NewGeoStreakRepo(db)
	trafficSvc.SetGeoStreakStore(geoStreaks)
	// The automatic suspension's writer and its audit log. user.Service is
	// the writer because its conditional writes are the only path that
	// never replaces another reason, and it holds the per-user lock and the
	// emergency lock the push and a concurrent grant need. Both setters are
	// nil-tolerant, so leaving either out would compile and quietly disable
	// the feature (bans counted skipped_unwired, no lifts, no audit rows);
	// TestBuildWiresTheGeoAutoSuspension guards that.
	trafficSvc.SetGeoSuspender(userSvc)
	trafficSvc.SetAuditRepo(repos.Audit)
	// The flag records: the history of every change of attention level,
	// append-only for everyone handed it. The poll appends the location
	// verdict's changes and the geo_auto suspensions and expiry lifts it
	// makes; the user service appends the two ways one ends outside the
	// poll (a staff resume, another hold written over it). The risk
	// signals' changes are written by riskSignals.Save itself, in the
	// transaction of the upsert that made them, and the hourly cleanup below
	// prunes the table. Both setters are nil-tolerant, so leaving either out
	// compiles and that side's records are simply missing;
	// TestBuildWiresTheFlagRecorders guards them.
	flagRecords := sqlstore.NewFlagRecordRepo(db)
	trafficSvc.SetFlagRecorder(flagRecords)
	userSvc.SetFlagRecorder(flagRecords)
	// The admins' review of accounts in the risk center: a dismissal until
	// something new or worse happens, and a trust that exempts an account
	// from the location judgements. Built the same way, so each consumer is
	// handed only the narrow view it declares; the hourly cleanup below
	// purges what deleted accounts left. The one guard that matters
	// most needs no wiring: the user repo refuses a geo_auto suspension of a
	// trusted account inside its own conditional write
	// (TestBuildNeverGeoAutoSuspendsATrustedAccount).
	//
	// The detectors read the trusted accounts from it, once per judging
	// step: the poll here, the risk worker through its Deps below. Both are
	// nil-tolerant, so leaving either out compiles and the detector just
	// goes on judging a trusted account's location — the guard above still
	// stops the suspension, so nothing would look broken;
	// TestBuildWiresTheTrustedAccounts guards both.
	riskReviews := sqlstore.NewRiskReviewRepo(db)
	trafficSvc.SetTrustedLister(riskReviews)
	// The observe-only risk signals' store: a concrete repo built from the
	// database handle like the geo streak store, not a ports.Repos field, so
	// each consumer is handed only the narrow interface it declares — the
	// worker below writes it, the admin view lists it, the bell counts it.
	riskSignals := sqlstore.NewRiskSignalRepo(db)
	// The connection history: the one table the detector's data keeps IP
	// addresses in. Built the same way, so its only consumers are the ones
	// handed a narrow view of it — the traffic poll records each judged
	// sample into it, and the hourly cleanup below prunes it. Its statements
	// log without their bound values (sqlstore.redactParams). The setter is
	// nil-tolerant, so leaving it out compiles and the history just stays
	// empty; TestBuildWiresTheConnectionRecorder guards it.
	connHistory := sqlstore.NewConnectionHistoryRepo(db)
	trafficSvc.SetConnectionRecorder(connHistory)
	// The risk center's read side, over the very sources the detectors
	// write: the traffic service's live snapshot and its on-demand refresh
	// (never a detector sample), the connection history and flag records
	// built above, the page of fetches it infers devices from, and the
	// attention queue's sources — the geo verdicts, the risk signals, the
	// review rows and the detector's holds (read from the users table).
	// Every field is a narrow read interface (riskcenter.Deps); the users,
	// panels and groups repos are handed whole but only their reads are
	// reachable through them. The router dep is optional, so leaving this
	// out compiles and every risk-center route answers 503; and each
	// attention source is optional too — left out, it contributes nothing,
	// and the queue silently never lists what it would have said.
	// TestBuildWiresTheRiskCenter drives each through the assembled router.
	riskCenterSvc := riskcenter.New(riskcenter.Deps{
		Live:     trafficSvc,
		Settings: repos.Settings,
		Users:    repos.User,
		Panels:   repos.XUIPanel,
		Fetches:  repos.SubLog,
		History:  connHistory,
		Flags:    flagRecords,
		Geo:      geoStreaks,
		Signals:  riskSignals,
		Reviews:  riskReviews,
		Holds:    repos.User,
		Groups:   repos.Group,
	})
	// The review actions — dismiss and trust — write the review rows the
	// risk center reads, and judge each action on the attention the risk
	// center computes (so a dismissal accepts exactly what the queue shows).
	// The one account write they may make is the user service's geo_auto-only
	// lift, when a trust asks for it. The router dep is optional, so leaving
	// this out compiles and the drawer's buttons just answer 503;
	// TestBuildWiresTheRiskReview drives both actions through the assembled
	// router.
	reviewSvc := riskreview.New(riskreview.Deps{
		Store:     riskReviews,
		Attention: riskCenterSvc,
		Users:     repos.User,
		Resumer:   userSvc,
	})

	// The destination policy ("access control"): the store family, the list
	// service and the built-in catalog. The list service's collaborators are
	// all optional and each degrades silently when left out (no settings: the
	// defaults; no locator: every country is "unavailable"; no state: a GeoIP
	// change is never noticed), which is why TestBuildWiresTheDestinationRepos
	// drives an effect through every one of them. The locator is the geo
	// service: a country is expanded from the very database the risk center
	// places addresses with.
	destRepos := sqlstore.NewDestRepos(db)
	// A group's destination allowlist is only true on a node that can enforce it
	// (R5), which group.Service.Eligible decides from the panel, its agent and
	// the agent's policy delivery state; every place that adds a member to a
	// node asks it. What changes the answer (a capability, a refused or
	// over-limit policy, an inbound's sniffing) drops the cached answer and
	// resyncs the members of the groups that have an allowlist, and the
	// subscriptions rendered from the old answer are dropped with it. Left
	// unwired each of these degrades to "tags only" without a word, which is why
	// TestBuildWiresTheDestinationRepos and TestBuildWiresTheAllowlistResyncTriggers
	// drive them through the assembled application.
	groupSvc.SetEligibilityDeps(group.EligibilityDeps{Panels: repos.XUIPanel, Agents: repos.NodeAgent, Policies: destRepos.Agents})
	groupSvc.SetMemberResyncer(userSvc)
	nodeSvc.SetGroupEligibility(groupSvc)
	reconcileSvc.SetGroupEligibility(groupSvc)
	allowlistResync := func(ctx context.Context, panelID int64) {
		// Only an allowlist group's subscription depends on the answer.
		if groupSvc.ResyncAllowlistGroups(ctx, panelID) > 0 {
			renderSvc.InvalidateAll()
		}
	}
	nativeSync.SetAllowlistResyncer(allowlistResync)
	nodeSvc.SetAllowlistResyncer(func(ctx context.Context, panelID int64) {
		if groupSvc.InboundsChanged(ctx, panelID) > 0 {
			renderSvc.InvalidateAll()
		}
	})
	destLists := destlist.New(destlist.Deps{
		Lists:       destRepos.Lists,
		Policies:    destRepos.Policies,
		SourceRules: destRepos.SourceRules,
		State:       destRepos.State,
		// The allowlist groups hold lists: a list one holds is in use, and an
		// "on" group's list is not edited into one that is not ready.
		Groups:   destRepos.GroupAllowlists,
		Settings: repos.Settings,
		Locator:  geoSvc,
		DataDir:  cfg.DataDir,
		ObserveRefresh: func(result string) {
			metrics.DestListRefreshTotal.With(result).Inc()
		},
	})
	destCatalog, err := destcatalog.New(destLists, destRepos, destRepos.Policies)
	if err != nil {
		return nil, fmt.Errorf("destination catalog: %w", err)
	}
	// The policy compiler and its admin side. The compiler is handed to the
	// node-sync service (late-bound: that service was built first, before the
	// list service it needs existed), and an unbound one is silent — nodes are
	// simply never sent a policy — which is why TestBuildWiresTheAccessControlPolicy
	// drives a policy to a node through the assembled application.
	destPolicy, err := destpolicy.New(destpolicy.Deps{
		Definitions: destRepos, State: destRepos.State, Agents: destRepos.Agents,
		Lists: destLists, Countries: destLists.Countries, Settings: repos.Settings,
		// The per-node limit counts the members a panel's tags select, and a
		// node entering or leaving a refusal or an over-limit fallback is a
		// change in what it can enforce (allowlistResync, below).
		GroupMembers: groupSvc,
		// Source rules are a server's own, so their limits are judged one
		// server at a time, in the form that server's node takes.
		Nodes: repos.Node, NativeAgents: repos.NodeAgent, Panels: repos.XUIPanel,
		FallbackChanged: func(ctx context.Context, agentID string) {
			if agent, err := repos.NodeAgent.GetByAgentID(ctx, agentID); err == nil {
				allowlistResync(ctx, agent.PanelID)
			}
		},
		Metrics: destpolicy.Metrics{
			Compile:         func(result string) { metrics.DestPolicyCompileTotal.With(result).Inc() },
			CompileDuration: metrics.DestPolicyCompileMS.ObserveDuration,
			Publish:         func(trigger string) { metrics.DestPolicyPublishTotal.With(trigger).Inc() },
			PublishRejected: metrics.DestPolicyPublishRejectedTotal.Inc,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("destination policy: %w", err)
	}
	// A tunnel line's listeners take their landing's source rule with them.
	nodeSvc.SetSourceRuleCheck(destPolicy.CheckTunnelListeners)
	destAdmin, err := destpolicy.NewAdmin(destpolicy.AdminDeps{
		Service: destPolicy, Policies: destRepos.Policies, Lists: destRepos.Lists, Counter: destRepos,
		Groups: repos.Group, GroupPanels: groupSvc, Panels: repos.XUIPanel, Nodes: repos.Node, Clients: repos.PSPClient,
		Agents: repos.NodeAgent, Desired: repos.NativeDesired, Settings: repos.Settings,
		Instantiate: destRepos.InstantiateTemplate, ExceptionEditor: destLists, Hits: destRepos.Hits,
	})
	if err != nil {
		return nil, fmt.Errorf("destination policy admin: %w", err)
	}
	// The allowlist groups' admin side. A save is measured against the limits by
	// the policy admin, the members are re-derived by the user service after
	// eligibility is dropped, and the rendered subscriptions (cached by the
	// answer eligibility gave) are dropped with it. Each left out is silent,
	// which TestBuildWiresTheAllowlistGroupAPI guards.
	destGroups, err := destgroup.New(destgroup.Deps{
		Allowlists: destRepos.GroupAllowlists, Groups: repos.Group, Lists: destRepos.Lists, Editor: destLists, Budget: destAdmin,
		Eligibility: groupSvc, Resync: userSvc, Panels: repos.XUIPanel, Agents: repos.NodeAgent, Policies: destRepos.Agents,
		Hits: destRepos.Hits, Settings: repos.Settings,
		BaseHosts: func(ctx context.Context) ([]string, error) {
			return defaultTemplateDNSHosts(ctx, repos.Template)
		},
		Changed: func(context.Context) { renderSvc.InvalidateAll() },
	})
	if err != nil {
		return nil, fmt.Errorf("destination allowlist groups: %w", err)
	}
	nativeSync.SetPolicies(destPolicy)
	// Routing by destination (transit.route.v1). Left unbound, no config carries
	// routes and a list is deleted from under a route.
	routeSvc := route.New(route.Deps{
		Routes: repos.TransitRoutes, Nodes: repos.Node, Panels: repos.XUIPanel, Agents: repos.NodeAgent,
		Links: transitSvc, Lists: destLists, Policies: destPolicy, Desired: repos.NativeDesired,
		Data: destRepos.State, Probes: repos.TransitProbe, ServerLock: frontSvc.Lock,
	})
	nativeSync.SetRoutes(routeSvc)
	nodeSvc.SetRouteLinks(routeSvc.NodeDeleted, routeSvc.Lock)
	// A tunnel a front stops routing to goes once its entry no longer uses it.
	frontSvc.WithLinkRelease(routeSvc.LinksReleased)
	nodeSvc.SetSetupRouter(routeSvc)
	destLists.SetRouteUses(routeSvc)
	// The hit ingest: nodesync hands each validated batch to the queue after the
	// response is built, and the dest-audit-ingest worker (started in Run,
	// drained on Shutdown) stores them. An unbound sink silently drops every
	// batch, which is why TestBuildStoresAReportedHitBatch drives one through.
	destAudit := destaudit.New(destaudit.Deps{
		Store: destRepos.Hits,
		// A hit's exit link is resolved to its two servers, and trusted only when
		// the link starts at the reporting server.
		Links: repos.TransitLinks,
		// Per-site usage is kept only for a panel set to tier B. The panel row's
		// choice is the one question: a node that was told a lower level may still
		// send a batch that was in flight, and that is dropped and counted.
		UsageTier: func(ctx context.Context, panelID int64) (bool, error) {
			panel, err := repos.XUIPanel.GetByID(ctx, panelID)
			switch {
			case errors.Is(err, domain.ErrNotFound):
				return false, nil // a deleted panel has no tier
			case err != nil:
				return false, err
			}
			return domain.NormalizeAuditCollect(panel.AuditCollect) == domain.AuditCollectHitsAndUsage, nil
		},
		Metrics: destaudit.Metrics{
			Report:        func(outcome string) { metrics.NodeAuditReportTotal.With(outcome).Inc() },
			Rows:          func(outcome string, n int) { metrics.DestAuditRowsTotal.With(outcome).Add(int64(n)) },
			NodeDropped:   func(n uint64) { metrics.DestAuditNodeDroppedTotal.Add(int64(n)) },
			NodeUnmatched: func(n uint64) { metrics.DestAuditNodeUnmatchedTotal.Add(int64(n)) },
		},
	})
	nativeSync.SetAudit(destAudit)

	// --- transport layer ---
	// The Node installation template is fetched from the release that published it
	// and verified against a compiled-in key — which is why an unusable key is a
	// build defect and not a runtime condition: nothing here can recover from it,
	// and a panel that started anyway would hand out unverified install scripts.
	nodeInstall, err := pninstall.New(pninstall.RendererOptions{})
	if err != nil {
		return nil, err
	}
	// Privacy and terms. The "what we collect" list reads the same node
	// derivation the status page uses; a later feature that records something
	// new registers a provider on the collector rather than editing the list.
	legalRepo := sqlstore.NewLegalRepo(db)
	legalCollector := legalsvc.NewCollector(legalDestRecording{admin: destAdmin, groups: destRepos.GroupAllowlists})
	legalCollector.SetRiskOverrides(legalRepo)
	legalSvc := legalsvc.New(legalRepo, repos.Settings, legalCollector)
	a.legalConsents = legalRepo
	a.legal = legalSvc
	a.officialRules = officialrules.New(officialrules.Config{
		ConfigDir: cfg.ConfigDir, DataDir: cfg.DataDir,
		Invalidate: renderSvc.InvalidateAll,
		// The editor's saves and this update take the same lock.
		Exclusive:  ruleSetRepo.Exclusive,
		AutoUpdate: a.officialRulesAuto,
		Compatible: func(before, after []byte) error { return officialRulesCompatible(repos.Node, before, after) },
	})
	httpHandler := httptransport.NewRouter(httptransport.Deps{
		OperationGate: a.operationGate,
		OfficialRules: a.officialRules,
		Async:         dispatcher,
		Cfg:           cfg,
		Repos:         repos,
		GeoRecords:    geoStreaks,
		// The risk view's rows. Optional, so leaving it out would compile —
		// TestBuildWiresTheRiskSignals reads it through the assembled router.
		RiskSignals: riskSignals,
		RiskCenter:  riskCenterSvc,
		// The risk center again, as the bell's count of the accounts that
		// need action now — the queue's own number, so the bell and the
		// queue cannot disagree. Optional like every alert source;
		// TestBuildWiresTheRiskQueueBell reads it through the assembled router.
		RiskQueue:  riskCenterSvc,
		RiskReview: reviewSvc,
		// Optional like RiskQueue, so leaving it out would compile and quietly
		// record every subscription fetch as anonymous.
		DeviceHasher: deviceHasher,
		Pool:         pool,
		// Same service the push path uses, so the capabilities the edit form
		// reports are read through the identical check that gates the write.
		SharedClients: sharedClientSvc,
		// Node enrollment probes a candidate panel that is not in the pool yet.
		// Built here because this is where adapter choice already lives; the
		// transport layer stays free of a concrete adapter import.
		EnrollProbe: func(ctx context.Context, p *domain.XUIPanel) (*ports.ServerStatus, error) {
			cli, err := xuiadapter.New(p)
			if err != nil {
				return nil, err
			}
			return cli.GetServerStatus(ctx)
		},
		Auth:      authSvc,
		SAML:      samlSvc,
		OIDC:      oidcSvc,
		User:      userSvc,
		Group:     groupSvc,
		Node:      nodeSvc,
		Cert:      certSvc,
		Render:    renderSvc,
		Audit:     auditSvc,
		Sync:      syncSvc,
		Traffic:   trafficSvc,
		Mail:      mailSvc,
		Reconcile: reconcileSvc,
		Geo:       geoSvc,
		NodeSync:  nativeSync,
		// The line editor's source address panel and the add-a-refused-source action.
		SourceGuard: sourceguard.NewAdmin(repos.NodeAgent, cloudflareRanges, repos.SourceGuard),
		Fronts:      frontSvc,
		Routes:      routeSvc,
		Legal:       handler.LegalWiring{Service: legalSvc, Store: legalRepo},
		// The access-control API. Optional in the sense that every field left
		// out turns its routes into 503s, so an omission compiles and fails
		// only when the page is opened: TestBuildWiresTheAccessControlAPI.
		Dest: handler.DestWiring{
			AllowlistGroups: destGroups,
			Lists:           destLists, Catalog: destCatalog, Policy: destPolicy, Admin: destAdmin,
			Policies: destRepos.Policies, Exemptions: destRepos.Exemptions, SourceRules: destRepos.SourceRules,
			Users: repos.User, Groups: repos.Group, Nodes: repos.Node, Panels: repos.XUIPanel, Async: dispatcher,
			Hits: destRepos.Hits, Usage: destRepos.Hits,
		},
		// THE SAME INSTANCE THAT INGESTS AND ROLLS UP. Its routes are the read
		// side of the telemetry the server list already shows, and the field is
		// optional so an omission here is silent: the writes and the list keep
		// working while every chart 404s. That is what happened until an
		// end-to-end caught it.
		NodeMetrics:      nodeMetrics,
		NodeAgentUpgrade: nativeUpgrade,
		NodeDiagnostics:  nodeDiagnostics,
		NodeReleases:     nodeReleases,

		NodeInstallTemplate: nodeInstall,
		CoreCatalog:         coreCatalog,
		ServerMigration:     servermigration.New(repos.ServerMigration, coreCatalog),
		SubPerIPPerMin:      sysSettings.SubPerIPPerMin,
		LoginPerIPPerMin:    sysSettings.LoginPerIPPerMin,
	})

	// Health check ticks more often than reconcile because a "node is
	// reachable" answer goes stale fast — admins want a green dot that
	// matches the last few minutes, not the last 15. Default 5 min; tied
	// to the existing traffic-pull cadence since they're both "talk to
	// 3X-UI" passes and admins set one number for the whole panel rhythm.
	healthInterval := time.Duration(sysSettings.CronTrafficPullMinutes) * time.Minute
	if healthInterval <= 0 {
		healthInterval = 5 * time.Minute
	}

	a.traffic = trafficSvc
	a.reconcile = reconcileSvc
	a.user = userSvc
	a.group = groupSvc
	a.node = nodeSvc
	a.cert = certSvc
	a.audit = auditSvc
	a.mail = mailSvc
	a.health = healthSvc
	a.geo = geoSvc
	a.cloudflareRanges = cloudflareRanges
	a.settings = repos.Settings
	a.syncTasks = repos.SyncTask
	a.trafficRepo = repos.Traffic
	a.nodeTraffic = repos.NodeTraffic
	a.transitRepo = repos.Transit
	a.nodeMetrics = nodeMetrics
	a.connHistory = connHistory
	a.flagRecords = flagRecords
	a.riskReviews = riskReviews
	a.destRepos = destRepos
	a.destLists = destLists
	a.destCatalog = destCatalog
	a.destPolicy = destPolicy
	a.destGroups = destGroups
	a.destAudit = destAudit
	a.nativeSync = nativeSync
	// The observe-only risk signals. The worker is handed read-only views and
	// one store that writes only risk_signals (and, in the same transaction,
	// the flag records of what each save changed) — the store built above,
	// the one the router reads, so nothing else is handed its writer.
	// TestBuildWiresTheRiskSignals guards the wiring: a worker left out
	// compiles, and the table just stays empty.
	//
	// The infrastructure set arrives as method values, not as the traffic
	// service: the worker needs "is this PSP's own address", "has the set
	// been built yet" and "which of them are landing nodes", and nothing
	// else that service can do. The login log is handed over as the whole
	// repo, but the worker's field is an interface with List alone; the
	// review store likewise, behind an interface with ListTrusted alone.
	a.risk = risk.New(risk.Deps{
		Users:        repos.User,
		Store:        riskSignals,
		Settings:     repos.ScopedSettings,
		Traffic:      repos.Traffic,
		SubLogs:      repos.SubLog,
		Geo:          geoSvc,
		IsInfra:      trafficSvc.IsInfra,
		InfraLoaded:  trafficSvc.InfraLoaded,
		AuthEvents:   repos.AuthEvent,
		LandingAddrs: trafficSvc.LandingAddresses,
		Trust:        riskReviews,
		// dest_block: the hit table and the recording state of the native
		// nodes, read-only. Left out it compiles and the signal just never
		// has a row: TestBuildJudgesDestBlock.
		Dest: destpolicy.NewRiskView(destpolicy.RiskViewDeps{
			Hits: destRepos.Hits, Policies: destRepos.Policies, Agents: repos.NodeAgent,
			Meta: destRepos.Agents, Clients: repos.PSPClient,
		}),
	})
	a.trafficInterval = time.Duration(sysSettings.CronTrafficPullMinutes) * time.Minute
	// Rollup's gap heartbeat is derived from the poll cadence so a coarse poll
	// interval doesn't make every segment exceed a fixed heartbeat (blank charts).
	a.rollup = rollup.New(db, a.trafficInterval)
	a.repos = repos
	a.saml = samlSvc
	a.xuiPool = pool
	a.reconcileInterval = time.Duration(sysSettings.CronReconcileMinutes) * time.Minute
	a.healthInterval = healthInterval
	a.server = &http.Server{
		Addr:    cfg.Listen,
		Handler: httpHandler,
		// ReadHeaderTimeout caps slow-header attacks (Slowloris on the
		// header phase); ReadTimeout caps slow-body attacks; WriteTimeout
		// caps slow-consumer attacks on the response side. IdleTimeout
		// closes leaked keep-alive sockets.
		//
		// WriteTimeout is intentionally generous (5 min) because rendered
		// subscriptions for users with many nodes + a regenerated rule_set
		// can serialise into a 500 KB+ YAML/Clash blob on a slow uplink.
		// Sub render itself is bounded by 3X-UI HTTP timeouts + the
		// render pipeline; 5 min is a safety net, not a steady-state.
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      5 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20, // 1 MiB
	}
	return a, nil
}

// Run binds the listen socket, then bootstraps the initial admin (if
// missing), starts background workers, and finally serves HTTP until
// the listener stops.
//
// Why bind FIRST: initAdminIfNeeded prints the bootstrap admin password
// via log.Info. If the panel exits before the user can read that line
// (e.g., port already in use, the terminal window closes), the password
// is lost — and the next start sees the row already there, so the
// password is never re-printed. By binding before bootstrap we fail
// fast on the boring errors that would otherwise eat the secret.
func (a *App) Run() error {
	ln, err := net.Listen("tcp", a.server.Addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", a.server.Addr, err)
	}

	if err := initAdminIfNeeded(context.Background(), a.repos); err != nil {
		_ = ln.Close()
		return fmt.Errorf("init admin: %w", err)
	}

	bgCtx := a.bgRootCtx

	// Every background worker runs under safego.GoTracked: the *recover*
	// shield keeps a single nil-deref / map race in a 3X-UI response from
	// tearing the panel down, and the WaitGroup lets Shutdown drain them
	// before the process exits.
	a.saml.StartMetadataRefresh(bgCtx, &a.bgWG)
	// Boot-time 3X-UI compat probe: fire once on startup so an unexpected
	// version surfaces in boot logs immediately rather than waiting for
	// the first traffic-poll cycle. Subsequent re-probes piggyback the
	// traffic poll loop (see runTrafficLoop) — no independent ticker, the
	// cadence naturally matches "PSP is talking to every panel anyway".
	safego.GoTracked(&a.bgWG, "boot-version-probe", func() {
		// Share the single-flight guard with the traffic-loop reprobe: a slow
		// boot probe (many unreachable panels × 10s GetServerStatus) could still
		// be walking when the first traffic tick fires and launch a second
		// concurrent per-panel walk. Benign (idempotent reads + writes) but the
		// guard's documented intent is "no overlapping probes".
		if !a.compatProbeInflight.CompareAndSwap(false, true) {
			return
		}
		defer a.compatProbeInflight.Store(false)
		a.probePanelVersionsOnce(bgCtx)
	})
	safego.GoTracked(&a.bgWG, "sync-task-loop", func() { a.runSyncTaskLoop(bgCtx) })
	// V3-transitional: kick off the silent shared-client migration. Only enqueues
	// per-user tasks for users still on the legacy per-node model; the sync-task
	// loop (started above) drains them with backoff. Self-regulating + deduped, so
	// it's a cheap no-op once every install has migrated. Removed at V4.
	safego.GoTracked(&a.bgWG, "shared-migration-boot", func() {
		if a.user == nil {
			return
		}
		var n int
		err := a.operationGate.RunRead(bgCtx, func(ctx context.Context) error {
			var err error
			n, err = a.user.EnqueueSharedMigration(ctx)
			return err
		})
		if err != nil {
			log.Warn("shared-client migration enqueue failed", "err", err)
		} else if n > 0 {
			log.Info("shared-client migration started", "users_enqueued", n)
		}
		// Poll until every user has migrated (0 ownership rows) and DROP the retired
		// user_xui_clients table — v3.9.0 removes it for real, not just empties it.
		// done=true (dropped / fresh install / already gone) breaks out; otherwise
		// re-check while the queue drains. bgCtx cancels on shutdown.
		// Each re-check is shielded (pollUntilDone): one panic is logged and the
		// poll tries again a minute later instead of ending, which would leave
		// the retired table undropped and skip the heal below.
		pollUntilDone(bgCtx, "shared-migration-boot", time.Minute, func(ctx context.Context) bool {
			var done bool
			err := a.operationGate.RunRead(ctx, func(ctx context.Context) error {
				var err error
				done, err = a.repos.Ownership.DropIfMigrated(ctx)
				return err
			})
			if err != nil {
				log.Warn("shared-client migration table drop", "err", err)
				return false
			}
			return done
		})
		if bgCtx.Err() != nil {
			return
		}
		// One heal pass AFTER the migration has fully drained. Running it earlier
		// (concurrently with the migrate-task drain) had the boot heal and the
		// per-user migrate task mutate the SAME client at once; 3X-UI's client
		// endpoints reject concurrent same-client writes ("email already in use" /
		// "UNIQUE constraint failed: client_inbounds"). Per-email write locks now
		// serialize those, but draining first avoids the contention entirely. The
		// heal's real job here is a PRIOR shared-model upgrade (e.g. beta.2) whose
		// already-migrated clients have 0 ownership rows — so the drain returns
		// immediately and the heal runs at once; the reconcile-loop heal is the
		// steady-state backstop. No-op-skips keep it read-only when there's no drift.
		var healed int
		err = a.operationGate.RunRead(bgCtx, func(ctx context.Context) error {
			var err error
			healed, err = a.user.HealSharedClients(ctx)
			return err
		})
		if err != nil {
			log.Warn("shared-client boot heal", "repaired", healed, "err", err)
		} else if healed > 0 {
			log.Info("shared-client boot heal pass", "verified_or_repaired", healed)
		}
	})
	safego.GoTracked(&a.bgWG, "audit-cleanup-loop", func() { a.runAuditCleanupLoop(bgCtx) })
	safego.GoTracked(&a.bgWG, "geo-update-loop", func() { a.runGeoUpdateLoop(bgCtx) })
	if a.cloudflareRanges != nil {
		// Once a day; a restart within a day of the last fetch waits out the rest.
		safego.GoTracked(&a.bgWG, "cloudflare-ranges-loop", func() { a.cloudflareRanges.Run(bgCtx, time.Minute) })
	}
	safego.GoTracked(&a.bgWG, "traffic-loop", func() { a.runTrafficLoop(bgCtx) })
	safego.GoTracked(&a.bgWG, "infra-address-loop", func() { a.runInfraAddressLoop(bgCtx) })
	safego.GoTracked(&a.bgWG, "risk-signal-loop", func() {
		a.runRiskLoop(bgCtx, guardedInterval("risk-signal-loop/first-delay", riskFirstDelayFrom(ports.UISettings{}, nil), func() time.Duration { return a.riskFirstDelay(bgCtx) }))
	})
	safego.GoTracked(&a.bgWG, "mail-loop", func() { a.runMailLoop(bgCtx) })
	safego.GoTracked(&a.bgWG, "reconcile-loop", func() { a.runReconcileLoop(bgCtx) })
	safego.GoTracked(&a.bgWG, "health-loop", func() { a.runHealthLoop(bgCtx) })
	safego.GoTracked(&a.bgWG, "cert-renewal-loop", func() { a.runCertRenewalLoop(bgCtx) })
	// The hit-ingest worker. On shutdown it finishes the queue on a context that
	// is not cancelled, so the last batches are stored and not thrown away; that
	// is why it is tracked and Shutdown waits for it AFTER the server has drained
	// (the requests still in flight can enqueue until then).
	safego.GoTracked(&a.bgWG, "dest-audit-ingest", func() { a.destAudit.Run(bgCtx) })
	safego.GoTracked(&a.bgWG, "dest-list-refresh", func() {
		a.runDestListRefreshLoop(bgCtx, destRefreshFirstDelay, destRefreshMaxWait)
	})
	safego.GoTracked(&a.bgWG, "official-rules-update", func() {
		a.runOfficialRulesLoop(bgCtx, officialRulesFirstDelay, officialRulesEvery, a.officialRules.AutoTick)
	})
	return a.server.Serve(ln)
}

func (a *App) runHealthLoop(ctx context.Context) {
	if a.health == nil {
		return
	}
	log.Info("node health check loop started", "interval", a.healthInterval.String())
	// Each iteration's work runs under a Guard so one panic is logged and the
	// loop carries on to the next tick (see safego.Guard); the interval re-read
	// has its own so it still runs on a tick whose check panicked.
	checkGuard := safego.NewGuard("health-loop")
	intervalGuard := safego.NewGuard("health-loop/interval")
	// Run once immediately so the first health dots appear without waiting a full
	// interval (mirrors the old health.Service.Loop initial run).
	checkGuard.Run(func() {
		if err := a.operationGate.RunRead(ctx, a.health.CheckOnce); err != nil && ctx.Err() == nil {
			log.Warn("health checker initial run", "err", err)
		}
	})
	t := time.NewTicker(a.healthInterval)
	defer t.Stop()
	for {
		// Re-read the interval each cycle so an admin's change takes effect WITHOUT
		// a restart — consistent with the geo/cert loops. Health shares the traffic
		// pull cadence (CronTrafficPullMinutes); on a settings-load failure the
		// ticker just keeps its current interval.
		intervalGuard.Run(func() {
			if set, err := a.settings.Load(ctx, ports.UISettings{}); err == nil && set.CronTrafficPullMinutes > 0 {
				t.Reset(time.Duration(set.CronTrafficPullMinutes) * time.Minute)
			}
		})
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			checkGuard.Run(func() {
				if err := a.operationGate.RunRead(ctx, a.health.CheckOnce); err != nil && ctx.Err() == nil {
					log.Warn("health checker tick", "err", err)
				}
			})
		}
	}
}

// probePanelVersionsOnce hits /panel/api/server/status on every configured
// panel sequentially, records the version snapshot via UpdateVersion, and
// logs Warn for any compat mismatch. Sequential rather than parallel — there
// are typically only a handful of panels; parallelism would complicate
// per-panel timeout handling without a meaningful win. Failures are tolerated:
// an unreachable panel just gets its versions cleared and a Warn line, the
// remaining panels continue.
func (a *App) probePanelVersionsOnce(ctx context.Context) {
	ctx, release, admissionErr := a.operationGate.Read(ctx)
	if admissionErr != nil {
		return
	}
	defer release()
	if a.xuiPool == nil || a.repos.XUIPanel == nil {
		return
	}
	panels, err := a.repos.XUIPanel.List(ctx)
	if err != nil {
		log.Warn("compat probe: list panels", "err", err)
		return
	}
	if len(panels) == 0 {
		return
	}
	log.Debug("compat probe tick", "panel_count", len(panels))
	// The latest-3X-UI tag IS fetched proactively here: one PSP-wide GitHub
	// query drives every panel's ⋮ "update available" badge, and nothing local
	// signals that a new upstream release exists to react to. Single-flight + a
	// 30-min throttle keep it cheap. 10 s budget; GitHub API is sub-second.
	//
	// The compat (v3.json) tested range is NOT fetched here — it's REACTIVE:
	// only a panel whose probed version falls outside the cached range pulls the
	// manifest (see the per-panel CheckXUI block below). A supported fleet makes
	// zero GitHub compat calls; the active range comes from the on-disk compat
	// cache loaded at boot.
	latestCtx, latestCancel := context.WithTimeout(ctx, 10*time.Second)
	if rerr := version.RefreshLatestXUI(latestCtx); rerr != nil {
		log.Debug("compat probe: refresh latest 3X-UI failed (offline / rate limited?)", "err", rerr)
	}
	latestCancel()
	// Same cheap PSP-wide GitHub query for OUR own latest STABLE release — drives
	// the admin psp_upgrade nudge. Throttled (30 min) + single-flight inside.
	pspCtx, pspCancel := context.WithTimeout(ctx, 10*time.Second)
	if rerr := version.RefreshLatestPSP(pspCtx); rerr != nil {
		log.Debug("compat probe: refresh latest PSP failed (offline / rate limited?)", "err", rerr)
	}
	pspCancel()
	for _, p := range panels {
		if ctx.Err() != nil {
			return
		}
		// This worker enforces the published 3X-UI compatibility range. Other
		// adapters expose their own status but must not be evaluated as 3X-UI.
		if domain.NormalizePanelKind(p.Kind) != domain.PanelKind3XUI {
			continue
		}
		c, err := a.xuiPool.Get(p.ID)
		if err != nil {
			log.Warn("compat probe: pool get", "panel_id", p.ID, "panel_name", p.Name, "err", err)
			continue
		}
		probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		status, err := c.GetServerStatus(probeCtx)
		cancel()
		now := time.Now()
		if err != nil {
			log.Warn("compat probe failed", "panel_id", p.ID, "panel_name", p.Name, "err", err)
			// Record only the timestamp — preserves the last-known-good
			// panel_version / xray_version so a transient probe failure
			// (network blip, panel restart in progress) doesn't wipe
			// the UI's stale-but-useful snapshot. UI consults
			// version_checked_at to display freshness.
			if uerr := a.repos.XUIPanel.UpdateVersionCheckedAt(ctx, p.ID, now); uerr != nil {
				log.Warn("compat probe: write checked-at", "panel_id", p.ID, "err", uerr)
			}
			continue
		}
		compatStatus := version.CheckXUI(status.PanelVersion)
		if compatStatus != version.CompatSupported {
			// Reactive compat fetch: this panel isn't in the cached tested
			// range — the published range may have been bumped to cover it.
			// Pull the manifest (throttled, so multiple mismatched panels in one
			// tick collapse to a single GitHub fetch) and re-evaluate before we
			// log a warning. Steady state (all panels supported) never gets here,
			// so a healthy fleet makes zero compat fetches.
			rc, rcCancel := context.WithTimeout(ctx, 10*time.Second)
			if rerr := version.RefreshRemoteCompat(rc, "", false); rerr != nil {
				log.Debug("compat probe: reactive refresh failed (offline / rate limited?)", "err", rerr)
			}
			rcCancel()
			compatStatus = version.CheckXUI(status.PanelVersion)
		}
		switch compatStatus {
		case version.CompatSupported:
			// Supported is the steady state on every 10-min tick; keep it
			// at Debug so a healthy fleet doesn't fill logs. Admin who
			// wants to see "yes, the probe ran ok" can flip PSP_LOG_LEVEL.
			log.Debug("panel version ok",
				"panel_id", p.ID, "panel_name", p.Name,
				"panel_version", status.PanelVersion,
				"xray_version", status.XrayVersion,
				"xray_state", status.XrayState)
		default:
			log.Warn("panel compat warning",
				"panel_id", p.ID, "panel_name", p.Name,
				"panel_version", status.PanelVersion,
				"xray_version", status.XrayVersion,
				"xray_state", status.XrayState,
				"compat", compatStatus.String(),
				"detail", version.CompatMessage(status.PanelVersion, compatStatus))
		}
		a.recordProbedPanelVersion(ctx, p, status, now)
		// Rides the same tick and the same authenticated client. One extra GET
		// against a panel we are already talking to, once per traffic poll
		// (cron_traffic_pull_minutes, default 5).
		a.probeIPLimitEnforcement(ctx, p, c, now)
	}
}

// recordProbedPanelVersion is shared by the boot and periodic probe paths. Its
// convergence decision intentionally uses only the trusted current observation,
// not a one-shot version transition: an installation may already have 26.9.8+
// stored when this PSP first starts, and repeating the idempotent operation is
// what retries partial failures.
func (a *App) recordProbedPanelVersion(ctx context.Context, panel *domain.XUIPanel, status *ports.ServerStatus, now time.Time) {
	if panel == nil || status == nil {
		return
	}
	if err := a.repos.XUIPanel.UpdateVersion(ctx, panel.ID, status.PanelVersion, status.XrayVersion, &now); err != nil {
		log.Warn("compat probe: write version", "panel_id", panel.ID, "err", err)
		return
	}
	if xraycompat.RequiresMLKEMFirst(status.XrayVersion) && a.node != nil {
		changed, err := a.node.NormalizeRealityFingerprintsForPanel(ctx, panel.ID, status.XrayVersion)
		if err != nil {
			log.Warn("compat probe: normalize REALITY fingerprints", "panel_id", panel.ID, "changed", changed, "err", err)
		} else if changed > 0 {
			log.Info("normalized REALITY fingerprints for observed Xray version", "panel_id", panel.ID, "nodes", changed)
		}
	}
	if panel.XrayVersion != status.XrayVersion && a.render != nil {
		// The compatibility transition changes Mihomo's explicit ML-KEM option.
		// Drop the render cache as soon as an out-of-band core change is observed.
		a.render.InvalidateAll()
	}
}

// probeIPLimitEnforcement asks one node whether the concurrent-IP cap PSP
// pushes to it can do anything, and records the answer.
//
// This is the only way to know. limitIp is accepted, stored and read back
// identically by a node that bans and one that does not — the difference lives
// in a binary on the box and an environment variable, neither of which any
// other call PSP makes can see. Left unprobed, an admin sets a cap, the write
// succeeds, the UI shows the value, and nothing is ever limited.
//
// Observation only, like the version probe beside it: nothing here changes a
// push, a capability, or a user.
func (a *App) probeIPLimitEnforcement(ctx context.Context, p *domain.XUIPanel, cli any, now time.Time) {
	reader, ok := cli.(ports.Fail2banReader)
	if !ok {
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	st, err := reader.GetFail2banStatus(probeCtx)
	cancel()

	state := domain.IPLimitEnforcementUnknown
	switch {
	case errors.Is(err, ports.ErrXUIEndpointUnsupported):
		// Panel predates 3.7.0, which added the route. Its own state, not a
		// fault: such a node may well be enforcing perfectly, and telling its
		// operator to install fail2ban would train them to ignore the warning
		// that matters. Kept apart from unknown so the UI can stay quiet here
		// while still flagging a panel that should have answered and did not.
		state = domain.IPLimitEnforcementUnsupported
		log.Debug("ip-cap probe: panel has no fail2ban status route (pre-3.7.0)",
			"panel_id", p.ID, "panel_name", p.Name, "panel_version", p.PanelVersion)
	case err != nil:
		// Keep the last answer. A blip must not turn "enforced" into "unknown":
		// unknown is what an operator sees when the probe itself is broken, and
		// manufacturing it here would send them after the wrong fault. The
		// stored timestamp stays put, so the staleness is visible instead.
		log.Debug("ip-cap probe failed; keeping the last known state",
			"panel_id", p.ID, "panel_name", p.Name,
			"state", string(p.IPLimitEnforcement), "err", err)
		return
	default:
		state = domain.ClassifyIPLimit(*st)
	}

	metrics.IPLimitEnforcementTotal.With(string(state)).Inc()

	changed := state != p.IPLimitEnforcement
	if state.Actionable() {
		_, warned := a.ipLimitWarnedOnce.LoadOrStore(p.ID, struct{}{})
		if changed || !warned {
			log.Warn("node cannot enforce the concurrent-IP cap; limits pushed here are stored and ignored",
				"panel_id", p.ID, "panel_name", p.Name, "state", string(state),
				"fix", ipLimitEnforcementFix(state))
		}
	} else if changed {
		// A recovery is worth a line of its own, and clearing the once-flag
		// means a later regression warns again instead of being swallowed.
		a.ipLimitWarnedOnce.Delete(p.ID)
		log.Info("node ip-cap enforcement changed",
			"panel_id", p.ID, "panel_name", p.Name,
			"from", string(p.IPLimitEnforcement), "to", string(state))
	}

	if uerr := a.repos.XUIPanel.UpdateIPLimitEnforcement(ctx, p.ID, state, now); uerr != nil {
		log.Warn("ip-cap probe: write state", "panel_id", p.ID, "err", uerr)
	}
}

// ipLimitEnforcementFix names the one thing to change on the node, because
// "not_installed" and "disabled" have different remedies and the disabled case
// is a trap: XUI_ENABLE_FAIL2BAN=1 reads as "on" and turns enforcement off.
func ipLimitEnforcementFix(state domain.IPLimitEnforcement) string {
	switch state {
	case domain.IPLimitEnforcementDisabled:
		return "unset XUI_ENABLE_FAIL2BAN on the node, or set it to the literal string true"
	case domain.IPLimitEnforcementNotInstalled:
		return "install fail2ban on the node"
	}
	return ""
}

func (a *App) runMailLoop(ctx context.Context) {
	interval := time.Hour
	t := time.NewTicker(interval)
	defer t.Stop()
	log.Info("mail reminder loop started", "interval", interval.String())
	// Reminders and the retry queue are separate shields: a panic while building
	// a reminder must not stop the due mail tasks from being retried this tick.
	reminderGuard := safego.NewGuard("mail-loop/reminders")
	taskGuard := safego.NewGuard("mail-loop/tasks")
	for {
		if a.mail != nil {
			reminderGuard.Run(func() {
				if err := a.mail.ProcessReminders(ctx); err != nil {
					log.Warn("mail reminders", "err", err)
				}
			})
			// Process due mail notification tasks (retries). 20 is the batch
			// size; the run drains batches up to the mailer's per-run cap.
			taskGuard.Run(func() {
				if err := a.mail.ProcessDueMailTasks(ctx, 20); err != nil {
					log.Warn("mail tasks", "err", err)
				}
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// runGeoUpdateLoop keeps the offline geo database current when auto-update is
// enabled. Required for MaxMind's 30-day EULA. Checks at startup (after a short
// delay so boot isn't blocked on an external download) then on the admin-
// configured interval (geo_ip_update_interval_hours, re-read each cycle so a
// change takes effect without a restart); each pass only downloads a PUBLIC
// database — no user IPs are involved.
func (a *App) runGeoUpdateLoop(ctx context.Context) {
	if a.geo == nil {
		return
	}
	// Small initial delay so a fresh boot serves quickly before the first fetch.
	select {
	case <-ctx.Done():
		return
	case <-time.After(30 * time.Second):
	}
	// The ticker interval is Reset from settings each cycle (the loader floors
	// the value at 1h); the initial value here is irrelevant since we Reset
	// before the first wait below.
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	guard := safego.NewGuard("geo-update-loop")
	for {
		var set ports.UISettings
		err := errors.New("geo update pass panicked") // what a panicking pass leaves: the default interval below
		guard.Run(func() {
			var lerr error
			set, lerr = a.settings.Load(ctx, ports.UISettings{})
			err = lerr
			if err == nil && set.GeoIPEnabled && set.GeoIPAutoUpdate {
				// StartUpdate runs the download in the background and shares the
				// updater's single-flight guard with the manual "update now" button,
				// so the two can't race on the .part temp file. Success/failure is
				// logged inside StartUpdate; "already running" just means a manual
				// refresh is in flight, so skip this tick.
				if uerr := a.geo.StartUpdate(); uerr != nil {
					log.Info("geo auto-update skipped", "reason", uerr)
				}
			}
		})
		// Outside the shield: the Reset below runs on a panicking tick too.
		interval := 12 * time.Hour
		if err == nil && set.GeoIPUpdateIntervalHours >= 1 {
			interval = time.Duration(set.GeoIPUpdateIntervalHours) * time.Hour
		}
		t.Reset(interval)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// The official rules loop's cadence. It wakes often and cheaply: the service
// itself decides when the rules repository is asked (at most every six hours,
// and never in manual mode), so the short wake is only how soon a change of
// the mode setting is noticed.
const (
	officialRulesFirstDelay = 90 * time.Second
	officialRulesEvery      = 30 * time.Minute
)

// officialRulesCompatible refuses a rewrite of the default rule set that would
// give it a proxy group fault it does not have now: a member left pointing at
// a group the new rules no longer have (it would be skipped, and a group left
// without members falls back to DIRECT), or a loop closed by a group the new
// rules bring back. The rules change; the members and options do not, so this
// is where the two can stop fitting.
func officialRulesCompatible(nodeRepo ports.NodeRepo, before, after []byte) error {
	was, err := yamladapter.ParseRuleSet(before)
	if err != nil {
		return fmt.Errorf("the installed rule set does not parse: %w", err)
	}
	will, err := yamladapter.ParseRuleSet(after)
	if err != nil {
		return fmt.Errorf("the new rule set does not parse: %w", err)
	}
	// Without the nodes the check still stands: what a missing node list
	// changes (members that name a node) reads the same on both sides, and
	// only a difference between the two refuses. So a database hiccup does
	// not turn into a refused release.
	nodes, _ := nodeRepo.List(context.Background())
	issues := render.NewProxyGroupIssues(was, will, nodes)
	if len(issues) == 0 {
		return nil
	}
	const shown = 3
	parts := make([]string, 0, shown)
	for _, issue := range issues[:min(len(issues), shown)] {
		if issue.Code == "cycle" {
			// The inspector names whichever group its walk met the loop
			// from, often one merely leading into it: no name is better
			// than a wrong one.
			parts = append(parts, issue.Message)
			continue
		}
		parts = append(parts, issue.Group+": "+issue.Message)
	}
	more := ""
	if len(issues) > shown {
		more = fmt.Sprintf(" (and %d more)", len(issues)-shown)
	}
	return fmt.Errorf("it would leave proxy group settings that no longer fit: %s%s", strings.Join(parts, "; "), more)
}

// officialRulesAuto reports whether the official rule set is updated without
// anybody asking: the ruleset_update_mode setting as stored now.
func (a *App) officialRulesAuto(ctx context.Context) bool {
	s, err := a.repos.Settings.Load(ctx, ports.UISettings{})
	return err == nil && s.RuleSetUpdateMode == officialrules.ModeAuto
}

// runOfficialRulesLoop calls tick (officialrules.Service.AutoTick) now and
// then. It runs under the operation gate like the other background passes, so
// a restore or upgrade in progress keeps it from writing.
func (a *App) runOfficialRulesLoop(ctx context.Context, firstDelay, every time.Duration, tick func(context.Context)) {
	t := time.NewTimer(firstDelay)
	defer t.Stop()
	guard := safego.NewGuard("official-rules-update")
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		guard.Run(func() {
			err := a.operationGate.RunRead(ctx, func(ctx context.Context) error {
				tick(ctx)
				return nil
			})
			if err != nil && ctx.Err() == nil {
				log.Warn("official rules update pass", "err", err)
			}
		})
		t.Reset(every)
	}
}

// The refresh loop's cadence. The first pass waits a little so a fresh boot
// serves before it fetches; afterwards the loop sleeps the list refresh
// interval (dest_list_refresh_hours, re-read before every sleep) but never more
// than destRefreshMaxWait, so SHORTENING the setting takes effect within an
// hour without a restart, as the interval-liveness table promises for the
// other re-read loops. Lists are fetched only when older than the interval, so
// waking more often than it costs nothing.
const (
	destRefreshFirstDelay = 45 * time.Second
	destRefreshMaxWait    = time.Hour
)

// runDestListRefreshLoop is the dest-list-refresh loop: each pass refreshes the
// remote lists that are due, probes the upstream geosite release (applying it
// in auto mode) and notices a replaced GeoIP database (destlist.RefreshDue).
// It runs under the operation gate like the other background passes, so a
// restore or upgrade in progress keeps it from writing.
func (a *App) runDestListRefreshLoop(ctx context.Context, firstDelay, maxWait time.Duration) {
	if a.destLists == nil {
		return
	}
	select {
	case <-ctx.Done():
		return
	case <-time.After(firstDelay):
	}
	t := time.NewTimer(time.Hour) // Reset below before the first wait.
	defer t.Stop()
	log.Info("destination list refresh loop started")
	guard := safego.NewGuard("dest-list-refresh")
	waitGuard := safego.NewGuard("dest-list-refresh/interval")
	for {
		guard.Run(func() {
			err := a.operationGate.RunRead(ctx, func(ctx context.Context) error {
				a.destLists.RefreshDue(ctx)
				a.sweepExpiredExemptions(ctx)
				a.pruneAgentCaches(ctx)
				return nil
			})
			if err != nil && ctx.Err() == nil {
				log.Warn("destination list refresh pass", "err", err)
			}
		})
		// A panic reading the interval falls back to the cap, the shortest wait
		// this loop ever takes, so the loop retries soon rather than never.
		wait := maxWait
		waitGuard.Run(func() { wait = min(a.destLists.RefreshInterval(ctx), maxWait) })
		t.Reset(wait)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// sweepExpiredExemptions deletes the access-control exemptions that have
// expired. The published policy already leaves an expired exemption out (a
// publish skips it), but the row keeps showing as "expired" until this removes
// it, and removing it advances the generation, so the change is the same one the
// admin's own delete would be. It rides the refresh loop (every pass is at most
// an hour apart), which is why an exemption lapses at most an hour plus a
// debounce window after its expiry.
func (a *App) sweepExpiredExemptions(ctx context.Context) {
	if a.destRepos == nil {
		return
	}
	n, err := a.destRepos.Exemptions.DeleteExpired(ctx, time.Now())
	if err != nil {
		log.Warn("destination exemption cleanup", "err", err)
		return
	}
	if n > 0 {
		log.Info("destination exemptions expired", "count", n)
	}
}

// pruneAgentCaches drops the per-agent caches of the policy compiler and the
// node-sync config cache for agents that no longer exist.
func (a *App) pruneAgentCaches(ctx context.Context) {
	agents, err := a.repos.NodeAgent.List(ctx)
	if err != nil {
		return
	}
	live := make(map[string]bool, len(agents))
	for _, ag := range agents {
		live[ag.AgentID] = true
	}
	if a.destPolicy != nil {
		a.destPolicy.PruneAgents(live)
	}
	if a.nativeSync != nil {
		a.nativeSync.PruneAgents(live)
	}
}

// runCertRenewalLoop periodically scans PSP-managed certificates and enqueues a
// renewal (cert_renew sync-task) for any that have crossed the hybrid threshold.
// The heavy ACME work runs in the sync-task processor; this loop only scans +
// enqueues. Interval (and the renew-before-days threshold) are re-read from
// settings each cycle, so cadence changes take effect without a restart.
func (a *App) runCertRenewalLoop(ctx context.Context) {
	if a.cert == nil {
		return
	}
	// Brief initial delay so a fresh boot serves quickly before the first scan.
	select {
	case <-ctx.Done():
		return
	case <-time.After(30 * time.Second):
	}
	t := time.NewTicker(time.Hour) // Reset from settings below before the first wait.
	defer t.Stop()
	log.Info("cert renewal loop started")
	guard := safego.NewGuard("cert-renewal-loop")
	for {
		var set ports.UISettings
		err := errors.New("cert renewal pass panicked") // what a panicking pass leaves: the default interval below
		guard.Run(func() {
			var lerr error
			set, lerr = a.settings.Load(ctx, ports.UISettings{})
			err = lerr
			if err == nil {
				a.cert.SetRenewBeforeDays(set.CertRenewBeforeDays)
				if serr := a.operationGate.RunRead(ctx, a.cert.ScanDueRenewals); serr != nil {
					log.Warn("cert renewal scan", "err", serr)
				}
			}
		})
		// Outside the shield: the Reset below runs on a panicking tick too.
		interval := 12 * time.Hour
		if err == nil && set.CertRenewCheckIntervalHours >= 1 {
			interval = time.Duration(set.CertRenewCheckIntervalHours) * time.Hour
		}
		t.Reset(interval)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (a *App) runAuditCleanupLoop(ctx context.Context) {
	interval := time.Hour
	t := time.NewTicker(interval)
	defer t.Stop()
	log.Info("audit cleanup loop started", "interval", interval.String())
	guards := guardSet{}
	for {
		runCleanupPasses(guards, a.cleanupPasses(ctx))
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// cleanupRollupPass names the traffic rollup that the raw-snapshot prune
// depends on (see cleanupPasses).
const cleanupRollupPass = "traffic-rollup"

// cleanupPass is one step of the hourly cleanup. dependsOn names an earlier pass
// whose panic in the same tick makes this one skip.
type cleanupPass struct {
	name      string
	run       func()
	dependsOn string
}

// cleanupPasses is the hourly cleanup in its original order. Each pass runs
// under its own Guard, so one panicking pass does not skip the rest; the only
// coupling is the one that protects history:
//
//   - pruneTrafficSnapshots deletes the raw 5-minute snapshot rows (user and
//     node) that the traffic rollup aggregates into the hourly tables. It is
//     skipped for a tick in which that rollup panicked, so a raw row is never
//     deleted that was not downsampled (the first tick after boot would
//     otherwise lose data older than rawTrafficRetentionDays). It also holds
//     the hourly-table retention prune, which is skipped with it: harmless, it
//     runs again next hour.
//   - the node host-metric rollup and its prune are ONE call
//     (nodeMetrics.RollupAndPrune), so they cannot be separated and sit in a
//     single pass: a panic inside it ends that call, never leaving a prune
//     that ran without its rollup.
//
// Every other prune reads and deletes its own table with no rollup behind it.
func (a *App) cleanupPasses(ctx context.Context) []cleanupPass {
	return []cleanupPass{
		{name: "node-metrics", run: func() {
			if a.nodeMetrics != nil {
				if err := a.nodeMetrics.RollupAndPrune(ctx, time.Now().UTC()); err != nil && ctx.Err() == nil {
					log.Warn("node host metric maintenance failed", "err", err)
				}
			}
		}},
		{name: cleanupRollupPass, run: func() { a.runRollup(ctx) }},
		{name: "audit", run: func() { a.pruneAudit(ctx) }},
		{name: "auth-events", run: func() { a.pruneAuthEvents(ctx) }},
		{name: "auth-tokens", run: func() { a.pruneAuthTokens(ctx) }},
		{name: "saml-replay", run: func() { a.pruneSAMLReplay(ctx) }},
		{name: "saml-requests", run: func() { a.pruneSAMLRequests(ctx) }},
		{name: "sync-tasks", run: func() { a.pruneSyncTasks(ctx) }},
		{name: "traffic-snapshots", run: func() { a.pruneTrafficSnapshots(ctx) }, dependsOn: cleanupRollupPass},
		{name: "mail-sent", run: func() { a.pruneMailSent(ctx) }},
		{name: "sub-logs", run: func() { a.pruneSubLogs(ctx) }},
		{name: "connection-history", run: func() { a.pruneConnectionHistory(ctx) }},
		{name: "flag-records", run: func() { a.pruneFlagRecords(ctx) }},
		{name: "risk-reviews", run: func() { a.pruneRiskReviews(ctx) }},
		{name: "legal-consents", run: func() { a.pruneLegalConsents(ctx) }},
		{name: "dest-rows", run: func() { a.pruneDestRows(ctx) }},
		{name: "cert-events", run: func() { a.pruneCertEvents(ctx) }},
	}
}

// guardSet holds one Guard per named pass, kept across ticks so each pass has its
// own consecutive-panic count.
type guardSet map[string]*safego.Guard

func (g guardSet) run(name string, fn func()) (panicked bool) {
	gd := g[name]
	if gd == nil {
		gd = safego.NewGuard("audit-cleanup-loop/" + name)
		g[name] = gd
	}
	return gd.Run(fn)
}

// runCleanupPasses runs the passes in order, each under its own guard, and skips
// a pass whose dependsOn pass panicked earlier in this same call.
func runCleanupPasses(guards guardSet, passes []cleanupPass) {
	panicked := map[string]bool{}
	for _, p := range passes {
		if p.dependsOn != "" && panicked[p.dependsOn] {
			log.Warn("cleanup pass skipped: the pass it depends on panicked this tick",
				"pass", p.name, "depends_on", p.dependsOn)
			continue
		}
		if guards.run(p.name, p.run) {
			panicked[p.name] = true
		}
	}
}

// pollUntilDone calls check every wait until it reports done or ctx ends. The
// first check runs at once. Each check is shielded: a panic is logged and counts
// as "not done yet", so the next wait re-checks instead of the poll ending.
func pollUntilDone(ctx context.Context, name string, wait time.Duration, check func(context.Context) bool) {
	guard := safego.NewGuard(name)
	for {
		done := false
		guard.Run(func() { done = check(ctx) })
		if done {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// guardedInterval reads a loop's first interval before its ticker exists: a
// panic in the read falls back to fallback instead of ending the loop at boot.
func guardedInterval(name string, fallback time.Duration, read func() time.Duration) time.Duration {
	d := fallback
	safego.Run(name, func() { d = read() })
	return d
}

// pruneDestRows ages the destination-rule hit records out and deletes what a
// deleted account or panel left, with pruneConnectionHistory's rules and for its
// reasons:
//
//   - Retention is dest.hit_retention_days (30 by default, 1..365), and the
//     allowlist trial rows go at dest.trial_retention_days (7, 1..30, never
//     longer than the hits). 0 is the default and never "for ever": these are
//     records of where people went. The cutoffs are aligned down to a whole UTC
//     hour, so a partly-aged hour is never half-deleted.
//   - An unreadable setting skips the retention pass (with a Warn) rather than
//     pruning at the default: an admin who keeps a year would lose most of it to
//     one failed read, and the next hour retries. The orphan purge, which needs
//     no setting, still runs.
//   - Per-site usage goes at dest.usage_retention_days (7, 1..30; 0 is the
//     default, never "for ever"). Switching a node's usage recording off does not
//     delete what it recorded: the rows age out here.
//   - Batch markers go at a day: they only exist to catch a re-sent batch.
//
// Nothing here logs a destination, an account or an address: only counts.
func (a *App) pruneDestRows(ctx context.Context) {
	if a.destRepos == nil || a.destRepos.Hits == nil {
		return
	}
	hits := a.destRepos.Hits
	settingsOK := true
	var set ports.UISettings
	if a.settings != nil {
		loaded, err := a.settings.Load(ctx, ports.UISettings{})
		if err != nil {
			log.Warn("destination hit cleanup load settings; retention pass skipped", "err", err)
			settingsOK = false
		}
		set = loaded
	}
	count := func(table string, n int64, err error) {
		switch {
		case err != nil:
			log.Warn("destination hit cleanup", "table", table, "err", err)
		case n > 0:
			metrics.DestPrunedRowsTotal.With(table).Add(n)
			log.Info("destination hit cleanup", "table", table, "deleted", n)
		}
	}
	now := time.Now().UTC()
	if settingsOK {
		eff := ports.AccessControlEffectiveOf(set)
		hitCutoff := now.Add(-eff.HitRetention()).Truncate(time.Hour).UnixMilli()
		usageCutoff := now.Add(-eff.UsageRetention()).Truncate(time.Hour).UnixMilli()
		trialCutoff := now.Add(-eff.TrialRetention()).Truncate(time.Hour).UnixMilli()
		// The trial rows first: they are the subset with the shorter life.
		n, err := hits.PruneTrial(ctx, trialCutoff)
		count(metrics.DestPruneTrial, n, err)
		n, err = hits.PruneHits(ctx, hitCutoff)
		count(metrics.DestPruneHits, n, err)
		// Per-site usage has its own retention (7 days by default, 1..30), which
		// neither follows nor is capped by the hits'.
		n, err = hits.PruneUsage(ctx, usageCutoff)
		count(metrics.DestPruneUsage, n, err)
		// The loss counters live as long as the hits they qualify.
		if _, err := hits.PruneDrops(ctx, hitCutoff); err != nil {
			log.Warn("destination hit cleanup", "table", "drops", "err", err)
		}
	}
	n, err := hits.PruneBatches(ctx, now.Add(-domain.AuditBatchMarkerRetention))
	count(metrics.DestPruneBatches, n, err)
	n, err = hits.PruneOrphans(ctx)
	count(metrics.DestPruneOrphans, n, err)
}

// runRollup is the hourly cleanup loop's rollup-before-prune pass: a full
// backfill the first time in a process, afterwards only the buckets that can
// have changed since the previous pass (rollup.RollupBeforePrune).
func (a *App) runRollup(ctx context.Context) {
	if a.rollup == nil {
		return
	}
	if err := a.rollup.RollupBeforePrune(ctx); err != nil {
		log.Warn("traffic rollup", "err", err)
	}
}

// runRollupRecent re-emits only the last few hourly buckets (the open hour +
// recent overlap). Called every traffic poll so the chart's "today" stays live
// without re-upserting the whole raw window every cycle.
func (a *App) runRollupRecent(ctx context.Context) {
	if a.rollup == nil {
		return
	}
	if err := a.rollup.RollupRecent(ctx); err != nil {
		log.Warn("traffic rollup (recent)", "err", err)
	}
}

func (a *App) pruneSyncTasks(ctx context.Context) {
	if a.settings == nil || a.syncTasks == nil {
		return
	}
	settings, err := a.settings.Load(ctx, ports.UISettings{})
	if err != nil {
		return
	}
	if settings.SyncTaskRetentionDays <= 0 {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -settings.SyncTaskRetentionDays)
	deleted, err := a.syncTasks.DeleteSucceededBefore(ctx, cutoff)
	if err != nil {
		log.Warn("sync task cleanup", "err", err)
		return
	}
	if deleted > 0 {
		log.Info("sync task cleanup", "deleted", deleted, "retention_days", settings.SyncTaskRetentionDays)
	}
}

// rawTrafficRetentionDays is the fixed retention window on the raw 5-min
// snapshot tables (traffic_snapshots / client_traffic_snapshots /
// node_traffic_snapshots). It is NOT admin-tunable — its only job is to
// cover the current incomplete day plus a small catch-up buffer for the
// rollup cron. Long-window history lives on the *_hourly tables and is
// gated by TrafficHistoryDays.
const rawTrafficRetentionDays = 7

// pruneTrafficSnapshots clears traffic snapshot rows the panel no longer
// needs:
//   - raw tables (5-min): pruned at the hardcoded `rawTrafficRetentionDays`
//     window; covers today + a few days of headroom for chart "today" math
//   - *_hourly tables: pruned at the admin-tunable `TrafficHistoryDays`
//     setting, which is also the user-visible chart history depth
//
// Mirrors pruneAudit / pruneSyncTasks: load settings, compute cutoffs,
// call repo prune helpers, log non-zero deletions.
// hourAlignedCutoff returns the start of the UTC hour containing
// (now - retentionDays). Raw snapshot pruning uses it so deletes land on
// whole-hour boundaries (see pruneTrafficSnapshots for why).
func hourAlignedCutoff(now time.Time, retentionDays int) time.Time {
	c := now.AddDate(0, 0, -retentionDays).UTC()
	return time.Date(c.Year(), c.Month(), c.Day(), c.Hour(), 0, 0, 0, time.UTC)
}

func (a *App) pruneTrafficSnapshots(ctx context.Context) {
	if a.settings == nil || a.trafficRepo == nil {
		return
	}
	settings, err := a.settings.Load(ctx, ports.UISettings{})
	if err != nil {
		log.Warn("traffic snapshot cleanup load settings", "err", err)
		return
	}

	// Hour-align the cutoff so a prune only ever deletes WHOLE UTC hours of raw
	// snapshots. Rollup buckets by hourFloor(captured_at) and re-scans every
	// surviving raw row each cycle with an unconditional upsert; if a prune
	// removed only the earliest rows of an hour that still has later rows, the
	// next rollup would recompute a smaller MAX-MIN delta and overwrite the
	// already-correct hourly bucket (silent history regression). Whole-hour
	// deletes keep every surviving hour complete, so its delta stays stable.
	rawCutoff := hourAlignedCutoff(time.Now(), rawTrafficRetentionDays)
	deleted, err := a.trafficRepo.PruneBefore(ctx, rawCutoff)
	if err != nil {
		log.Warn("traffic snapshot cleanup", "err", err)
	} else if deleted > 0 {
		log.Info("traffic snapshot cleanup", "deleted", deleted, "retention_days", rawTrafficRetentionDays)
	}
	if a.nodeTraffic != nil {
		nodeDeleted, err := a.nodeTraffic.PruneBefore(ctx, rawCutoff)
		if err != nil {
			log.Warn("node traffic snapshot cleanup", "err", err)
		} else if nodeDeleted > 0 {
			log.Info("node traffic snapshot cleanup", "deleted", nodeDeleted, "retention_days", rawTrafficRetentionDays)
		}
	}

	if settings.TrafficHistoryDays > 0 {
		hourlyCutoff := time.Now().AddDate(0, 0, -settings.TrafficHistoryDays)
		hourlyDeleted, err := a.trafficRepo.PruneHourlyBefore(ctx, hourlyCutoff)
		if err != nil {
			log.Warn("traffic hourly cleanup", "err", err)
		} else if hourlyDeleted > 0 {
			log.Info("traffic hourly cleanup", "deleted", hourlyDeleted, "retention_days", settings.TrafficHistoryDays)
		}
		if a.nodeTraffic != nil {
			nodeHourlyDeleted, err := a.nodeTraffic.PruneHourlyBefore(ctx, hourlyCutoff)
			if err != nil {
				log.Warn("node traffic hourly cleanup", "err", err)
			} else if nodeHourlyDeleted > 0 {
				log.Info("node traffic hourly cleanup", "deleted", nodeHourlyDeleted, "retention_days", settings.TrafficHistoryDays)
			}
		}
		if a.transitRepo != nil {
			forwardHourlyDeleted, err := a.transitRepo.PruneForwardHourlyBefore(ctx, hourlyCutoff)
			if err != nil {
				log.Warn("forward traffic hourly cleanup", "err", err)
			} else if forwardHourlyDeleted > 0 {
				log.Info("forward traffic hourly cleanup", "deleted", forwardHourlyDeleted, "retention_days", settings.TrafficHistoryDays)
			}
		}
	}
}

// pruneMailSent deletes mail_sent rows older than MailSentRetentionDays.
// The table doubles as both a "already sent, don't resend" dedup key and
// an admin-facing email audit log (Logs → Email tab), so retention is
// admin-tunable in the notify settings rather than hardcoded.
func (a *App) pruneMailSent(ctx context.Context) {
	if a.settings == nil || a.repos.Mail == nil {
		return
	}
	settings, err := a.settings.Load(ctx, ports.UISettings{})
	if err != nil {
		log.Warn("mail sent cleanup load settings", "err", err)
		return
	}
	if settings.MailSentRetentionDays <= 0 {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -settings.MailSentRetentionDays)
	deleted, err := a.repos.Mail.DeleteSentBefore(ctx, cutoff)
	if err != nil {
		log.Warn("mail sent cleanup", "err", err)
		return
	}
	if deleted > 0 {
		log.Info("mail sent cleanup", "deleted", deleted, "retention_days", settings.MailSentRetentionDays)
	}
}

// pruneSubLogs deletes sub_logs rows older than SubLogRetentionDays.
// The admin UI has its own manual purge button, but a long-running
// instance without periodic prune accumulates one row per subscription
// fetch (every client refresh hits this) — unbounded growth otherwise.
func (a *App) pruneSubLogs(ctx context.Context) {
	if a.settings == nil || a.repos.SubLog == nil {
		return
	}
	settings, err := a.settings.Load(ctx, ports.UISettings{})
	if err != nil {
		log.Warn("sub log cleanup load settings", "err", err)
		return
	}
	if settings.SubLogRetentionDays <= 0 {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -settings.SubLogRetentionDays)
	deleted, err := a.repos.SubLog.DeleteBefore(ctx, cutoff)
	if err != nil {
		log.Warn("sub log cleanup", "err", err)
		return
	}
	if deleted > 0 {
		log.Info("sub log cleanup", "deleted", deleted, "retention_days", settings.SubLogRetentionDays)
	}
}

// connectionHistoryPruner is what the hourly cleanup needs of the
// connection_history store, and all it is handed.
type connectionHistoryPruner interface {
	DeleteBefore(ctx context.Context, cutoff time.Time) (int64, error)
	PurgeOrphans(ctx context.Context) (int64, error)
}

// pruneConnectionHistory ages connection_history out and deletes what deleted
// accounts left. The table holds IP addresses, so both passes are promises
// rather than housekeeping, and each deliberately differs from its sub-log
// counterpart:
//
//   - Retention is risk.connection_retention_days by LAST sighting, resolved
//     by domain.RiskRuntimeFromSettings: a week unless set, at most 90 days,
//     and 0 or a negative value is the week — NEVER "keep forever", which is
//     what pruneSubLogs does on <= 0. An IP-bearing table must always age out.
//   - An unreadable setting skips the retention pass (with a Warn) rather
//     than pruning at the default: an admin who keeps 90 days would lose 83
//     of them to one failed read, and the next hour retries. No settings
//     repo at all (a harness) is the default, like the loops' cadences.
//   - The orphan purge needs no setting and runs whatever else failed, so a
//     deleted account's addresses are gone within the hour.
//
// Counts only in the log, never a row's content.
func (a *App) pruneConnectionHistory(ctx context.Context) {
	if a.connHistory == nil {
		return
	}
	var set ports.UISettings
	settingsOK := true
	if a.settings != nil {
		loaded, err := a.settings.Load(ctx, ports.UISettings{})
		if err != nil {
			log.Warn("connection history cleanup load settings; retention pass skipped", "err", err)
			settingsOK = false
		}
		set = loaded
	}
	if settingsOK {
		days := domain.RiskRuntimeFromSettings(set.RiskRuntimeSettings()).ConnectionRetentionDays
		cutoff := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
		deleted, err := a.connHistory.DeleteBefore(ctx, cutoff)
		switch {
		case err != nil:
			log.Warn("connection history cleanup", "err", err)
		case deleted > 0:
			log.Info("connection history cleanup", "deleted", deleted, "retention_days", days)
		}
	}
	purged, err := a.connHistory.PurgeOrphans(ctx)
	switch {
	case err != nil:
		log.Warn("connection history orphan purge", "err", err)
	case purged > 0:
		log.Info("connection history orphan purge", "deleted", purged)
	}
}

// flagRecordPruner is what the hourly cleanup needs of the flag_records
// store, and all it is handed.
type flagRecordPruner interface {
	DeleteBefore(ctx context.Context, cutoff time.Time) (int64, error)
	PurgeOrphans(ctx context.Context) (int64, error)
}

// pruneFlagRecords ages flag_records out and deletes what deleted accounts
// left, with pruneConnectionHistory's rules and for its reasons:
//
//   - Retention is risk.flag_record_retention_days by the record's time,
//     resolved by domain.RiskRuntimeFromSettings: 90 days unless set, at most
//     ten years, and 0 or a negative value is the 90 days — never "keep
//     forever". Everything this detector writes ages out.
//   - An unreadable setting skips the retention pass (with a Warn) rather
//     than pruning at the default: an admin who keeps a year would lose most
//     of it to one failed read, and the next hour retries. No settings repo
//     at all (a harness) is the default.
//   - The orphan purge needs no setting and runs whatever else failed. The
//     records keep no name, so a deleted account's history belongs to
//     nobody an admin can open.
//
// Counts only in the log.
func (a *App) pruneFlagRecords(ctx context.Context) {
	if a.flagRecords == nil {
		return
	}
	var set ports.UISettings
	settingsOK := true
	if a.settings != nil {
		loaded, err := a.settings.Load(ctx, ports.UISettings{})
		if err != nil {
			log.Warn("flag record cleanup load settings; retention pass skipped", "err", err)
			settingsOK = false
		}
		set = loaded
	}
	if settingsOK {
		days := domain.RiskRuntimeFromSettings(set.RiskRuntimeSettings()).FlagRecordRetentionDays
		cutoff := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
		deleted, err := a.flagRecords.DeleteBefore(ctx, cutoff)
		switch {
		case err != nil:
			log.Warn("flag record cleanup", "err", err)
		case deleted > 0:
			log.Info("flag record cleanup", "deleted", deleted, "retention_days", days)
		}
	}
	purged, err := a.flagRecords.PurgeOrphans(ctx)
	switch {
	case err != nil:
		log.Warn("flag record orphan purge", "err", err)
	case purged > 0:
		log.Info("flag record orphan purge", "deleted", purged)
	}
}

// riskReviewPruner is what the hourly cleanup needs of the risk_reviews
// store, and all it is handed.
type riskReviewPruner interface {
	PurgeOrphans(ctx context.Context) (int64, error)
}

// pruneRiskReviews deletes the review rows of accounts that no longer exist.
// No retention pass: a review row is an admin's standing decision, which
// only an admin clears (a dismissal's lapse is decided when it is read, never
// by deleting the row). The reads JOIN users, so a deleted account's row is
// invisible from the moment of the delete; this makes it gone within the
// hour. Counts only in the log.
func (a *App) pruneRiskReviews(ctx context.Context) {
	if a.riskReviews == nil {
		return
	}
	purged, err := a.riskReviews.PurgeOrphans(ctx)
	switch {
	case err != nil:
		log.Warn("risk review orphan purge", "err", err)
	case purged > 0:
		log.Info("risk review orphan purge", "deleted", purged)
	}
}

// legalConsentPruner is what the hourly cleanup needs of the legal_consents
// store, and all it is handed.
type legalConsentPruner interface {
	PurgeConsentOrphans(ctx context.Context) (int64, error)
}

// pruneLegalConsents deletes the consent records of accounts that no longer
// exist. No retention pass: a record is the proof an account accepted a
// version, and it lives as long as the account. The reads need no JOIN (they
// are by account id), so this is what makes a deleted account's record gone
// within the hour. Counts only in the log.
func (a *App) pruneLegalConsents(ctx context.Context) {
	if a.legalConsents == nil {
		return
	}
	purged, err := a.legalConsents.PurgeConsentOrphans(ctx)
	switch {
	case err != nil:
		log.Warn("legal consent orphan purge", "err", err)
	case purged > 0:
		log.Info("legal consent orphan purge", "deleted", purged)
	}
}

// legalDestRecording answers the privacy page's access-control questions from
// the policy admin (which nodes record) and the allowlist groups (which are in
// trial).
type legalDestRecording struct {
	admin  *destpolicy.Admin
	groups interface {
		List(ctx context.Context) ([]*domain.DestGroupAllowlistEntry, error)
	}
}

func (d legalDestRecording) CollectingNodes(ctx context.Context) (int, error) {
	return d.admin.CollectingNodes(ctx)
}

func (d legalDestRecording) CollectingUsageNodes(ctx context.Context) (int, error) {
	return d.admin.CollectingUsageNodes(ctx)
}

func (d legalDestRecording) AllowlistTrialGroups(ctx context.Context) (int, error) {
	entries, err := d.groups.List(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range entries {
		if e.Allowlist.State == domain.DestStateReport {
			n++
		}
	}
	return n, nil
}

// pruneCertEvents trims the cert issuance/renewal activity log. It's low-volume
// (a few rows per cert per renewal cycle), so a fixed 180-day window keeps a
// useful history without needing an admin-tunable retention knob.
func (a *App) pruneCertEvents(ctx context.Context) {
	if a.repos.CertEvent == nil {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -180)
	deleted, err := a.repos.CertEvent.PruneOlderThan(ctx, cutoff)
	if err != nil {
		log.Warn("cert event cleanup", "err", err)
		return
	}
	if deleted > 0 {
		log.Info("cert event cleanup", "deleted", deleted)
	}
}

func (a *App) pruneAudit(ctx context.Context) {
	if a.audit == nil || a.settings == nil {
		return
	}
	settings, err := a.settings.Load(ctx, ports.UISettings{})
	if err != nil {
		log.Warn("audit cleanup load settings", "err", err)
		return
	}
	if settings.AuditRetentionDays <= 0 {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -settings.AuditRetentionDays)
	deleted, err := a.audit.PruneBefore(ctx, cutoff)
	if err != nil {
		log.Warn("audit cleanup", "err", err)
		return
	}
	if deleted > 0 {
		log.Info("audit cleanup", "deleted", deleted, "retention_days", settings.AuditRetentionDays)
	}
}

// pruneAuthEvents trims the first-class authentication-event log on its own
// retention (auth_event_retention_days; default 90, but admin may set 0 =
// keep forever, so the <=0 guard below is load-bearing, not defensive). Uses
// the repo directly — there's no auth-event service, just the data layer +
// handler.
// pruneAuthTokens drops expired or already-used self-service auth tokens
// (password recovery, email verification). These are short-lived and single-use
// by design, so there's no admin retention knob — prune everything that's dead
// on every hourly tick.
func (a *App) pruneAuthTokens(ctx context.Context) {
	if a.repos.AuthToken == nil {
		return
	}
	deleted, err := a.repos.AuthToken.DeleteExpired(ctx, time.Now())
	if err != nil {
		log.Warn("auth token cleanup", "err", err)
		return
	}
	if deleted > 0 {
		log.Info("auth token cleanup", "deleted", deleted)
	}
}

// pruneSAMLReplay drops consumed SAML assertion IDs whose validity window has
// closed. Nothing depends on them past that point — the assertion itself would
// be rejected as expired — so this is pure housekeeping that keeps the table
// bounded by the SSO logins inside one assertion lifetime. No retention setting:
// the expiry is dictated by the assertions, not by an admin preference.
func (a *App) pruneSAMLReplay(ctx context.Context) {
	if a.repos.SAMLReplay == nil {
		return
	}
	deleted, err := a.repos.SAMLReplay.DeleteExpired(ctx, time.Now())
	if err != nil {
		log.Warn("saml replay cleanup", "err", err)
		return
	}
	if deleted > 0 {
		log.Info("saml replay cleanup", "deleted", deleted)
	}
}

// pruneSAMLRequests drops login requests whose window has closed. Consumed rows
// are kept until then on purpose — that is what makes a replayed ACS POST report
// "already used" rather than "unknown token". There is no retention setting: the
// window is dictated by the AuthnRequest TTL, not by an admin preference.
func (a *App) pruneSAMLRequests(ctx context.Context) {
	if a.repos.SAMLRequest == nil {
		return
	}
	deleted, err := a.repos.SAMLRequest.DeleteExpired(ctx, time.Now())
	if err != nil {
		log.Warn("saml login request cleanup", "err", err)
		return
	}
	if deleted > 0 {
		log.Info("saml login request cleanup", "deleted", deleted)
	}
}

func (a *App) pruneAuthEvents(ctx context.Context) {
	if a.repos.AuthEvent == nil || a.settings == nil {
		return
	}
	settings, err := a.settings.Load(ctx, ports.UISettings{})
	if err != nil {
		log.Warn("auth event cleanup load settings", "err", err)
		return
	}
	if settings.AuthEventRetentionDays <= 0 {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -settings.AuthEventRetentionDays)
	deleted, err := a.repos.AuthEvent.DeleteBefore(ctx, cutoff)
	if err != nil {
		log.Warn("auth event cleanup", "err", err)
		return
	}
	if deleted > 0 {
		log.Info("auth event cleanup", "deleted", deleted, "retention_days", settings.AuthEventRetentionDays)
	}
}

func (a *App) runSyncTaskLoop(ctx context.Context) {
	t := time.NewTicker(syncTaskInterval)
	defer t.Stop()
	log.Info("sync task loop started", "interval", syncTaskInterval.String())
	var cert func(context.Context, int) (int, int, error)
	if a.cert != nil {
		cert = a.cert.ProcessDueBatch
	}
	a.runSyncTaskLoopWith(ctx, t.C, a.user.ProcessDueBatch, a.node.ProcessDueBatch, cert)
}

// runSyncTaskLoopWith is the loop body with its ticks and processors injected,
// so a test can drive it without a ticker or a database. cert may be nil.
func (a *App) runSyncTaskLoopWith(ctx context.Context, ticks <-chan time.Time, user, node, cert func(context.Context, int) (int, int, error)) {
	// One Guard per processor: they run back to back on this goroutine, and a
	// panic in one must neither end the loop nor skip the others this tick. Each
	// keeps its own consecutive-panic count, so "the node processor has panicked
	// on every tick" is readable from the log.
	userGuard := safego.NewGuard("sync-task-loop/user")
	nodeGuard := safego.NewGuard("sync-task-loop/node")
	certGuard := safego.NewGuard("sync-task-loop/cert")
	for {
		// User tasks, then node tasks, one after the other as they always ran:
		// both write clients and inbounds on the same panels, and whether the
		// two could run side by side was not established.
		userGuard.Run(func() { a.drainSyncTasks(ctx, "user", user) })
		nodeGuard.Run(func() { a.drainSyncTasks(ctx, "node", node) })
		// Certificate tasks stay on this goroutine, after the node tasks. A
		// certificate deploy writes the node's stream settings and enqueues a
		// push; a node task that has just pushed re-reads the row and writes it
		// back whole (node.runNodeTask), with no compare-and-swap. Run side by
		// side, a deploy landing between that re-read and that write is undone
		// and its push was already deduplicated against the running task: the
		// node keeps the old certificate until it expires. On one goroutine the
		// two cannot interleave. Giving certificates a loop of their own (an
		// ACME issuance can hold this one for minutes) needs that write-back
		// made conditional first.
		if cert != nil {
			certGuard.Run(func() { a.drainSyncTasks(ctx, "cert", cert) })
		}
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
	}
}

const (
	syncTaskInterval = 30 * time.Second
	syncTaskBatch    = 20
	// syncTaskDrainBudget is how long one tick may keep taking batches. Shorter
	// than the interval, so the tick after a long drain is not late.
	syncTaskDrainBudget = 25 * time.Second
)

// drainSyncTasks runs one processor's due tasks for one tick. Each batch is
// admitted through the operation gate on its own, so an exclusive operation
// (a restore) waits for one batch, not for the whole backlog.
func (a *App) drainSyncTasks(ctx context.Context, kind string, batch func(context.Context, int) (int, int, error)) {
	err := drainDueTasks(ctx, syncTaskBatch, syncTaskDrainBudget, time.Now, func(ctx context.Context, limit int) (ran, failed int, err error) {
		err = a.operationGate.RunRead(ctx, func(ctx context.Context) error {
			var berr error
			ran, failed, berr = batch(ctx, limit)
			return berr
		})
		return ran, failed, err
	})
	if err != nil {
		log.Warn(kind+" sync tasks", "err", err)
	}
}

// drainDueTasks takes batches until the queue has no full batch left.
//
// One batch per tick meant 20 tasks every 30 seconds: after a panel came back,
// a backlog of 500 took more than 12 minutes to clear although each task now
// succeeded at once. A batch that came back full and with no failure says there
// is probably more and nothing is in the way, so the next one starts at once.
//
// It stops on the first batch with a failure. While a panel is down every task
// for it waits out a timeout; taking batch after batch would spend the whole
// tick waiting on the same dead panel. Failed tasks are pushed a minute out by
// their processor, so they are not in the next batch either way.
//
// It also stops when the budget is used up or the context is done; the caller's
// ticker brings it back.
func drainDueTasks(ctx context.Context, limit int, budget time.Duration, now func() time.Time, batch func(context.Context, int) (ran, failed int, err error)) error {
	started := now()
	for {
		ran, failed, err := batch(ctx, limit)
		if err != nil {
			return err
		}
		if ran < limit || failed > 0 {
			return nil
		}
		if ctx.Err() != nil || now().Sub(started) >= budget {
			return nil
		}
	}
}

// Shutdown stops background workers and gracefully closes the HTTP
// server. Order matters:
//  1. server.Shutdown(ctx) — stop accepting new requests, drain in-flight.
//     Request handlers dispatch their audit / sub-log writes asynchronously
//     via asyncDispatcher.Go(bgRootCtx); draining FIRST lets those writes be
//     dispatched while bgRootCtx is still alive. Cancelling before the drain
//     (the old order) handed every drained request's write an already-
//     cancelled context, so the last batch of audit/sub-log rows was dropped.
//  2. cancel bgRootCtx — every loop sees ctx.Done() and exits its select.
//  3. wait for bgWG up to the caller-supplied deadline — guarantees a
//     stuck SMTP / 3X-UI HTTP call doesn't leave a half-committed
//     transaction or leaked connection behind, and lets the just-dispatched
//     audit writes finish.
//
// The caller controls the overall deadline through ctx; if the workers
// don't return in time we log and continue rather than block forever.
func (a *App) Shutdown(ctx context.Context) error {
	httpErr := a.server.Shutdown(ctx)

	if a.bgCancel != nil {
		a.bgCancel()
	}

	done := make(chan struct{})
	go func() {
		a.bgWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		log.Warn("shutdown: background workers did not exit before deadline")
	}
	return httpErr
}

// nextTrafficInterval decides the cadence the traffic loop should run on next,
// given the one it currently holds and a settings read that may have failed.
//
// Every path that is not a usable new value KEEPS the current interval. A zero
// would panic time.Ticker.Reset, and a settings outage must not change how
// often the fleet is metered — the read is a convenience for picking up an
// admin's edit, not an input the loop depends on to keep running.
//
// Note the change lands one interval late by construction: the loop is asleep
// in its select when the admin saves, so a 5m -> 1m edit takes effect on the
// next 5m tick. That is the same bargain the health, geo and cert loops make,
// and it is why the loop publishes what it HOLDS rather than what was asked
// for - during that gap the two disagree, and a reader that trusts the request
// will judge a healthy poll dead.
func nextTrafficInterval(current time.Duration, s ports.UISettings, err error) time.Duration {
	if err != nil || s.CronTrafficPullMinutes <= 0 {
		return current
	}
	return time.Duration(s.CronTrafficPullMinutes) * time.Minute
}

func (a *App) runTrafficLoop(ctx context.Context) {
	interval := a.trafficInterval
	t := time.NewTicker(interval)
	defer t.Stop()
	metrics.PollIntervalMS.Set(interval.Milliseconds())
	log.Info("traffic loop started", "interval", interval.String())
	// Separate shields for the three things a tick does: a panic in the poll must
	// not skip the rollup or the compat re-probe, and one in the interval re-read
	// must not stop the poll. The poll is what meters traffic and enforces quota.
	pollGuard := safego.NewGuard("traffic-loop")
	intervalGuard := safego.NewGuard("traffic-loop/interval")
	rollupGuard := safego.NewGuard("traffic-loop/rollup")
	for {
		// Re-read the cadence each cycle so an admin's change takes effect
		// WITHOUT a restart, matching the health, geo and cert loops. This one
		// captured its interval at boot, so changing cron_traffic_pull_minutes
		// was a silent no-op on the loop that meters traffic, enforces quota
		// and collects live IPs - the three things the setting exists to pace.
		//
		// The gauge is set here rather than beside the settings write because
		// what a reader needs is the interval the ticker HOLDS, not the one
		// that has been requested; between a change and this tick they differ,
		// and a diagnostics reader that believes the requested one will call a
		// healthy poll dead.
		intervalGuard.Run(func() {
			set, err := a.settings.Load(ctx, ports.UISettings{})
			if next := nextTrafficInterval(interval, set, err); next != interval {
				interval = next
				t.Reset(interval)
				log.Info("traffic loop interval changed", "interval", interval.String())
			}
		})
		metrics.PollIntervalMS.Set(interval.Milliseconds())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pollGuard.Run(func() {
				if err := a.operationGate.RunRead(ctx, a.traffic.PollOnce); err != nil {
					log.Warn("traffic poll", "err", err)
				}
			})
			// Roll up immediately after the poll so the hourly tables (the sole
			// source for the traffic charts) reflect this cycle's snapshots —
			// including the still-open current hour — keeping the chart's "today"
			// as live as the raw poll. RollupRecent re-emits only the last few
			// hours (not the whole raw window) so this stays cheap every cycle;
			// the hourly cleanup loop still runs a full rollup-before-prune pass.
			rollupGuard.Run(func() { a.runRollupRecent(ctx) })
			// Piggyback the 3X-UI compat re-probe onto the traffic poll
			// cadence — PSP is already in a "talk to every panel" cycle,
			// adding one /server/status call per panel is cheap (~10ms
			// each) and avoids an independent ticker.
			//
			// Run it in its OWN goroutine: a single unreachable panel
			// adds 10s of `GetServerStatus` wait per probe call, and
			// with N down panels the inline-version-probe used to push
			// the next traffic tick past its interval (the ticker just
			// keeps firing, but the loop is single-threaded so it misses
			// cycles entirely). Decoupling means probe slowness can't
			// starve traffic. Tracked via bgWG so Shutdown still drains.
			safego.GoTracked(&a.bgWG, "compat-reprobe", func() {
				if !a.compatProbeInflight.CompareAndSwap(false, true) {
					log.Debug("compat probe skipped (previous still running)")
					return
				}
				defer a.compatProbeInflight.Store(false)
				a.probePanelVersionsOnce(ctx)
			})
		}
	}
}

// infraIntervalFrom is how often the node and relay addresses the location
// detector excludes are rebuilt: geo_anomaly.infra_refresh_minutes, as
// domain.GeoRuntimeFromSettings sanitises it (five minutes by default, at
// most an hour — how long a relay an admin just added can go on being judged
// as a user's location). Hostname answers are cached for their own TTL
// (geo_anomaly.infra_host_ttl_minutes, ten by default), so at the defaults
// roughly every other refresh is a node-list read and no DNS at all.
//
// A settings read that failed gives the default, not the interval the loop
// held: unlike the traffic cadence (nextTrafficInterval), which paces
// metering and must not move on an outage, this is upkeep whose every value
// in range is safe, and the default is the one the domain vouches for.
func infraIntervalFrom(s ports.UISettings, err error) time.Duration {
	if err != nil {
		s = ports.UISettings{}
	}
	return domain.GeoRuntimeFromSettings(s.GeoRuntimeSettings()).InfraRefresh
}

// infraInterval reads the infrastructure refresh cadence for the next wait.
// Nil-safe on a.settings: an App assembled without settings (a test harness)
// runs on the default.
func (a *App) infraInterval(ctx context.Context) time.Duration {
	if a.settings == nil {
		return infraIntervalFrom(ports.UISettings{}, nil)
	}
	return infraIntervalFrom(a.settings.Load(ctx, ports.UISettings{}))
}

// runInfraAddressLoop keeps traffic's infrastructure-address set current.
//
// It refreshes once as soon as it starts, before the first tick: the first
// scheduled traffic poll runs one interval after boot, and a loop that
// waited out its own first tick would let that poll judge every relay
// address as a user's location. Kept out of the poll entirely because
// resolving relay hostnames is DNS, and DNS latency or failure has no
// business inside the cycle that meters traffic.
//
// The cadence is re-read after every refresh, so an admin's edit takes
// effect without a restart — one wait late, the same bargain the traffic,
// health, geo and cert loops make.
func (a *App) runInfraAddressLoop(ctx context.Context) {
	if a.traffic == nil {
		return
	}
	guard := safego.NewGuard("infra-address-loop")
	intervalGuard := safego.NewGuard("infra-address-loop/interval")
	refresh := func() {
		guard.Run(func() {
			if err := a.operationGate.RunRead(ctx, a.traffic.RefreshInfraAddresses); err != nil && ctx.Err() == nil {
				log.Warn("infra address refresh failed; keeping the previous set", "err", err)
			}
		})
	}
	refresh()
	interval := guardedInterval("infra-address-loop/interval", infraIntervalFrom(ports.UISettings{}, nil), func() time.Duration { return a.infraInterval(ctx) })
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			refresh()
			intervalGuard.Run(func() {
				if next := a.infraInterval(ctx); next != interval {
					interval = next
					t.Reset(interval)
					log.Info("infra address refresh interval changed", "interval", interval.String())
				}
			})
		}
	}
}

// riskIntervalFrom is how often the risk signals are recomputed:
// risk.refresh_interval_minutes, as domain.RiskRuntimeFromSettings sanitises
// it (an hour by default; at least ten minutes, because every run streams a
// week of fetches and weeks of hourly traffic per account; at most a day).
// The signals are day-scale, so an hour is fresh enough, and none of them
// sits on the poll path.
//
// A settings read that failed gives the default, not the interval the loop
// held — the same bargain as infraIntervalFrom: this is observation whose
// every value in range is safe, and the default is the one the domain
// vouches for.
func riskIntervalFrom(s ports.UISettings, err error) time.Duration {
	if err != nil {
		s = ports.UISettings{}
	}
	return domain.RiskRuntimeFromSettings(s.RiskRuntimeSettings()).RefreshInterval
}

// riskFirstDelayFrom is how long after start the first refresh runs:
// risk.first_delay_minutes (two by default, at most an hour). Long enough
// for the boot probes and the infrastructure-address refresh (which runs as
// soon as its loop starts) to settle, so the first run does not compete
// with them; short enough that a fresh install's risk view is not empty for
// a whole interval. Correctness does not depend on it: every run skips the
// place signals while the infrastructure set has never been built
// (traffic.Service.InfraLoaded), keeping their previous rows. An unreadable
// setting is the default, as above.
func riskFirstDelayFrom(s ports.UISettings, err error) time.Duration {
	if err != nil {
		s = ports.UISettings{}
	}
	return domain.RiskRuntimeFromSettings(s.RiskRuntimeSettings()).FirstDelay
}

// riskInterval reads the risk worker's cadence for the next wait, and
// riskFirstDelay its first delay (read once, in Run: a change takes effect
// on the next restart). Both nil-safe on a.settings: an App assembled
// without settings (a test harness) runs on the defaults.
func (a *App) riskInterval(ctx context.Context) time.Duration {
	if a.settings == nil {
		return riskIntervalFrom(ports.UISettings{}, nil)
	}
	return riskIntervalFrom(a.settings.Load(ctx, ports.UISettings{}))
}

func (a *App) riskFirstDelay(ctx context.Context) time.Duration {
	if a.settings == nil {
		return riskFirstDelayFrom(ports.UISettings{}, nil)
	}
	return riskFirstDelayFrom(a.settings.Load(ctx, ports.UISettings{}))
}

// runRiskLoop recomputes the observe-only risk signals: once after
// firstDelay, then every risk.refresh_interval_minutes. A failed run keeps
// the previous rows (the service writes nothing on error) and is retried on
// the next tick; RefreshOnce counts every run it starts in
// psp_risk_refresh_total. Runs under the operation gate like every other
// background pass, so a backend switch drains it.
//
// The cadence is re-read after every refresh, so an admin's edit takes
// effect without a restart — one wait late, as the infrastructure loop's
// does.
func (a *App) runRiskLoop(ctx context.Context, firstDelay time.Duration) {
	if a.risk == nil {
		return
	}
	guard := safego.NewGuard("risk-signal-loop")
	intervalGuard := safego.NewGuard("risk-signal-loop/interval")
	refresh := func() {
		guard.Run(func() {
			if err := a.operationGate.RunRead(ctx, a.risk.RefreshOnce); err != nil && ctx.Err() == nil {
				log.Warn("risk signal refresh failed; previous rows kept", "err", err)
			}
		})
	}
	first := time.NewTimer(firstDelay)
	defer first.Stop()
	select {
	case <-ctx.Done():
		return
	case <-first.C:
	}
	refresh()
	interval := guardedInterval("risk-signal-loop/interval", riskIntervalFrom(ports.UISettings{}, nil), func() time.Duration { return a.riskInterval(ctx) })
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			refresh()
			intervalGuard.Run(func() {
				if next := a.riskInterval(ctx); next != interval {
					interval = next
					t.Reset(interval)
					log.Info("risk signal refresh interval changed", "interval", interval.String())
				}
			})
		}
	}
}

// sharedHealBackstopEvery is how often (in reconcile ticks) the heavy shared-client
// heal runs ONCE migration is complete. The heal is a full per-user sweep; while
// users are still migrating it runs every tick to converge fast, but once everyone
// is on the shared model, steady-state correctness is carried by event-driven resync
// (user/node/group/UUID changes enqueue a resync task via the 30s sync-task loop), so
// the periodic full sweep is only a drift backstop and need not run every tick.
// MIGRATION(v3→v4): with the legacy path gone the "migrating" branch disappears; the
// heal can simply run on this backstop cadence always.
const sharedHealBackstopEvery = 4

// shouldRunSharedHeal decides whether to run the heavy shared-client heal on this
// reconcile tick: every tick while migration is incomplete (converge), every Nth
// tick once complete (drift backstop). Pure for testability.
func shouldRunSharedHeal(tick int, migrationComplete bool) bool {
	if !migrationComplete {
		return true
	}
	return tick%sharedHealBackstopEvery == 0
}

func (a *App) runReconcileLoop(ctx context.Context) {
	interval := a.reconcileInterval
	t := time.NewTicker(interval)
	defer t.Stop()
	log.Info("reconcile loop started", "interval", interval.String(), "shared_heal_backstop_ticks", sharedHealBackstopEvery)
	tick := 0
	migrationComplete := false // monotonic: once the shared migration is done it stays done
	// Re-read the interval each cycle so an admin's change takes effect WITHOUT
	// a restart — consistent with the geo/cert loops. On a settings-load failure
	// the ticker keeps its current interval.
	reload := func() {
		if set, err := a.settings.Load(ctx, ports.UISettings{}); err == nil && set.CronReconcileMinutes > 0 {
			t.Reset(time.Duration(set.CronReconcileMinutes) * time.Minute)
		}
	}
	// The shared-heal tick counter and migrationComplete are captured by the
	// pass closure but live in this function's frame, not inside the pass, so a
	// panicking pass cannot reset them. (tick++ runs before the work that can
	// panic, so a panicking tick still counts toward the "every Nth" cadence.)
	a.reconcileLoopWith(ctx, t.C, reload, func(ctx context.Context) {
		ctx, release, err := a.operationGate.Read(ctx)
		if err != nil {
			return
		}
		defer release()
		tick++
		report, err := a.reconcile.RunOnce(ctx, reconcile.LevelFull)
		if err != nil {
			log.Warn("reconcile run", "err", err)
			// fall through: the shared-client heal is independent of the
			// per-node reconcile and worth running even if that errored.
		} else if report.Scanned > 0 || len(report.Issues) > 0 {
			log.Info("reconcile pass",
				"scanned", report.Scanned, "fixed", report.Fixed, "issues", len(report.Issues))
		}
		// Detect the migration→done transition once, then cache it: a no-longer-
		// migrating panel must not re-query every tick, and the table is dropped
		// post-migration so it never flips back.
		if !migrationComplete {
			if done, derr := a.user.SharedMigrationComplete(ctx); derr == nil && done {
				migrationComplete = true
				log.Info("shared-client migration complete; heal drops to drift-backstop cadence",
					"every_ticks", sharedHealBackstopEvery)
			}
		}
		// v3.9.0: heal shared-client drift the per-node reconcile can't see (the
		// ownership table is dropped post-migration). No-op-skips make a no-drift
		// sweep read-only (no Xray restarts), but it still costs a GetClient +
		// per-panel client list per user, so once migration is complete we run it
		// only every Nth tick rather than every tick.
		if shouldRunSharedHeal(tick, migrationComplete) {
			if healed, herr := a.user.HealSharedClients(ctx); herr != nil {
				log.Warn("shared-client heal", "repaired", healed, "err", herr)
			} else if healed > 0 {
				log.Debug("shared-client heal pass", "verified_or_repaired", healed)
			}
		}
	})
}

// reconcileLoopWith is the loop shape with its ticks, interval re-read (reload)
// and per-tick pass injected, so a test can drive it without a ticker, settings
// or a database.
//
// Only the pass is shielded as the "reconcile-loop" worker; the interval re-read
// has its own Guard. A panic in the pass is logged and the loop goes on to
// re-read the interval and wait for the next tick, so the ticker, the heal tick
// counter and the re-read cadence are never lost to one bad upstream response.
func (a *App) reconcileLoopWith(ctx context.Context, ticks <-chan time.Time, reload func(), pass func(context.Context)) {
	passGuard := safego.NewGuard("reconcile-loop")
	reloadGuard := safego.NewGuard("reconcile-loop/interval")
	for {
		reloadGuard.Run(reload)
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			passGuard.Run(func() { pass(ctx) })
		}
	}
}

func initAdminIfNeeded(ctx context.Context, repos ports.Repos) error {
	roleAdmin := domain.RoleAdmin
	_, total, err := repos.User.List(ctx, ports.UserFilter{
		Role:       &roleAdmin,
		Pagination: ports.Pagination{Page: 1, PageSize: 1},
	})
	if err != nil {
		return err
	}
	if total > 0 {
		return nil
	}

	g, err := repos.Group.GetBySlug(ctx, "default")
	if err != nil {
		g = &domain.Group{
			Slug:      "default",
			Name:      "Default",
			TagFilter: domain.TagFilter{All: true},
		}
		if err := repos.Group.Create(ctx, g); err != nil {
			return err
		}
	}

	pw, err := idgen.NewPassword()
	if err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	subToken, err := idgen.NewSubToken()
	if err != nil {
		return err
	}
	now := time.Now()
	u := &domain.User{
		UPN:                "admin",
		PasswordHash:       string(hash),
		Role:               domain.RoleAdmin,
		SubToken:           subToken,
		UUID:               idgen.NewUUID(),
		GroupID:            g.ID,
		TrafficResetPeriod: domain.ResetMonthly,
		TrafficPeriodStart: &now,
		Enabled:            true,
		Remark:             "bootstrap admin",
		SSOProvider:        domain.SSOProviderLocal,
		SSOSubject:         "admin",
	}
	if err := repos.User.Create(ctx, u); err != nil {
		return err
	}

	log.Info("bootstrap admin created",
		"upn", u.UPN,
		"password", pw,
		"user_id", u.ID,
		"group", g.Slug)
	return nil
}

// defaultTemplateDNSHosts are the hosts a new allowlist group's base allowance is
// suggested from: the encrypted-DNS servers the default subscription templates
// resolve through the proxy. They are read from the templates as they are now
// (an admin's edits included), never from a built-in list.
func defaultTemplateDNSHosts(ctx context.Context, repo ports.TemplateRepo) ([]string, error) {
	var templates []domain.Template
	for _, client := range []domain.ClientType{domain.ClientMihomo, domain.ClientSingBox} {
		t, err := repo.GetDefault(ctx, client)
		switch {
		case errors.Is(err, domain.ErrNotFound):
			continue
		case err != nil:
			return nil, err
		}
		templates = append(templates, *t)
	}
	if len(templates) == 0 {
		return nil, domain.ErrNotFound
	}
	return destgroup.ProxiedDNSHosts(templates...)
}
