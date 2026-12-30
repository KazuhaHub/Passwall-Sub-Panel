// Package http wires up the HTTP transport layer.
package http

import (
	"context"
	stdhttp "net/http"
	"strings"
	"sync"
	"time"

	nodeprotocol "github.com/KazuhaHub/passwall-protocol/protocol"
	"github.com/gin-gonic/gin"

	"github.com/KazuhaHub/passwall-sub-panel/internal/config"
	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/jwtutil"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/log"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/operationgate"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/panelpath"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/sourceaddr"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/subdevice"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/alert"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/audit"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/auth"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/authpolicy"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/captcha"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/cert"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/front"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/geo"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/group"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/linkprobe"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/login2fa"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/loginguard"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/mailer"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/node"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/nodehealth"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/nodemetrics"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/officialrules"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/passkey"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/reconcile"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/recovery"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/registration"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/render"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/route"
	syncsvc "github.com/KazuhaHub/passwall-sub-panel/internal/service/sync"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/traffic"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/transit"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/twofa"
	"github.com/KazuhaHub/passwall-sub-panel/internal/service/user"
	"github.com/KazuhaHub/passwall-sub-panel/internal/transport/http/handler"
	"github.com/KazuhaHub/passwall-sub-panel/internal/transport/http/middleware"
	"github.com/KazuhaHub/passwall-sub-panel/internal/version"
)

// AsyncDispatcher launches handler-spawned background work under the
// panel's lifecycle: ctx fires Done when the panel is shutting down so
// post-response goroutines stop reaching for cancelled DB / SMTP / 3X-UI
// calls, and the WaitGroup behind Go() lets App.Shutdown drain in-flight
// work before the process exits. The implementation lives in
// internal/app to avoid a dependency cycle.
type AsyncDispatcher interface {
	// Context returns the panel's background context. It is cancelled
	// at the start of Shutdown.
	Context() context.Context
	// Go runs fn in a new goroutine tracked by the panel's WaitGroup
	// and shielded by safego.Recover. name is used as the log label.
	Go(name string, fn func(ctx context.Context))
}

// Deps bundles every dependency the HTTP layer needs. App-startup wiring
// populates this and passes it to NewRouter.
type Deps struct {
	// SourceGuard is the source guard's administrator view (line editor panel,
	// Cloudflare ranges, add-a-refused-source). Optional: absent, its routes are
	// not registered.
	SourceGuard   handler.SourceGuardView
	OperationGate *operationgate.Gate
	Cfg           *config.Config
	Repos         ports.Repos
	// GeoRecords is the read side of the concurrent-location detector, the
	// same rows the traffic poll writes each cycle. Optional: a deployment
	// without it gets a 503 from the endpoint rather than an empty list, so
	// "nothing to report" stays distinguishable from "cannot report".
	GeoRecords handler.GeoRecordLister
	// RiskSignals is the read side of the observe-only risk signals, the rows
	// the hourly worker writes. Optional like GeoRecords: absent, the
	// endpoint answers 503 rather than an empty list.
	RiskSignals handler.RiskSignalLister
	// RiskQueue counts the accounts that need action now, for the
	// notification bell's one risk entry — in practice the same service as
	// RiskCenter, a separate field because the bell needs a COUNT and the
	// risk center the rows. Optional like every alert source: absent, the
	// bell has no such entry; TestBuildWiresTheRiskQueueBell guards that
	// Build does not leave it out.
	RiskQueue alert.RiskQueueCounter
	// RiskCenter is the risk center's read side (风控中心): the attention
	// queue, one account's drawer and the levels, the live connections and
	// their refresh, the connection history, the flag records. An
	// interface, so a deployment that leaves it out passes a true nil and
	// its routes answer 503 rather than an empty list;
	// TestBuildWiresTheRiskCenter guards that Build does not.
	RiskCenter handler.RiskCenterService
	// RiskReview is the risk center's review actions: dismiss an account's
	// signals until they escalate, trust an account (and, when asked, lift
	// the location detector's own hold). An interface for RiskCenter's
	// reason: left out, the four routes answer 503 rather than pretend;
	// TestBuildWiresTheRiskReview guards that Build does not leave it out.
	RiskReview handler.RiskReviewService
	// DeviceHasher keys the device a subscription client declares (x-hwid)
	// into the per-account digest sub_logs keeps. Nil disables capture: /sub
	// serves exactly as before and every fetch logs as anonymous. Built by
	// the composition root from the panel secret, so the handler never sees
	// key material; TestBuildRecordsTheDeclaredDeviceOnEveryLoggedFetch
	// guards that it is actually handed over.
	DeviceHasher *subdevice.Hasher
	Pool         ports.XUIPool
	Auth         *auth.Service
	SAML         *auth.SAMLService
	OIDC         *auth.OIDCService
	User         *user.Service
	Group        *group.Service
	Node         *node.Service
	Cert         *cert.Service
	Render       *render.Service
	// OfficialRules updates the official rule set online.
	OfficialRules *officialrules.Service
	Audit         *audit.Service
	Sync          *syncsvc.Service
	Traffic       *traffic.Service
	Mail          *mailer.Service
	Reconcile     *reconcile.Service
	Geo           *geo.Service
	NodeSync      handler.NodeSyncService
	// Fronts is the SNI front service shared with the node saves and the sync.
	Fronts *front.Service
	// Routes is the routing-by-destination service shared with the sync.
	Routes *route.Service
	// Dest is the access-control API's wiring. Its routes are always
	// registered, so that "admin only" is provable with nothing wired; a
	// field left out makes the routes that need it answer 503.
	// TestBuildWiresTheAccessControlAPI guards that Build fills it.
	Dest handler.DestWiring
	// Legal is the privacy and terms wiring. Optional in the sense that a field
	// left out makes the public document answer 404 and the admin routes 503, so
	// an omission compiles and fails only when the page is opened:
	// TestBuildWiresTheLegalAPI.
	Legal            handler.LegalWiring
	NodeAgentUpgrade handler.NativeAgentUpgradeService
	NodeDiagnostics  handler.NodeDiagnosticsService
	// NodeMetrics serves the resource-telemetry API. Optional: absent, its
	// routes are simply not registered, so a build without host telemetry does
	// not answer 200 with an empty series.
	NodeMetrics  *nodemetrics.Service
	NodeReleases ports.NodeReleaseCatalog
	// NodeInstallTemplate renders a registered node's installation script from the
	// release the Node project published. Optional in the same way the catalog is,
	// except that its absence refuses the installation endpoints rather than
	// leaving them unregistered: an operator who asks for a script must be told why
	// they cannot have one.
	NodeInstallTemplate ports.NodeInstallTemplate
	// CoreCatalog is the reviewed catalog of proxy-core releases. Optional in the
	// same sense as the others: absent, the core endpoints answer 503, which is
	// what "the panel is running and its source is not" deserves.
	CoreCatalog     ports.CoreCatalog
	ServerMigration handler.ServerMigrationPreviewer
	Async           AsyncDispatcher

	// SharedClients answers, for one user, which panels hold their clients and
	// whether each can store the connection caps. Read-only; serves the
	// /limit-enforcement endpoint. Optional for the same reason GeoRecords is:
	// absent, that endpoint answers 503 rather than an empty list, so "this
	// build cannot tell you" stays distinguishable from "nothing is wrong".
	SharedClients handler.LimitEnforcementReader

	// EnrollProbe asks a candidate panel who it is, for a panel spec that is
	// NOT yet in the pool. Node enrollment needs it: nothing may be stored
	// until one of the node's addresses has actually answered, and a panel row
	// that cannot be reached is worse than none — it looks configured, so the
	// operator debugs the panel instead of the topology.
	//
	// Injected by the composition root rather than built here, so transport
	// keeps no dependency on a concrete adapter. Nil disables enrollment: the
	// endpoints answer 503, which is honest about "this build cannot do it"
	// rather than failing later in a way that looks like the node's fault.
	EnrollProbe func(ctx context.Context, p *domain.XUIPanel) (*ports.ServerStatus, error)

	// Rate-limit caps resolved from the DB settings table at startup. The
	// middleware uses fixed buckets so admin edits require a restart for
	// these to refresh. JWT TTLs are NOT here — the issuer reads them
	// live via auth.Service.AccessTTL/RefreshTTL.
	SubPerIPPerMin   int
	LoginPerIPPerMin int
	JWTParams        *jwtutil.ParamsCache
	Paths            *panelpath.Resolver
}

// NewRouter returns the configured HTTP handler, including the runtime panel
// prefix dispatcher in front of the Gin route tree.
// previewPOST registers a read-only preview: a POST only because it carries an
// editor's draft, computing and writing nothing (ADR 0042 §5). The route is
// marked with middleware.AuditReadOnly so no audit row is written. Every call
// site is named in TestReadOnlyPreviewRoutesAreNamed; adding one is a reviewed
// decision, never a side effect of a path that happens to look like a preview.
func previewPOST(g *gin.RouterGroup, relativePath string, handlers ...gin.HandlerFunc) {
	g.POST(relativePath, append([]gin.HandlerFunc{middleware.AuditReadOnly()}, handlers...)...)
}

func NewRouter(d Deps) stdhttp.Handler {
	paths := d.Paths
	if paths == nil {
		paths = panelpath.NewResolver(d.Repos.Settings)
	}
	authUserCache := middleware.NewAuthUserCache(4096, 60*time.Second)
	if d.User != nil {
		d.User.SetAuthInvalidator(authUserCache.Invalidate)
	}
	g := gin.New()
	tp := trustedProxies(d.Cfg.HTTP.TrustedProxies)
	if err := g.SetTrustedProxies(tp); err != nil {
		panic("invalid trusted proxies: " + err.Error())
	}
	// WARN when the trust list is wide-open: every proxy header
	// (CF-Connecting-IP, X-Forwarded-For, etc.) is honored from any
	// source, so a direct connection can spoof a client IP and bypass
	// per-IP rate limiters. Only safe when the listen port isn't
	// publicly reachable (Docker network, UNIX socket, etc.).
	for _, cidr := range tp {
		if cidr == "0.0.0.0/0" || cidr == "::/0" {
			log.Warn("trusted_proxies trusts all sources — proxy headers (CF-Connecting-IP / X-Forwarded-For) can be spoofed by direct connections; lock to your proxy/CDN IP ranges or set trusted_proxies=none when listening directly")
			break
		}
	}
	// Real client IP discovery — zero-config defaults that work behind any
	// common reverse proxy without admin tuning. Order matters: CDN-specific
	// single-IP headers come first so they win over the standard XFF chain.
	// CAVEAT: under a wide-open trusted_proxies list (the zero-config default),
	// Gin treats every direct connection as a trusted proxy, so an attacker
	// connecting directly can forge any of these headers and fully control the
	// resolved ClientIP — rate-limit / login-lockout / audit IP keys are
	// spoofable in that mode (hence the WARN above). Lock trusted_proxies to
	// your real proxy/CDN ranges (or set it to "none" when listening directly)
	// for a trustworthy client IP. See the trustedProxies doc below.
	g.RemoteIPHeaders = []string{"CF-Connecting-IP", "X-Real-IP", "X-Forwarded-For"}
	g.Use(newAccessLogger(nil), gin.Recovery())
	// Security headers (HSTS / X-Frame-Options / X-Content-Type-Options /
	// Referrer-Policy / CSP). Mounted early so every later handler — SPA
	// fallback, SAML metadata, sub render — picks them up by default.
	g.Use(middleware.SecurityHeaders())
	// Mark /api responses uncacheable. Mounted right after SecurityHeaders and
	// before every route so the default applies, while a handler that has
	// thought about its own caching (/api/i18n/:lang serves no-cache + ETag)
	// still overrides it. See NoStoreAPI for why the absence of a directive was
	// not the same as "do not cache".
	g.Use(middleware.NoStoreAPI())
	// Stash the trusted-proxy decision into each request's context so handler
	// helpers holding only an *http.Request (sub-URL inference, SAML SP entity
	// URLs) can refuse to honour an attacker-supplied X-Forwarded-Host.
	g.Use(middleware.ProxyTrust())
	g.Use(middleware.BackendOperationGate(d.OperationGate))
	// 1 MiB default body cap. It covers every admin write + the typical
	// SAMLResponse (which is ~80 KiB); the node sync protocol has its own shared
	// 16 MiB limit for full fleet reports. Audit middleware later does
	// io.ReadAll(body) — without these caps that's a memory-exhaustion vector.
	//
	// The rule-set admin family gets 8 MiB: a rule set is one YAML string inside
	// a JSON body, and large community lists (tens of thousands of lines) pass
	// 1 MiB. Rule sets are saved under /rules/:slug, so this is a prefix match.
	// The engine sits behind panelDispatch, which has already stripped a custom
	// panel_path, so the prefix needs no panel-path variant. Nothing else widens.
	g.Use(middleware.BodyLimitByPathPrefix(1<<20, map[string]int64{
		"/v1/node/sync": nodeprotocol.MaxSyncBodyBytes,
	}, map[string]int64{
		"/api/admin/rules/": ruleSetBodyLimit,
	}))
	// Audit middleware lives at the engine level so it covers admin
	// endpoints AND the login attempt AND user self-service writes. The
	// path/method filter inside the middleware short-circuits cheaply for
	// everything else (static assets, sub fetches, health probes).
	// Dispatch the audit INSERT off the request thread when we have an
	// async dispatcher wired (production). Test paths that build a
	// router without one fall through to the synchronous legacy path.
	var auditDispatch middleware.AsyncDispatch
	if d.Async != nil {
		auditDispatch = d.Async.Go
	}
	g.Use(middleware.AuditWrites(d.Audit, auditDispatch))

	// Public endpoints
	g.GET("/health", handler.Health)
	g.GET("/api/version", handler.Version)
	if d.NodeSync != nil && d.Repos.NodeAgent != nil {
		nodeAuth, err := handler.NewNodeBearerAuthenticator(d.Repos.NodeAgent)
		if err != nil {
			panic("configure native node authentication: " + err.Error())
		}
		// The agent repository is already required by this branch for
		// authentication; the recorder reuses it through a one-method interface so
		// the sync handler cannot reach the rest of it.
		nodeSync, err := handler.NewNodeSyncHandler(d.NodeSync, nodeAuth,
			handler.WithNodeRefusalRecorder(d.Repos.NodeAgent),
			// Compressed request bodies are taken only from an agent whose
			// stored declaration includes sync.gzip.v1.
			handler.WithNodeCapabilityReader(d.Repos.NodeAgent))
		if err != nil {
			panic("configure native node sync: " + err.Error())
		}
		// The client address is resolved here, through the trusted-proxy
		// setting, and handed down: it is what the panel records as the
		// server's address (a default the administrator sees and can change).
		g.POST("/v1/node/sync", func(c *gin.Context) {
			c.Request = c.Request.WithContext(sourceaddr.With(c.Request.Context(), c.ClientIP()))
			nodeSync.ServeHTTP(c.Writer, c.Request)
		})
	}

	// Subscription handler — uses dynamic path from settings.
	// The actual route is registered via NoRoute handler for dynamic path support.
	// Reads the same rows the traffic poll writes. Constructed from the DB
	// handle rather than added to the repo bundle: the poll's store interface
	// is satisfied structurally, so a ports declaration would add a name
	// without adding a guarantee.
	geoAnomalyH := handler.NewAdminGeoAnomalyHandler(d.GeoRecords, d.Repos.User)
	// The risk signals, with each account's geo verdict beside them, read
	// from the same rows the Geo tab lists rather than a second copy.
	riskSignalsH := handler.NewAdminRiskSignalHandler(d.RiskSignals, d.GeoRecords)
	riskCenterH := handler.NewAdminRiskCenterHandler(d.RiskCenter)
	riskReviewH := handler.NewAdminRiskReviewHandler(d.RiskReview)
	// Node self-enrollment handler. Constructed here rather than inside the
	// admin block because one of its three routes is admin-only and two are
	// public, and they must share the same token store.
	enrollPublic := handler.NewNodeEnrollHandler(d.Repos.AuthToken, d.Repos.XUIPanel, d.Pool, d.EnrollProbe)
	var bootstrapPublic *handler.NodeBootstrapHandler

	subHandler := handler.NewSubHandler(d.User, d.Render, d.Repos.SubLog, d.Repos.ScopedSettings, d.Repos.User, d.Mail, d.Async, d.DeviceHasher)
	subLimiter := middleware.NewPerIPLimiter(d.SubPerIPPerMin, time.Minute)
	subLimiter.SetLimitFunc(newSettingsIntCache(d.Repos.Settings, d.SubPerIPPerMin, func(s ports.UISettings) int { return s.SubPerIPPerMin }).get)

	// 2FA (TOTP) service — shared by the login challenge, the user self-service
	// enrollment endpoints, and the admin break-glass reset.
	twofaSvc := twofa.New(twofa.Deps{
		Users:    d.Repos.User,
		Settings: d.Repos.ScopedSettings,
		// So disabling TOTP keeps the recovery codes when a passkey remains as the
		// account's second factor (see twofa.clearTOTPKeepingFactors).
		PasskeyCount: func(ctx context.Context, userID int64) (int, error) {
			creds, err := d.Repos.WebAuthn.FindByUserID(ctx, userID)
			return len(creds), err
		},
	})

	// Passkey (WebAuthn) service — shared by the usernameless login endpoints and
	// the profile-page enrollment/management endpoints.
	passkeySvc := passkey.New(passkey.Deps{Creds: d.Repos.WebAuthn, Users: d.Repos.User, Settings: d.Repos.ScopedSettings})

	// Email-as-2FA service — emails a one-time login code as an alternative 2FA
	// factor (admin opt-in). Reuses the auth_tokens OTP machinery.
	login2faSvc := login2fa.New(login2fa.Deps{Tokens: d.Repos.AuthToken, Mail: d.Mail, Settings: d.Repos.ScopedSettings})

	// One shared captcha service: the image-challenge store must be the same
	// instance that issues (/auth/captcha) and verifies (login/register/forgot).
	captchaSvc := captcha.NewService()

	// Auth endpoints
	authLocal := handler.NewAuthLocalHandler(d.Auth, d.User, d.SAML, d.OIDC, d.Repos.ScopedSettings, d.Repos.AuthEvent,
		loginguard.New(d.Repos.AuthEvent), captchaSvc, twofaSvc, passkeySvc, login2faSvc)
	authLocal.SetLegal(d.Legal.Service)
	loginLimiter := middleware.NewPerIPLimiter(d.LoginPerIPPerMin, time.Minute)
	loginLimiter.SetLimitFunc(newSettingsIntCache(d.Repos.Settings, d.LoginPerIPPerMin, func(s ports.UISettings) int { return s.LoginPerIPPerMin }).get)
	authGroup := g.Group("/api/auth")
	{
		authGroup.GET("/methods", authLocal.Methods)
		// Image-captcha challenge for the login form. Shares the login limiter
		// so it can't be hammered to churn the captcha store.
		authGroup.GET("/captcha", loginLimiter.Handler(), authLocal.Captcha)
		authGroup.POST("/local/login", loginLimiter.Handler(), authLocal.Login)
		// Second factor of a 2FA login — exchanges the pending token + code for a
		// real session. Behind the login limiter so the code can't be brute-forced.
		authGroup.POST("/2fa/verify", loginLimiter.Handler(), authLocal.TwoFAVerify)
		// Alternative 2FA verification methods (v3.7.0): email one-time code and
		// passkey assertion. All share the login limiter.
		authGroup.POST("/2fa/email/send", loginLimiter.Handler(), authLocal.TwoFAEmailSend)
		authGroup.POST("/2fa/passkey/begin", loginLimiter.Handler(), authLocal.TwoFAPasskeyBegin)
		authGroup.POST("/2fa/passkey/finish", loginLimiter.Handler(), authLocal.TwoFAPasskeyFinish)
		// Usernameless (discoverable) passkey login. Behind the login limiter so
		// /begin isn't a free challenge-churn / DoS surface.
		passkeyAuth := handler.NewAuthPasskeyHandler(passkeySvc, d.Auth, d.Repos.Settings, d.Repos.AuthEvent)
		authGroup.POST("/passkey/begin", loginLimiter.Handler(), passkeyAuth.LoginBegin)
		authGroup.POST("/passkey/finish", loginLimiter.Handler(), passkeyAuth.LoginFinish)
		// Refresh shares the login limiter — refresh storms from a misbehaving
		// client should be throttled just like brute-force login attempts.
		authGroup.POST("/refresh", loginLimiter.Handler(), authLocal.Refresh)
		// Self-service password recovery (v3.7.0). Both share the login limiter:
		// forgot is the email-bombing throttle, reset is the token-guessing one.
		recoverySvc := recovery.New(recovery.Deps{
			Users:       d.Repos.User,
			Tokens:      d.Repos.AuthToken,
			Mail:        d.Mail,
			Settings:    d.Repos.Settings,
			SetPassword: d.User.SetPassword,
		})
		recoveryH := handler.NewAuthRecoveryHandler(recoverySvc, d.Repos.Settings, captchaSvc)
		authGroup.POST("/forgot-password", loginLimiter.Handler(), recoveryH.Forgot)
		authGroup.POST("/reset-password", loginLimiter.Handler(), recoveryH.Reset)
		// Self-service registration (v3.7.0). Email-verify reuses the auth_tokens
		// infrastructure; both endpoints share the login rate limiter.
		registerSvc := registration.New(registration.Deps{
			Users:    d.User,
			Groups:   d.Repos.Group,
			Tokens:   d.Repos.AuthToken,
			Mail:     d.Mail,
			Settings: d.Repos.Settings,
		})
		registerH := handler.NewAuthRegisterHandler(registerSvc, d.Repos.Settings, captchaSvc)
		registerH.SetLegal(d.Legal.Service)
		authGroup.POST("/register", loginLimiter.Handler(), registerH.Register)
		authGroup.POST("/resend-verification", loginLimiter.Handler(), registerH.ResendVerification)
		authGroup.POST("/verify-email", loginLimiter.Handler(), registerH.VerifyEmail)
		// SAML endpoints stay registered even when SSO is currently
		// disabled — the underlying service rejects calls until admin
		// re-enables it. That way an admin who flips SSO on in the panel
		// doesn't need a restart for the routes to appear.
		samlHandler := handler.NewAuthSAMLHandler(d.SAML, d.Auth, d.User, d.Repos.AuthEvent)
		authGroup.GET("/saml/login", samlHandler.Login)
		// ACS is unauthenticated and parses attacker-supplied XML. Non-exclusive
		// canonicalisation of a SignedInfo still costs O(depth^2) memory below
		// etree's 1024-node depth cap (~52 MiB from a 7 KiB body), so the per-IP
		// limiter is what bounds concurrent amplification. See GHSA-qhrp-hfff-vphr.
		authGroup.POST("/saml/acs", loginLimiter.Handler(), samlHandler.ACS)
		authGroup.GET("/saml/metadata", samlHandler.Metadata)

		oidcHandler := handler.NewAuthOIDCHandler(d.OIDC, d.Auth, d.User, d.Repos.AuthEvent)
		authGroup.GET("/oidc/login", oidcHandler.Login)
		authGroup.GET("/oidc/callback", oidcHandler.Callback)

		ssoComplete := handler.NewAuthSSOCompleteHandler(d.Auth, d.User)
		authGroup.GET("/sso-complete", ssoComplete.Complete)
	}

	// Public UI language packs. Unauthenticated on purpose: the login screen must
	// render in a custom language before anyone signs in. Serves only UI text (no
	// secrets); ETag-cached so repeat page loads revalidate cheaply.
	// The published terms and privacy documents: public, no session.
	g.GET("/api/legal/:kind", handler.NewLegalPublicHandler(d.Legal.Service).Get)

	i18nPub := handler.NewI18nPublicHandler(d.Repos.Locale)
	g.GET("/api/i18n/langs", i18nPub.Langs)
	g.GET("/api/i18n/:lang", i18nPub.Bundle)

	// Authenticated user self-service
	// "Require 2FA" enforcement: decides whether an account must enroll a second
	// factor before using the panel, and the middleware that gates it. Shared by
	// the user, staff and admin trees + the /user/me profile flag.
	enroll2FA := authpolicy.New(authpolicy.Deps{Groups: d.Repos.Group, Passkeys: d.Repos.WebAuthn, Settings: d.Repos.ScopedSettings})
	require2FAGate := middleware.Require2FAEnrollment(enroll2FA, d.User)

	userMe := handler.NewUserMeHandler(d.User, d.Traffic, d.Repos.ScopedSettings, d.Group, twofaSvc, passkeySvc, enroll2FA, d.Render)
	userMe.SetLegal(d.Legal.Service)
	userGroup := g.Group("/api/user/me",
		middleware.RequireAuth(d.Auth, d.User, authUserCache),
		// Operators are included so that an operator forced to enroll 2FA (via the
		// staff-wide / group / per-user requirement) can actually reach the
		// self-service enrollment ceremonies + /user/me — otherwise the gate below
		// would 403 them at RequireRole and lock them out with no way to enroll.
		// Per-handler logic already scopes what these endpoints do.
		middleware.RequireRole(domain.RoleUser, domain.RoleOperator, domain.RoleAdmin),
		require2FAGate,
	)
	{
		userGroup.GET("", userMe.Profile)
		userGroup.GET("/traffic", userMe.Traffic)
		userGroup.GET("/traffic/history", userMe.TrafficHistory)
		userGroup.GET("/server-status", userMe.ServerStatus)
		// The caller's own sync tasks. The target comes from the session, never
		// from the request.
		userGroup.GET("/sync-status", userMe.SyncStatus)
		userGroup.GET("/rules", userMe.GetRules)
		userGroup.PUT("/rules", userMe.PutRules)
		userGroup.GET("/rules/context", userMe.RulesContext)
		// A POST only because it carries the draft: it renders and writes
		// nothing, so it stays out of the audit like the admin previews.
		previewPOST(userGroup, "/rules/check", userMe.CheckRules)
		// Where would a connection go in my own subscription, with or without
		// the rules I have not saved yet. Open to a read-only account too.
		previewPOST(userGroup, "/rules/explain", userMe.ExplainRules)
		// The caller's own address-family preference for the subscription
		// (ADR 0045); open to every role like the rest of /user/me.
		userGroup.PUT("/sub-address-family", userMe.PutSubAddressFamily)
		// Accept the current terms and privacy version (the consent prompt).
		userGroup.POST("/legal/accept", userMe.AcceptLegal)
		userGroup.POST("/emergency-access", userMe.EmergencyAccess)
		userGroup.POST("/reset-credentials", userMe.ResetCredentials)
		userGroup.POST("/change-password", userMe.ChangePassword)
		// 2FA (TOTP) self-service enrollment / disable.
		userGroup.POST("/2fa/begin", userMe.Begin2FA)
		userGroup.POST("/2fa/enable", userMe.Enable2FA)
		userGroup.POST("/2fa/disable", userMe.Disable2FA)
		// Recovery-code rotation is step-up gated (current code as proof) and
		// rate-limited like other credential endpoints.
		userGroup.POST("/2fa/recovery/regenerate", loginLimiter.Handler(), userMe.RegenerateRecovery2FA)
		// Passkey step-up: authorize disable-TOTP / regenerate-recovery with a
		// passkey assertion (for users who hold a passkey but not their TOTP code).
		userGroup.POST("/2fa/stepup/passkey/begin", loginLimiter.Handler(), userMe.StepUpPasskeyBegin)
		userGroup.POST("/2fa/stepup/passkey/finish", loginLimiter.Handler(), userMe.StepUpPasskeyFinish)
		// Passkey (WebAuthn) self-service enrollment / management.
		userGroup.GET("/passkeys", userMe.ListPasskeys)
		userGroup.POST("/passkeys/begin", userMe.BeginPasskeyEnroll)
		userGroup.POST("/passkeys/finish", userMe.FinishPasskeyEnroll)
		userGroup.PATCH("/passkeys/:id", userMe.RenamePasskey)
		userGroup.DELETE("/passkeys/:id", userMe.DeletePasskey)
	}

	// Admin API.
	//
	// The /api/admin/* tree splits into two role gates:
	//   • staffGroup   — admin OR operator. Day-to-day work that doesn't touch
	//                    integration credentials or system-wide config: user
	//                    CRUD, traffic, sync tasks, sub logs, audit read,
	//                    template/rule reads, etc.
	//   • adminGroup   — admin only. Anything that holds passwords / API
	//                    tokens / SSO secrets, can lock the panel out, or
	//                    rewrites global behavior: 3X-UI panel CRUD, system
	//                    settings, mail SMTP / templates, SAML/OIDC, rule
	//                    set + template writes, audit clear.
	// Both share the AuditWrites engine-level middleware.
	staffGroup := g.Group("/api/admin",
		middleware.RequireAuth(d.Auth, d.User, authUserCache),
		middleware.RequireRole(domain.RoleAdmin, domain.RoleOperator),
		require2FAGate,
	)
	adminGroup := g.Group("/api/admin",
		middleware.RequireAuth(d.Auth, d.User, authUserCache),
		middleware.RequireRole(domain.RoleAdmin),
		require2FAGate,
	)
	{
		users := handler.NewAdminUserHandler(d.User, d.Repos.Settings, d.Mail, d.Async, twofaSvc, passkeySvc).
			WithLimitEnforcement(d.SharedClients, d.Repos.XUIPanel)
		if d.Render != nil {
			users.WithRulesPreviewer(d.Render)
		}
		if d.Group != nil {
			users.WithMembershipPreview(d.Group)
		}
		// User CRUD is the operator's bread and butter. Handler-level guard
		// in users.Update prevents operators from creating/promoting other
		// admins or modifying an existing admin's role.
		staffGroup.GET("/users", users.List)
		staffGroup.POST("/users", users.Create)
		staffGroup.GET("/users/:id", users.Get)
		staffGroup.PUT("/users/:id", users.Update)
		previewPOST(staffGroup, "/users/:id/group-preview", users.PreviewGroupChange)
		staffGroup.DELETE("/users/:id", users.Delete)
		staffGroup.POST("/users/:id/reset-credentials", users.ResetCredentials)
		staffGroup.POST("/users/:id/reset-password", users.ResetPassword)
		staffGroup.POST("/users/:id/reset-emergency-usage", users.ResetEmergencyUsage)
		staffGroup.POST("/users/:id/reset-2fa", users.Reset2FA)
		staffGroup.POST("/users/:id/2fa/recovery/regenerate", users.RegenerateUser2FARecovery)
		// Passkey management (v3.7.0). List is read-only metadata; the revoke
		// paths are break-glass for a lost/compromised authenticator.
		staffGroup.GET("/users/:id/passkeys", users.ListUserPasskeys)
		staffGroup.DELETE("/users/:id/passkeys", users.RevokeAllUserPasskeys)
		staffGroup.DELETE("/users/:id/passkeys/:pkid", users.RevokeUserPasskey)
		staffGroup.POST("/users/:id/unlink-sso", users.UnlinkSSO)
		staffGroup.POST("/users/:id/set-enabled", users.SetEnabled)
		staffGroup.POST("/users/:id/set-service-status", users.SetServiceStatus)
		// What local sync work is still observable for this user. Read-only, and
		// scoped by role inside the handler: an admin may inspect a deleted
		// target, an operator may not (ADR 0034).
		staffGroup.GET("/users/:id/sync-status", users.GetSyncStatus)
		// adminGroup, not staffGroup: the answer names every panel the user is
		// on and how each one is configured, which is deployment shape rather
		// than day-to-day user work — the same line the diagnostics snapshot
		// is held to.
		adminGroup.GET("/users/:id/limit-enforcement", users.LimitEnforcement)
		staffGroup.GET("/users/:id/rules", users.GetRules)
		staffGroup.PUT("/users/:id/rules", users.PutRules)

		var frontsForServers *front.Service
		nodes := handler.NewAdminNodeHandler(d.Node, d.Sync, d.Repos.Ownership, d.Repos.User, d.Repos.XUIPanel, d.Repos.PSPClient, d.Repos.Certificate)
		if d.Group != nil {
			nodes.WithLineVisibility(d.Group)
		}
		nodes.WithAudit(d.Repos.Audit)
		// A batch scan can fan out to hundreds of bounded TLS probes on the
		// selected node. Keep it admin-only and rate-limit repeated launches per
		// source IP; 3X-UI applies its own task/concurrency/SSRF caps downstream.
		realityScanLimiter := middleware.NewPerIPLimiter(6, time.Minute)
		// Reads + toggle-enabled are operator-safe; create/update/delete and
		// the import / claim flows touch 3X-UI panels directly, admin only.
		staffGroup.GET("/nodes", nodes.List)
		// Per-line subscription order: the staff may read it, only an
		// administrator may rearrange it (same split as the legacy reorder below).
		staffGroup.GET("/nodes/order", nodes.ListOrder)
		staffGroup.GET("/nodes/:id", nodes.Get)
		staffGroup.POST("/nodes/:id/set-enabled", nodes.SetEnabled)
		staffGroup.GET("/nodes/unmanaged", nodes.ListUnmanaged)
		adminGroup.POST("/nodes/import", nodes.ImportExisting)
		// Separator endpoints: dedicated table since v3.0.0-beta.7, but URL
		// path stays under /admin/nodes/separator so the existing front-end
		// router doesn't need to learn a new top-level prefix.
		staffGroup.GET("/nodes/separator", nodes.ListSeparators)
		adminGroup.POST("/nodes/separator", nodes.CreateSeparator)
		previewPOST(adminGroup, "/nodes/separator/group-preview", nodes.PreviewSeparatorGroups)
		adminGroup.PUT("/nodes/separator/reorder", nodes.ReorderSeparators)
		adminGroup.PUT("/nodes/separator/:id", nodes.UpdateSeparator)
		adminGroup.DELETE("/nodes/separator/:id", nodes.DeleteSeparator)
		adminGroup.POST("/nodes", nodes.CreateInbound)
		previewPOST(adminGroup, "/nodes/setup-preview", nodes.PreviewSetup)
		adminGroup.PUT("/nodes/reorder", nodes.Reorder)
		adminGroup.PUT("/nodes/order", nodes.PutOrder)
		// What a delete would take with it (read-only; the delete itself is below).
		adminGroup.GET("/nodes/:id/delete-impact", nodes.DeleteImpact)
		adminGroup.PUT("/nodes/:id/metadata", nodes.UpdateMetadata)
		// Tunnel-mode relay lines: the confirmed mode switch, the listener's own
		// settings, and the re-copy from the landing.
		if d.SourceGuard != nil {
			sourceGuard := handler.NewAdminSourceGuardHandler(d.SourceGuard, d.Node, d.Repos.Settings)
			adminGroup.GET("/source-guard/cloudflare", sourceGuard.GetCloudflare)
			adminGroup.GET("/nodes/:id/source-guard", sourceGuard.Get)
			adminGroup.POST("/nodes/:id/lines/:line_id/source-cidrs", sourceGuard.AddSource)
		}
		adminGroup.POST("/nodes/:id/lines/:line_id/mode", nodes.SwitchLineMode)
		adminGroup.PUT("/nodes/:id/lines/:line_id/tunnel", nodes.UpdateTunnelListener)
		adminGroup.GET("/nodes/:id/lines/:line_id/tunnel/sync", nodes.PreviewTunnelSync)
		adminGroup.POST("/nodes/:id/lines/:line_id/tunnel/sync", nodes.SyncTunnelFromLanding)
		if d.Repos.TransitProbe != nil && d.Repos.TransitLinks != nil {
			var invalidateSubscriptions func()
			if d.Render != nil {
				invalidateSubscriptions = func() {
					if d.Group != nil {
						d.Group.InvalidateNodeCache()
					}
					d.Render.InvalidateAll()
				}
			}
			probes := handler.NewAdminTransitProbeHandler(d.Repos.Settings, linkprobe.New(d.Repos.ScopedSettings, d.Repos.TransitProbe, nil),
				d.Repos.TransitProbe, d.Repos.TransitLinks, d.Repos.Transit, invalidateSubscriptions)
			adminGroup.GET("/transit/probe-settings", probes.GetSettings)
			adminGroup.PUT("/transit/probe-settings", probes.PutSettings)
			adminGroup.GET("/transit/probes", probes.ListProbes)
		}
		if d.Repos.TransitFronts != nil && d.Repos.XUIPanel != nil && d.Repos.NodeAgent != nil {
			frontSvc := d.Fronts
			if frontSvc == nil {
				frontSvc = front.New(d.Repos.TransitFronts, d.Repos.Node, d.Repos.XUIPanel,
					d.Repos.NodeAgent, d.Repos.Transit, d.Repos.TransitLinks, nil)
			}
			frontsForServers = frontSvc
			fronts := handler.NewAdminFrontHandler(frontSvc, d.Repos.Audit)
			adminGroup.GET("/servers/:id/fronts", fronts.List)
			adminGroup.GET("/servers/:id/fronts/options", fronts.Options)
			adminGroup.GET("/servers/:id/fronts/suggest", fronts.Suggest)
			adminGroup.POST("/servers/:id/fronts", fronts.Create)
			adminGroup.PUT("/servers/:id/fronts/:fid", fronts.Update)
			adminGroup.DELETE("/servers/:id/fronts/:fid", fronts.Delete)
			adminGroup.GET("/servers/:id/ports", fronts.Ports)
		}
		if d.Routes != nil {
			routes := handler.NewAdminRouteHandler(d.Routes, d.Repos.Audit)
			adminGroup.GET("/nodes/:id/routes", routes.Get)
			adminGroup.PUT("/nodes/:id/routes", routes.Put)
			// A read dressed as a POST: it carries the editor's draft and writes nothing.
			previewPOST(adminGroup, "/nodes/:id/routes/check", routes.Check)
		}
		if d.Repos.TransitLinks != nil {
			links := handler.NewAdminTransitHandler(transit.New(d.Repos.Node, d.Repos.Transit).WithLinks(d.Repos.TransitLinks, d.Repos.NodeAgent))
			adminGroup.GET("/transit/links/:entry/:exit", links.GetLink)
			adminGroup.PUT("/transit/links/:entry/:exit", links.UpdateLink)
		}
		// A read dressed as a POST (it carries the editor's draft): see previewPOST.
		previewPOST(adminGroup, "/nodes/:id/line-visibility", nodes.PreviewLineVisibility)
		adminGroup.PUT("/nodes/:id/inbound", nodes.UpdateInboundConfig)
		adminGroup.DELETE("/nodes/:id", nodes.Delete)
		adminGroup.POST("/nodes/:id/detach", nodes.Detach)
		adminGroup.POST("/nodes/:id/recreate-inbound", nodes.RecreateInbound)
		adminGroup.POST("/nodes/:id/claim", nodes.ClaimClient)
		adminGroup.POST("/nodes/generate-reality-keypair", nodes.GenerateRealityKeypair)
		adminGroup.POST("/nodes/reality-public-key", nodes.DeriveRealityPublicKey)
		adminGroup.POST("/nodes/reality-targets/scan", realityScanLimiter.Handler(), nodes.ScanRealityTargets)

		// PSP-managed certificates + DNS credentials (v3.6.4). adminGroup only —
		// these touch ACME private keys and DNS provider secrets.
		certs := handler.NewAdminCertHandler(d.Cert)
		adminGroup.GET("/certs", certs.List)
		adminGroup.GET("/certs/:id", certs.Get)
		adminGroup.POST("/certs", certs.Create)
		adminGroup.PUT("/certs/:id", certs.Update)
		adminGroup.POST("/certs/:id/renew", certs.Renew)
		adminGroup.GET("/certs/:id/download", certs.Download)
		adminGroup.DELETE("/certs/:id", certs.Delete)
		adminGroup.GET("/cert-events", certs.ListEvents)
		adminGroup.GET("/dns-credentials", certs.ListDNSCreds)
		adminGroup.POST("/dns-credentials", certs.CreateDNSCred)
		adminGroup.PUT("/dns-credentials/:id", certs.UpdateDNSCred)
		adminGroup.DELETE("/dns-credentials/:id", certs.DeleteDNSCred)
		adminGroup.GET("/dns-providers", certs.ListProviders)
		// ACME CA accounts (multi-account: certs select which CA account to issue under).
		adminGroup.GET("/acme-accounts", certs.ListACMEAccounts)
		adminGroup.POST("/acme-accounts", certs.CreateACMEAccount)
		adminGroup.PUT("/acme-accounts/:id", certs.UpdateACMEAccount)
		adminGroup.DELETE("/acme-accounts/:id", certs.DeleteACMEAccount)
		adminGroup.GET("/acme-key-types", certs.ListKeyTypes)
		adminGroup.PUT("/nodes/:id/cert-source", certs.SetNodeCertSource)

		groups := handler.NewAdminGroupHandler(d.Group, d.User, d.Repos.User)
		// Group CRUD shapes who can see which nodes — admin-only structure.
		// Operators need to read groups to pick one when creating a user.
		staffGroup.GET("/groups", groups.List)
		staffGroup.GET("/groups/access", groups.Access)
		staffGroup.GET("/groups/:id", groups.Get)
		adminGroup.POST("/groups", groups.Create)
		previewPOST(adminGroup, "/groups/node-preview", groups.PreviewNodes)
		previewPOST(adminGroup, "/groups/:id/node-preview", groups.PreviewNodes)
		adminGroup.PUT("/groups/:id", groups.Update)
		adminGroup.PUT("/groups/:id/layout", groups.UpdateLayout)
		adminGroup.DELETE("/groups/:id", groups.Delete)

		// Per-group setting overrides (v3.8.0). Admin-only — these are policy
		// settings (the 2FA enrollment group in Phase 1). The frontend overlays
		// the returned `overrides` onto the global settings to render the
		// inherit / overridden state per field.
		scopeSettings := handler.NewAdminScopeSettingsHandler(d.Repos.Group, d.Repos.ScopeSettings)
		adminGroup.GET("/groups/:id/scope-settings", scopeSettings.Get)
		adminGroup.PUT("/groups/:id/scope-settings", scopeSettings.SetOverride)
		adminGroup.DELETE("/groups/:id/scope-settings/:type/:name", scopeSettings.DeleteOverride)

		rules := handler.NewAdminRuleSetsHandler(d.Repos.RuleSet, d.Repos.Node, d.Render.InvalidateAll, d.Cfg.ConfigDir, d.Repos.Template).WithGroupPreview(d.Render, d.Repos.User)
		staffGroup.GET("/rules", rules.List)
		// All carry the editor's draft in a POST and write nothing: see previewPOST.
		previewPOST(adminGroup, "/rules/inspect-proxy-groups", rules.InspectProxyGroups)
		previewPOST(adminGroup, "/rules/preview-proxy-groups", rules.PreviewProxyGroups)
		previewPOST(adminGroup, "/rules/explain", handler.NewAdminRuleExplainHandler(d.Render).Explain)
		staffGroup.GET("/rules/:slug", rules.Get)
		adminGroup.PUT("/rules/:slug", rules.Save)
		adminGroup.DELETE("/rules/:slug", rules.Delete)
		adminGroup.POST("/rules/:slug/reset", rules.Reset)

		// The official rule set, updated without a new build. Status and
		// preview are reads (a GET may ask the rules repository, it never
		// writes the rule set); check and update are audited writes.
		// The service is the application's, shared with its background loop;
		// a router built without one (a test) gets its own.
		officialRulesSvc := d.OfficialRules
		if officialRulesSvc == nil {
			officialRulesConfig := officialrules.Config{ConfigDir: d.Cfg.ConfigDir, DataDir: d.Cfg.DataDir}
			if d.Render != nil {
				officialRulesConfig.Invalidate = d.Render.InvalidateAll
			}
			if repo, ok := d.Repos.RuleSet.(interface{ Exclusive(func()) }); ok {
				officialRulesConfig.Exclusive = repo.Exclusive
			}
			officialRulesSvc = officialrules.New(officialRulesConfig)
		}
		officialRules := handler.NewAdminOfficialRulesHandler(officialRulesSvc, d.Repos.Settings)
		adminGroup.PUT("/rules/official/mode", officialRules.SetMode)
		staffGroup.GET("/rules/official/status", officialRules.Status)
		adminGroup.GET("/rules/official/preview", officialRules.Preview)
		adminGroup.POST("/rules/official/check", officialRules.Check)
		adminGroup.POST("/rules/official/update", officialRules.Update)
		adminGroup.GET("/rules/official/replace-preview", officialRules.ReplacePreview)
		adminGroup.POST("/rules/official/replace", officialRules.Replace)

		templates := handler.NewAdminTemplatesHandler(d.Repos.Template, d.Cfg.ConfigDir, d.Repos.RuleSet)
		staffGroup.GET("/templates", templates.List)
		staffGroup.GET("/templates/:slug", templates.Get)
		adminGroup.PUT("/templates/:slug", templates.Save)
		adminGroup.DELETE("/templates/:slug", templates.Delete)
		adminGroup.POST("/templates/:slug/reset", templates.Reset)

		// Runtime-uploaded UI language packs. List is staff-visible; writes are
		// admin-only (uploading global UI content served to everyone is admin
		// infrastructure — see permissions.ts config.write, the SPA-side guard).
		// The public read side is registered outside the auth groups below.
		locales := handler.NewAdminLocalesHandler(d.Repos.Locale)
		staffGroup.GET("/locales", locales.List)
		adminGroup.PUT("/locales/:code", locales.Save)
		adminGroup.DELETE("/locales/:code", locales.Delete)

		// In-process performance counters (docs/observability.md). Admin
		// only: the snapshot describes the deployment's shape and its
		// panels' responsiveness, which is owner information rather than
		// something an operator needs to do their job.
		diagH := handler.NewAdminDiagnosticsHandler()
		// Who the concurrent-location detector currently suspects. adminGroup,
		// not staffGroup: it names people on a signal rather than proof, and
		// what to do about that is the owner's call.
		adminGroup.GET("/geo-anomalies", geoAnomalyH.List)
		// The observe-only risk signals. adminGroup for the same reason, and
		// TestRiskSignalsRouteIsAdminOnly drives the assembled router: the
		// staff and admin groups share this prefix, so the path alone says
		// nothing about the gate.
		adminGroup.GET("/risk-signals", riskSignalsH.List)
		// The risk center: accounts beside their IP addresses (the live
		// connections, and connection_history, the one table that keeps
		// addresses), the flag records, and the attention reads — the queue,
		// one account's drawer and the Users page's levels, which name
		// accounts beside their verdicts. adminGroup for the Geo tab's
		// reason, and more so: TestRiskCenterRoutesAreAdminOnly drives every
		// one through the assembled router. The refresh is a POST, so every
		// click — refused or not — leaves an audit row (AuditWrites).
		adminGroup.GET("/risk-center/queue", riskCenterH.Queue)
		adminGroup.GET("/risk-center/users/:id", riskCenterH.User)
		adminGroup.GET("/risk-center/levels", riskCenterH.Levels)
		adminGroup.GET("/risk-center/live", riskCenterH.Live)
		adminGroup.POST("/risk-center/live/refresh", riskCenterH.Refresh)
		adminGroup.GET("/risk-center/connections", riskCenterH.Connections)
		adminGroup.GET("/risk-center/flags", riskCenterH.Flags)
		// The review actions: what an admin decides about an account the
		// queue lists. adminGroup for the same reason — deciding that an
		// account's signals need no action is the owner's call, and a trust
		// can lift the detector's hold. Each is a POST or DELETE, so each
		// leaves one audit row, the note included (AuditWrites) — a row the
		// staff-readable audit read leaves out for anyone but an admin, like
		// every row under /risk-center/ (TestRiskCenterAuditRowsAreAdminOnly).
		adminGroup.POST("/risk-center/users/:id/dismiss", riskReviewH.Dismiss)
		adminGroup.DELETE("/risk-center/users/:id/dismiss", riskReviewH.Undismiss)
		adminGroup.POST("/risk-center/users/:id/trust", riskReviewH.Trust)
		adminGroup.DELETE("/risk-center/users/:id/trust", riskReviewH.Untrust)
		// The policy: every concurrent-location and risk-signal setting,
		// with the shipped defaults and the runtime values in effect.
		// adminGroup for the same reason — it decides whom the detectors
		// accuse and when one suspends somebody's service. The PUT is
		// audited like every write here, and it shares the system
		// settings PUT's write lock: both save the whole settings record.
		riskPolicyH := handler.NewAdminRiskPolicyHandler(d.Repos.Settings)
		adminGroup.GET("/risk-center/policy", riskPolicyH.Get)
		adminGroup.PUT("/risk-center/policy", riskPolicyH.Put)
		// Access control's settings (the debounce, the list refresh interval,
		// the geosite update mode): the same arrangement — adminGroup, the
		// one writer of its dest_* keys, the system settings PUT's write
		// lock — and its audit rows are the owner's too
		// (adminOnlyAuditTargets). The rest of the access-control API is
		// registered beside it.
		destSettingsH := handler.NewAdminDestSettingsHandler(d.Repos.Settings)
		adminGroup.GET("/dest/settings", destSettingsH.Get)
		adminGroup.PUT("/dest/settings", destSettingsH.Put)
		registerDestRoutes(adminGroup, handler.NewAdminDestHandler(d.Dest))
		// The terms and privacy documents: publish a new version, read the
		// versions, count whom a material change would ask again. adminGroup:
		// the published text and the consent version are the owner's. The
		// published content is public by design, so these audit rows are NOT
		// admin-only (adminOnlyAuditTargets). affected-users is registered
		// beside /:kind; gin gives the static segment priority.
		legalH := handler.NewAdminLegalHandler(d.Legal, d.Repos.Settings)
		adminGroup.GET("/legal/affected-users", legalH.AffectedUsers)
		adminGroup.GET("/legal/:kind", legalH.Get)
		adminGroup.POST("/legal/:kind", legalH.Publish)
		adminGroup.GET("/diagnostics/metrics", diagH.Metrics)
		adminGroup.POST("/diagnostics/metrics/reset", diagH.ResetMetrics)

		auditH := handler.NewAdminAuditHandler(d.Repos.Audit, d.Geo)
		// Read so operators can review their own actions; only admin can
		// wipe history. The risk center's rows are admin-only like its
		// routes: an operator's read leaves them out (adminOnlyAuditTargets).
		staffGroup.GET("/audit", auditH.List)
		adminGroup.DELETE("/audit", auditH.Clear)

		// Authentication-event log (logins across every method) — staff-readable
		// for security review; region enriched via Geo at view time.
		authEventsH := handler.NewAdminAuthEventsHandler(d.Repos.AuthEvent, d.Geo)
		staffGroup.GET("/auth-events", authEventsH.List)

		dashboard := handler.NewAdminDashboardHandler(d.Repos.User, d.Repos.Node, d.Repos.Group, d.Repos.XUIPanel, d.Repos.Certificate)
		staffGroup.GET("/dashboard/summary", dashboard.Summary)

		// Unified notification center: a single derived-alert feed the top-bar
		// bell consumes. UpgradeFor reads version state already in memory (latest
		// 3X-UI tag + the cached tested range), so panel_upgrade makes zero new
		// GitHub calls; CheckXUI(latest)==Supported ensures we only nudge toward
		// upgrades PSP has actually verified.
		// One source instance serves both the bell and the detail endpoints. Two
		// would be two evaluations of the same history, and the day they disagree
		// is the day nobody trusts either.
		nodeHealthSource := &nodehealth.Source{
			Agents: d.Repos.NodeAgent, Metrics: d.Repos.NodeHostMetric,
		}
		alertSvc := alert.New(alert.Deps{
			Nodes:    d.Repos.Node,
			Panels:   d.Repos.XUIPanel,
			Certs:    d.Repos.Certificate,
			Events:   d.Repos.AuthEvent,
			Settings: d.Repos.Settings,
			// Nudge a panel to upgrade ONLY when it's below PSP's tested ceiling
			// (max_tested_xui), and only TOWARD that ceiling — never chasing a newer
			// upstream release PSP hasn't verified. A panel at/above the ceiling
			// gets no upgrade nudge (above is handled by the "Untested" badge).
			UpgradeFor: func(current string) (string, bool) {
				return version.XUIUpgradeTarget(current)
			},
			// Self-update nudge: a newer STABLE PSP release than this build.
			PSPUpgrade: func() (string, string, bool) {
				return version.Version, version.LatestPSP(), version.IsPSPUpdateAvailable()
			},
			// Host resource health. The source reads stored telemetry and replays
			// it through the evaluator, so the bell and the node detail page can
			// never disagree about whether a condition is active.
			NodeResource: nodeHealthSource,
			// The risk center's one admin-only entry: the accounts open and
			// flagged or held by the detector, the queue's own count.
			// Nil-tolerant, which is why TestBuildWiresTheRiskQueueBell
			// drives the assembled router.
			RiskQueue: d.RiskQueue,
		})
		staffGroup.GET("/alerts", handler.NewAdminAlertsHandler(alertSvc).List)

		trafficH := handler.NewAdminTrafficHandler(d.Repos.User, d.Repos.Node, d.Repos.XUIPanel, d.Traffic, d.Repos.Settings, d.Repos.Transit)
		staffGroup.GET("/traffic/top", trafficH.Top)
		staffGroup.POST("/traffic/poll", trafficH.Poll)
		staffGroup.GET("/traffic/history", trafficH.History)
		staffGroup.GET("/traffic/user/:id", trafficH.UserReport)
		staffGroup.GET("/traffic/user/:id/history", trafficH.UserHistory)
		staffGroup.GET("/traffic/user/:id/nodes", trafficH.UserNodeUsage)
		staffGroup.GET("/traffic/user/:id/servers", trafficH.UserServerUsage)
		staffGroup.PUT("/traffic/user/:id", trafficH.SetUserUsage)
		staffGroup.GET("/traffic/nodes/top", trafficH.NodesTop)
		staffGroup.GET("/traffic/nodes/history", trafficH.NodesHistory)
		staffGroup.GET("/traffic/servers/top", trafficH.ServersTop)
		staffGroup.GET("/traffic/servers/history", trafficH.ServersHistory)
		staffGroup.GET("/traffic/breakdown", trafficH.Breakdown)

		var invalidateRender func()
		if d.Render != nil {
			invalidateRender = d.Render.InvalidateAll
		}
		servers := handler.NewAdminServersHandler(d.Repos.XUIPanel, d.Pool, d.Repos.Node, d.Repos.Audit, d.Async, invalidateRender)
		if counter, ok := d.Repos.PSPClient.(handler.ClientIdentityCounter); ok {
			servers.WithClientIdentityCounts(counter)
		}
		if d.Node != nil {
			servers.WithRealityFingerprintNormalizer(d.Node)
		}
		servers.WithNativeAgentProvisioning(d.Repos.NativeAgentProvisioning).
			WithNodeMetrics(d.Repos.NodeHostMetric).
			WithNodeAgents(d.Repos.NodeAgent).
			WithSyncTasks(d.Repos.SyncTask).
			WithNodeSettings(d.Repos.Settings).
			WithNativeAgentUpgrade(d.NodeAgentUpgrade).
			WithNodeDiagnostics(d.NodeDiagnostics).
			WithNodeReleaseCatalog(d.NodeReleases).
			WithNodeInstallTemplate(d.NodeInstallTemplate).
			WithCoreCatalog(d.CoreCatalog).
			WithServerMigrationPreviewer(d.ServerMigration).
			WithFronts(d.Repos.TransitFronts, frontsForServers)
		if d.Repos.TransitLinks != nil {
			servers.WithEngineLinkGuard(transit.New(d.Repos.Node, d.Repos.Transit).WithLinks(d.Repos.TransitLinks, d.Repos.NodeAgent))
		}
		bootstrapPublic = handler.NewNodeBootstrapHandler(servers, d.Repos.ServerMigration, d.OperationGate)
		// 3X-UI panel credentials live here — never operator.
		adminGroup.GET("/servers", servers.List)
		adminGroup.GET("/servers/node-releases", servers.ListNodeReleases)
		adminGroup.GET("/servers/sui-release", servers.GetSUIRelease)
		adminGroup.GET("/servers/compat-status", servers.CompatStatus)
		adminGroup.POST("/servers", servers.Create)
		adminGroup.GET("/servers/:id/retired-route-cleanup", servers.PreviewRetiredRoutes)
		adminGroup.POST("/servers/:id/retired-route-cleanup", servers.CleanRetiredRoutes)
		adminGroup.PUT("/servers/:id", servers.Update)
		adminGroup.PUT("/servers/:id/line-factors", nodes.SetServerLineFactors)
		adminGroup.DELETE("/servers/:id", servers.Delete)
		adminGroup.GET("/servers/:id/delete-impact", servers.DeleteImpact)
		adminGroup.POST("/servers/:id/rotate-node-credential", servers.RotateNativeCredential)
		adminGroup.GET("/servers/:id/node-installation", servers.NodeInstallation)
		adminGroup.POST("/servers/:id/node-install-command", bootstrapPublic.MintInstall)
		adminGroup.POST("/servers/:id/node-migration-command", bootstrapPublic.MintMigration)
		// Node host resource telemetry. Admin-only like every other server-detail
		// endpoint: it names the host's kernel, its interface names and its
		// distribution, which is operational detail a subscriber has no business
		// reading.
		// Registered only when the service exists. A build without host telemetry
		// leaves the routes absent rather than answering 200 with an empty series,
		// so "this build cannot tell you" stays distinguishable from "nothing is
		// wrong" — the same rule the optional Geo and SharedClients deps follow.
		if d.NodeMetrics != nil {
			nodeMetrics, metricsErr := handler.NewAdminNodeMetricsHandler(
				d.Repos.XUIPanel, d.Repos.NodeAgent, d.NodeMetrics, nodeHealthSource)
			if metricsErr != nil {
				log.Error("node metrics routes are unavailable", "err", metricsErr)
			} else {
				adminGroup.GET("/servers/:id/node-metrics/current", nodeMetrics.Current)
				adminGroup.GET("/servers/:id/node-metrics/history", nodeMetrics.History)
				adminGroup.GET("/servers/:id/node-metrics/interfaces", nodeMetrics.Interfaces)
				adminGroup.POST("/servers/:id/node-metrics/refresh", nodeMetrics.Refresh)
				adminGroup.GET("/servers/:id/node-health", nodeMetrics.Health)
			}
		}
		adminGroup.GET("/servers/:id/node-migration-preview", servers.NodeMigrationPreview)
		// A missing API method otherwise reaches the SPA fallback (possibly
		// HTTP 200). Explicitly refuse an attempted online conversion.
		adminGroup.POST("/servers/:id/node-migration-preview", func(c *gin.Context) {
			c.Header("Allow", "GET")
			c.JSON(stdhttp.StatusMethodNotAllowed, gin.H{"error": "migration preview is read-only; generate a node migration command"})
		})
		adminGroup.POST("/servers/:id/node-credential", servers.StoreNodeCredential)
		adminGroup.POST("/servers/:id/node-install-script", servers.NodeInstallScript)
		adminGroup.POST("/servers/:id/node-installation-files", servers.NodeInstallationFiles)
		adminGroup.GET("/servers/:id/node-agent-status", servers.NodeAgentStatus)
		adminGroup.POST("/servers/:id/upgrade-node-agent", servers.UpgradeNativeAgent)
		adminGroup.GET("/servers/:id/node-agent-upgrades/:task_id", servers.GetNativeAgentUpgrade)
		// Admin only, and the RESULT is admin only too: section 13.5 returns a
		// diagnostic to administrators alone.
		adminGroup.POST("/servers/:id/node-diagnostics", servers.RequestNodeDiagnostics)
		adminGroup.GET("/servers/:id/node-diagnostics/:task_id", servers.GetNodeDiagnostics)
		adminGroup.POST("/servers/probe", servers.Test)
		adminGroup.GET("/servers/:id/upgrade-options", servers.UpgradeOptions)
		adminGroup.GET("/servers/:id/upgrade-preview", servers.UpgradePreview)
		adminGroup.POST("/servers/:id/upgrade-panel", servers.UpgradePanel)
		adminGroup.POST("/servers/:id/upgrade-xray", servers.UpgradeXray)
		adminGroup.GET("/servers/:id/xray-versions", servers.ListXrayVersions)
		adminGroup.GET("/servers/:id/core-releases", servers.ListCoreReleases)
		adminGroup.POST("/servers/:id/select-core", servers.SelectCore)

		// Node self-enrollment: the admin mints a one-time command here, the
		// node runs it and calls the public routes near the end of this file.
		adminGroup.POST("/servers/enroll-token", enrollPublic.Mint)
		adminGroup.GET("/servers/:id/web-cert", servers.WebCert)

		panelPathSSO := handler.NewPanelPathSSOMigrator(d.Repos.SAMLConfig, d.Repos.OIDCConfig, d.SAML, d.OIDC)
		settings := handler.NewAdminSettingsHandler(d.Repos.Settings, d.JWTParams, paths, panelPathSSO)
		adminGroup.GET("/settings/ui", settings.Get)
		adminGroup.PUT("/settings/ui", settings.Put)

		// Offline geo database status + manual update (touches the update token
		// + fetches an external DB — admin only).
		geoip := handler.NewAdminGeoIPHandler(d.Geo)
		adminGroup.GET("/settings/geoip/status", geoip.Status)
		adminGroup.POST("/settings/geoip/update", geoip.Update)

		mail := handler.NewAdminMailHandler(d.Mail)
		adminGroup.GET("/settings/mail", mail.Get)
		adminGroup.PUT("/settings/mail", mail.PutSettings)
		adminGroup.PUT("/settings/mail/templates/:kind", mail.PutTemplate)
		adminGroup.POST("/settings/mail/templates/:kind/preview", mail.PreviewTemplate)
		adminGroup.POST("/settings/mail/templates/:kind/reset", mail.ResetTemplate)
		adminGroup.POST("/settings/mail/test", mail.Test)
		adminGroup.POST("/settings/mail/announcement", mail.Announcement)

		samlAdmin := handler.NewAdminSAMLHandler(d.Repos.SAMLConfig, d.SAML, d.Repos.Settings, d.Repos.Group)
		adminGroup.GET("/settings/saml", samlAdmin.Get)
		adminGroup.PUT("/settings/saml", samlAdmin.Put)
		adminGroup.POST("/settings/saml/fetch", samlAdmin.FetchMetadata)
		// Read-only self-check: what would a sign-in need, and what is missing.
		// Admin-only, and deliberately not a public endpoint — it is a diagnostic,
		// not an authentication surface.
		adminGroup.GET("/settings/saml/preflight", samlAdmin.Preflight)

		oidcAdmin := handler.NewAdminOIDCHandler(d.Repos.OIDCConfig, d.OIDC, d.Repos.Group)
		adminGroup.GET("/settings/oidc", oidcAdmin.Get)
		adminGroup.PUT("/settings/oidc", oidcAdmin.Put)

		recon := handler.NewAdminReconcileHandler(d.Reconcile)
		// Reconcile rewrites 3X-UI side state — admin only.
		adminGroup.POST("/reconcile/run", recon.Run)

		tasks := handler.NewAdminSyncTasksHandler(d.Repos.SyncTask)
		staffGroup.GET("/sync-tasks", tasks.List)
		staffGroup.POST("/sync-tasks/:id/retry", tasks.Retry)
		staffGroup.POST("/sync-tasks/:id/cancel", tasks.Cancel)
		adminGroup.POST("/sync-tasks/purge", tasks.PurgeFinished)

		nodeIssues := handler.NewAdminNodeIssuesHandler(d.Repos.NodeAgentIssue)
		staffGroup.GET("/node-issues", nodeIssues.List)
		staffGroup.POST("/node-issues/:id/acknowledge", nodeIssues.Acknowledge)

		subLogs := handler.NewAdminSubLogHandler(d.Repos.SubLog, d.Repos.Settings, d.Geo)
		staffGroup.GET("/sub-logs", subLogs.List)
		adminGroup.DELETE("/sub-logs", subLogs.Clear)
		adminGroup.POST("/sub-logs/purge", subLogs.Purge)

		emailLogs := handler.NewAdminEmailLogHandler(d.Repos.Mail, d.Repos.Settings)
		staffGroup.GET("/email-logs", emailLogs.List)
		adminGroup.DELETE("/email-logs", emailLogs.Clear)
		adminGroup.POST("/email-logs/purge", emailLogs.Purge)
	}

	// Node enrollment, unauthenticated by design.
	//
	// GET /enroll/:token serves the installer. It is NOT gated on the token
	// being live: the script does nothing without a valid token (the callback
	// enforces that), and checking here would make this route an oracle
	// answering "is this token still good" to anyone who asks.
	//
	// POST /api/enroll/:token is the callback. The one-time token IS the
	// authentication, and it is consumed on presentation.
	enrollScript := credentialBearingRoutes[enrollScriptRoute]
	g.Handle(enrollScript.method, enrollScript.pattern, enrollPublic.Script)
	enrollCallback := credentialBearingRoutes[enrollCallbackRoute]
	g.Handle(enrollCallback.method, enrollCallback.pattern, enrollPublic.Callback)
	if bootstrapPublic != nil {
		bootstrapDownload := credentialBearingRoutes[bootstrapDownloadRoute]
		g.Handle(bootstrapDownload.method, bootstrapDownload.pattern, bootstrapPublic.Download)
		g.POST("/api/node-bootstrap/complete", bootstrapPublic.Complete)
	}

	// Static SPA bundle (embedded). Must be registered last so /api and
	// subscription path keep precedence.
	// NoRoute handles both dynamic subscription paths and SPA fallback.
	g.NoRoute(func(c *gin.Context) {
		// Check if this is a subscription request (cached, no DB query).
		if paths.IsSubscription(c.Request.URL.Path) {
			subLimiter.Handler()(c)
			if !c.IsAborted() {
				subHandler.Get(c)
			}
			return
		}
		// Otherwise serve SPA.
		handler.StaticSPA(c)
	})

	return panelDispatch(paths, g)
}

// ruleSetBodyLimit caps PUT /api/admin/rules/:slug and the two draft-compile
// POSTs (inspect-proxy-groups, preview-proxy-groups) at 8 MiB.
//
// Trade-off: the audit middleware reads the body at engine level, before auth,
// so anyone can make this prefix buffer up to 8 MiB per request. It is
// bandwidth-bound (the sender must upload every byte), the same per-byte cost
// as with the old 1 MiB cap.
const ruleSetBodyLimit = 8 << 20

// trustedProxies resolves the SetTrustedProxies argument from the
// http.trusted_proxies config value (or PSP_TRUSTED_PROXIES env
// override, applied earlier during config load). The fail-secure
// default — empty / unset — trusts ONLY the loopback range. This
// matters because Gin honors CF-Connecting-IP / X-Real-IP /
// X-Forwarded-For from any trusted proxy when computing
// `c.ClientIP()`, and several middlewares key on that IP (per-IP
// sub-rate-limit, per-IP login-rate-limit, audit log IP column). A
// wide-open trust list lets a direct attacker spoof any header to
// bypass those limits.
//
// Admin tokens for this knob:
//
//	(unset)           → loopback only (127.0.0.1/32, ::1/128). Safe
//	                    default for direct listen; behind a proxy/CDN
//	                    every client looks like the proxy's IP — fix
//	                    by setting the value below.
//	"all" / "*"       → trust every source (the pre-v3.6.1-beta.2
//	                    default). Use only when the listen port is
//	                    NOT publicly reachable (Docker network, UNIX
//	                    socket, etc.) — direct connections cannot
//	                    spoof in that topology. Boot logs WARN when
//	                    this mode is active.
//	"none"            → disable the trust list entirely. Gin's
//	                    ClientIP returns the raw TCP peer; proxy
//	                    headers are ignored regardless of source.
//	"<cidr>[,<cidr>]" → trust only the listed networks. The
//	                    recommended production form: name your
//	                    Cloudflare/Caddy/Nginx IP ranges explicitly.
func trustedProxies(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		// Loopback-only: safe default when admin hasn't configured
		// anything. Catches the "exposed to internet without a proxy
		// in front" footgun the old default left wide-open.
		return []string{"127.0.0.1/32", "::1/128"}
	}
	if strings.EqualFold(raw, "all") || raw == "*" {
		return []string{"0.0.0.0/0", "::/0"}
	}
	if strings.EqualFold(raw, "none") {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// settingsIntCache caches one int-valued setting with a short TTL so a
// hot-reloadable rate limit (read on every request via PerIPLimiter.SetLimitFunc)
// doesn't query the DB each time. Mirrors subPathCache's refresh cadence. On a
// load failure or a non-positive value it returns fallback, so a settings outage
// never opens the rate-limit gate to unlimited requests.
type settingsIntCache struct {
	mu          sync.RWMutex
	val         int
	nextRefresh time.Time
	repo        ports.SettingsRepo
	pick        func(ports.UISettings) int
	fallback    int
}

func newSettingsIntCache(repo ports.SettingsRepo, fallback int, pick func(ports.UISettings) int) *settingsIntCache {
	c := &settingsIntCache{repo: repo, fallback: fallback, pick: pick}
	c.refresh()
	return c
}

func (c *settingsIntCache) refresh() {
	v := c.fallback
	if s, err := c.repo.Load(context.Background(), ports.UISettings{}); err == nil {
		if got := c.pick(s); got > 0 {
			v = got
		}
	}
	c.mu.Lock()
	c.val = v
	c.nextRefresh = time.Now().Add(5 * time.Second)
	c.mu.Unlock()
}

func (c *settingsIntCache) get() int {
	c.mu.RLock()
	v := c.val
	stale := time.Now().After(c.nextRefresh)
	c.mu.RUnlock()
	if stale {
		c.refresh()
		c.mu.RLock()
		v = c.val
		c.mu.RUnlock()
	}
	return v
}

// registerDestRoutes mounts the access-control API on the admin-only group.
// EVERY route is adminGroup (TestDestRoutesAreAdminOnly drives each through the
// assembled router): access control decides what proxy users may reach, and its
// writes carry list text and exemption reasons that only administrators read
// back (adminOnlyAuditTargets).
//
// Two routes are not audited: the previews, registered through previewPOST.
// The test route is a POST like any other and IS audited.
func registerDestRoutes(g *gin.RouterGroup, h *handler.AdminDestHandler) {
	// Lists. /lists/preview is registered before /lists/:id; gin gives a static
	// segment priority over a parameter either way.
	g.GET("/dest/lists", h.ListLists)
	previewPOST(g, "/dest/lists/preview", h.PreviewList)
	g.POST("/dest/lists", h.CreateList)
	g.GET("/dest/lists/:id", h.GetList)
	g.PUT("/dest/lists/:id", h.UpdateList)
	g.DELETE("/dest/lists/:id", h.DeleteList)
	g.POST("/dest/lists/:id/entries", h.ListEntries)
	g.POST("/dest/lists/:id/refresh", h.RefreshList)
	// Rule data (geosite).
	g.GET("/dest/geosite/status", h.GeositeStatus)
	g.GET("/dest/geosite/categories", h.GeositeCategories)
	g.POST("/dest/geosite/update", h.GeositeUpdate)
	g.POST("/dest/geosite/rollback", h.GeositeRollback)
	// The built-in rule groups.
	g.GET("/dest/catalog", h.Catalog)
	g.POST("/dest/catalog/:key/instantiate", h.InstantiateCatalog)
	// Policies.
	g.GET("/dest/policies", h.ListPolicies)
	previewPOST(g, "/dest/policies/preview", h.PreviewPolicy)
	g.PUT("/dest/policies/order", h.ReorderPolicies)
	g.POST("/dest/policies", h.CreatePolicy)
	g.PUT("/dest/policies/:id", h.UpdatePolicy)
	g.DELETE("/dest/policies/:id", h.DeletePolicy)
	// Exemptions, source rules, exceptions.
	g.GET("/dest/exemptions", h.ListExemptions)
	g.POST("/dest/exemptions", h.CreateExemption)
	g.GET("/dest/exemptions/:user_id", h.GetExemption)
	g.PUT("/dest/exemptions/:user_id", h.UpdateExemption)
	g.DELETE("/dest/exemptions/:user_id", h.DeleteExemption)
	g.GET("/dest/source-rules", h.ListSourceRules)
	g.GET("/dest/source-rules/:node_id", h.GetSourceRule)
	g.PUT("/dest/source-rules/:node_id", h.PutSourceRule)
	g.POST("/dest/exceptions", h.AddException)

	// The allowlist groups. The preview and the report only read.
	g.GET("/dest/groups", h.ListGroups)
	g.GET("/dest/groups/:group_id", h.GetGroup)
	g.PUT("/dest/groups/:group_id", h.PutGroup)
	g.GET("/dest/groups/:group_id/preview", h.PreviewGroup)
	g.GET("/dest/groups/:group_id/report", h.GroupReport)
	// Tools and one account.
	g.POST("/dest/test", h.Test)
	g.GET("/dest/users/:id", h.User)
	// A POST so the audit middleware records every read (see Usage).
	g.POST("/dest/users/:id/usage", h.Usage)
	g.GET("/dest/hits", h.Hits)
	// Status and control.
	g.GET("/dest/status", h.Status)
	g.POST("/dest/publish", h.Publish)
	g.PUT("/dest/pause", h.Pause)
	g.POST("/dest/agents/:agent_id/retry", h.RetryAgent)
}
