// Step 1.0 minimal types — only what the auth/login flow needs.
// Other DTOs are added per page when migrated. Mirrors backend handlers
// in internal/transport/http/handler/*.go.

/** Operator can manage day-to-day user records but is locked out of
 *  3X-UI panel credentials, system settings, mail SMTP, SAML/OIDC,
 *  rule sets, templates, audit clear. The intent: bring in an
 *  assistant without handing over break-glass keys. */
export type Role = 'admin' | 'operator' | 'user'
/** The subscription IP version preference (ADR 0045): which address of a node with IPv4 / IPv6 addresses its entry dials. */
export type SubAddressFamily = 'auto' | 'v4' | 'v6' | 'both'
export type ResetPeriod = 'never' | 'monthly' | 'quarterly' | 'yearly'
export type AccountStatus = 'active' | 'disabled' | 'pending_delete' | 'pending_approval' | 'pending_email_verify' | string
export type ServiceStatus = 'active' | 'account_disabled' | 'expired' | 'traffic_exceeded' | 'blocked_client' | 'manual_suspended' | 'emergency_active' | string

export interface UserAccess {
  account_state: AccountStatus
  service_state: ServiceStatus
  can_login: boolean
  can_use_portal: boolean
  can_subscribe: boolean
  proxy_enabled: boolean
  account_reason?: string
  service_reason?: string
  legacy_service_encoding?: boolean
}

export interface User {
  id: number
  upn: string
  display_name?: string
  email?: string
  /** SSO connection this account is bound to. "local" for password-only
   *  accounts; "saml:<name>" / "oidc:<name>" once linked. UI shows it as
   *  a badge and offers Unlink when not local. */
  sso_provider: string
  /** IdP-side stable identifier (SAML NameID / OIDC sub). Matches UPN
   *  for local rows. Read-only display. */
  sso_subject?: string
  role: Role
  group_id: number
  uuid: string
  sub_url: string
  /** Absolute expiry instant (RFC3339). Use for "is expired / days left" math. */
  expire_at?: string | null
  /** expire_at rendered as the YYYY-MM-DD calendar day in the *panel* timezone.
   *  Use this for the date picker and table so the shown day matches what was
   *  set, independent of the browser's timezone. Empty for permanent users. */
  expire_date?: string
  /** The RESOLVED entitlements: this user's overrides layered on their
   *  group's policy. 0 = unlimited. Connection-cap enforcement is per-panel —
   *  a panel lacking the capability simply leaves them unenforced. */
  traffic_limit_bytes: number
  ip_limit: number
  device_limit: number
  /** Whether each resolved value above came from the GROUP rather than from
   *  this user. The edit form must not present an inherited number as the
   *  user's own, or saving it would silently pin them to it. */
  inherits_traffic_limit?: boolean
  inherits_ip_limit?: boolean
  inherits_device_limit?: boolean
  /** Lifetime counters (never reset by period rolls). Read-only detail. */
  lifetime_up_bytes?: number
  lifetime_down_bytes?: number
  lifetime_total_bytes?: number
  traffic_reset_period: ResetPeriod
  remark?: string
  /** The user's own IP version preference: '' follows the group / global default, else auto|v4|v6|both (ADR 0045). */
  sub_address_family?: SubAddressFamily | ''
  enabled: boolean
  auto_disabled_reason?: string
  account_status?: AccountStatus
  service_status?: ServiceStatus
  service_disabled_reason?: string
  service_disable_detail?: string
  service_disabled_at?: string | null
  access?: UserAccess
  block_violation_count?: number
  emergency_used_count: number
  /** RFC3339 timestamp; emergency window is active iff > now. */
  emergency_until?: string | null
  /** Bytes consumed during the currently-active emergency window. Always 0 when no window is active. */
  emergency_used_bytes?: number
  /** Per-window traffic cap in bytes (0 = unlimited). Comes from system settings. */
  emergency_quota_bytes?: number
  created_at: string
  /** RFC3339 timestamp of the most recent moment the user was seen using
   *  the proxy: a panel-reported instant, or, on a panel that reports none
   *  (Passwall Node), the time of the traffic poll that found the user's
   *  counters advanced, which is an estimate. Absent / null = never seen.
   *  UI renders missing as "—" rather than a 1970 date. */
  last_online_at?: string | null
  /** Whether the account has TOTP 2FA enabled. Drives the admin table badge
   *  and the break-glass "reset 2FA" action's visibility. */
  totp_enabled?: boolean
  /** How many passkeys the account has enrolled. A passkey is a second factor, so
   *  the Account Security drawer shows recovery-code actions when totp_enabled OR
   *  passkey_count > 0. */
  passkey_count?: number
}

export interface CreateUserRequest {
  upn: string
  email?: string
  display_name?: string
  password?: string
  group_id: number
  expire_at?: string
  /** YYYY-MM-DD calendar date; interpreted as end-of-day in the panel
   *  timezone server-side. Preferred over expire_at for a picked date. */
  expire_date?: string
  traffic_limit_gb?: number
  traffic_reset_period?: ResetPeriod
  ip_limit?: number
  device_limit?: number
  remark?: string
}

export interface CreateUserResponse {
  user: User
  initial_password: string
  synced_inbounds: number
}

export interface Node {
  id: number
  panel_id: number
  panel_name: string
  inbound_id: number
  display_name: string
  server_address: string
  /** Literal public address per IP version (ADR 0045); '' = unset. What a subscriber who prefers a version dials. */
  address_v4?: string
  address_v6?: string
  flow?: string
  /** Compatibility alias for desired_protocol. */
  protocol?: string
  /** PSP's authoritative endpoint intent. */
  desired_protocol?: string
  desired_port?: number
  /** Most recently confirmed endpoint served by the panel/native agent. */
  observed_protocol?: string
  observed_port?: number
  /** Exact desired/observed endpoint equality (protocol compare is case-insensitive). */
  endpoint_in_sync: boolean
  region: string
  tags: string[]
  sort_order: number
  enabled: boolean
  /** "real" (3X-UI-backed, default for legacy rows) or "separator" (layout-only).
   *  Separator rows render as a DIRECT proxy in subscriptions and don't have
   *  server/inbound/health metadata. */
  kind?: 'real' | 'separator'
  /** Most recent health-probe outcome. Empty before the first tick has run. */
  // 'unreachable' and 'inconclusive' are the only two the data-plane probe
  // actually writes today; the other three have had no producer since v3.5.
  // Leaving 'unreachable' out of this union is how it ended up rendering as
  // the empty/never-probed state — a down node shown as no signal.
  health_state?: '' | 'ok' | 'unreachable' | 'inconclusive' | 'panel_unreachable' | 'inbound_missing' | 'inbound_disabled'
  /** RFC3339 timestamp of the last probe (regardless of outcome). */
  health_checked_at?: string | null
  /** Error string for the most recent failed probe; empty when healthy. */
  health_detail?: string
  /** Per-IP-family probe results (ADR 0045 section 5); display-only. Present only when address_v4 / address_v6 are set. */
  family_health?: FamilyHealthEntry[]
  /** Whether the local inbound-config snapshot (the render truth source since
   *  v3.5) matches 3X-UI. '' / undefined = never captured (render live-fetches
   *  this node); 'synced' = in sync; 'drift' = reconcile will push local config
   *  over the panel; 'pending' = last push/recapture failed, retried next cycle. */
  config_sync_state?: '' | 'synced' | 'drift' | 'pending'
  /** RFC3339 timestamp of the last successful config capture/align; null before
   *  the node was ever captured. */
  config_synced_at?: string | null
  /**
   * When this node FIRST stopped being converged. Absent — not zero — for a
   * converged node and for rows predating the column: a zero-length lag and an
   * unknown one render identically, and only one of them is reassuring.
   */
  config_pending_since?: string | null
  /** Managed-certificate binding. "" / undefined = unmanaged (manual /
   *  historical). 'psp_managed' means cert_id points to a PSP-managed cert
   *  that the renewal worker keeps deployed. Never carries any PEM. */
  cert_source?: '' | 'manual' | 'from_panel' | 'psp_managed'
  cert_id?: number
  /** Transit / 中转 lines: the same landing offered additionally through one or
   *  more relay fronts. Each enabled line renders an extra subscription entry
   *  that reuses the landing's protocol/credentials and only swaps the dialed
   *  server/port (+ optional CDN-fronting SNI/Host). */
  relays?: RelayLine[]
  /** Hide only the standalone direct entry, not derived routing entries. */
  hide_direct?: boolean
  /** Read-only derived value: true whenever an enabled relay exists. */
  show_relay_status?: boolean
  /** Passwall Node server this node's traffic leaves from, through a tunnel.
   *  0 / absent leaves from the node's own server. */
  egress_panel_id?: number
  /** Response-only: the tunnel runs on both servers, so the node is published. */
  egress_ready?: boolean
  /** Response-only: measured quality of the tunnel's link. Absent when not probed. */
  egress_probe?: ProbeQuality
  /** Response-only: the node is withheld from subscriptions for a down link. */
  egress_withheld?: boolean
  /** Traffic multiplier of the node's DIRECT line, in thousandths (1000 = one-for-one, 0 = free). Optional so fixtures may omit it. */
  traffic_factor_milli?: number
  /** Set on a tunnel line's hidden listener: the landing node and line it belongs to. */
  parent_node_id?: number
  parent_line_id?: string
  parent_node_name?: string
}

export type ProbeState = 'ok' | 'degraded' | 'down' | 'unknown'

/** Measured quality of a transit link (response-only). */
export interface ProbeQuality {
  state: ProbeState
  median_rtt_ms: number
  loss_percent: number
  withheld: boolean
  reported_at?: string
}

/** One transit front for a Node. See domain.RelayLine. */
export interface RelayLine {
	/** Stable identity assigned by the server; omitted for a new line. */
	id?: string
  /** Line label, appended to the node name unless only_line_name is enabled. */
  name: string
  /** Missing legacy values default to false. */
  only_line_name?: boolean
  /** Host the client dials instead of the landing's server_address. */
  address: string
  /** Relay listen port. 0 reuses the landing's inbound port. */
  port: number
  /** Optional TLS SNI override (CDN fronting). Empty keeps the landing's. */
  sni?: string
  /** Optional WS Host header override (CDN fronting). Empty keeps the landing's. */
  host?: string
  /** Whether this line renders. Disabled lines are kept but produce no entry. */
  enabled: boolean
  /** Line-only subscription labels (ADR 0040). Copied from the node when the
   *  line is created, independent afterwards. Omitted keeps the saved value. */
  region?: string
  tags?: string[]
  /** The line takes the node's region and tags at every save of the node (ADR 0046); the two above are then ignored
   *  in a request. Responses always carry it. */
  follow_node?: boolean
  /** Passwall Node server that runs this line's forwarding. 0 / absent is an
   *  external entry whose forwarding is configured outside PSP. */
  entry_panel_id?: number
  /** Response-only: the entry server confirmed this managed line's forward,
   *  so the line is published. */
  managed_ready?: boolean
  /** Response-only: measured quality of this managed line's link. */
  probe?: ProbeQuality
  /** Response-only: the line is withheld from subscriptions for a down link. */
  probe_withheld?: boolean
  /** This line's traffic multiplier in thousandths. Responses always carry it; send it back unchanged to keep it. A new line defaults to 1000. */
  traffic_factor_milli?: number
  /** Source addresses (CIDRs) the admin adds to this line's source set: where its traffic reaches the landing from (ADR 0044). Omitted keeps the saved list, [] clears it. Not for tunnel lines. */
  source_cidrs?: string[]
  /** Response-only: why the source guard keeps the line out of subscriptions. */
  source_withheld?: string
  /** 'tunnel': the entry ends the user's connection with its own listener. 'cdn': a CDN in front of the landing (no entry server). Absent is a direct forward. For a saved line the mode only changes through the mode endpoint; a CDN line's never changes. */
  mode?: LineMode
  /** A CDN line's CDN domain; address, port, SNI and Host default to it when left empty. */
  domain?: string
  /** A CDN line: clients use TLS to the CDN (independent of the landing's own TLS). Defaults from the port when omitted. */
  client_tls?: boolean
  /** Response-only: what is likely to keep a CDN line from working given its landing as saved. */
  cdn_issues?: CdnIssue[]
  /** Response-only: the line is published (a tunnel line: listener applied, link ready on both servers, not withheld). */
  running?: boolean
  /** Response-only: the hidden listener of a tunnel line; absent when its row is gone. */
  tunnel?: TunnelListener
}

export type LineMode = 'tunnel' | 'cdn'

/** A warning about a CDN line (response-only). It never blocks saving. */
export interface CdnIssue {
  code: string
  /** True when it is likely to stop the line working, false for a note. */
  warn: boolean
  params?: Record<string, string>
}

/** The hidden listener a tunnel line runs on its entry server (response-only). */
export interface TunnelListener {
  node_id: number
  name: string
  enabled: boolean
  port: number
  protocol: string
  flow: string
  listen?: string
  /** 'reality', 'tls', 'none' ... */
  security?: string
  server_names?: string[]
  target?: string
  short_ids?: string[]
  public_key?: string
  /** Admin only; may be absent. */
  private_key?: string
  fingerprint?: string
  config_sync_state: string
  applied: boolean
  egress_panel_id: number
  egress_ready: boolean
  egress_withheld?: boolean
  egress_probe?: ProbeQuality
  /** Routes by destination set on the listener. */
  routes: number
  routes_withheld?: string
}

export type SyncTaskStatus = 'pending' | 'running' | 'succeeded' | 'canceled' | 'retired'
export type SyncTaskType =
  | 'user_delete'
  | 'user_resync'
  | 'user_push_config'
  | 'node_create'
  | 'node_delete'
  | 'node_set_enabled'
  | 'node_update'

// Backend serializes both PascalCase (Go field names) and snake_case in some
// older paths; accept either. Helper getters below normalize.
export interface SyncTask {
  ID?: number
  id?: number
  Type?: SyncTaskType
  type?: SyncTaskType
  Status?: SyncTaskStatus
  status?: SyncTaskStatus
  TargetType?: string
  target_type?: string
  TargetID?: number
  target_id?: number
  Summary?: string
  summary?: string
  Payload?: string
  payload?: string
  LastError?: string
  last_error?: string
  Attempts?: number
  attempts?: number
  NextRunAt?: string
  next_run_at?: string
  CreatedAt?: string
  created_at?: string
  UpdatedAt?: string
  updated_at?: string
  FinishedAt?: string | null
  finished_at?: string | null
}

export interface NodeAgentIssue {
	id: number
	agent_id: string
	/** Optional server display metadata; durable issue identity stays agent_id. */
	server_id?: number
	server_name?: string
	code: string
	key?: string
	detail?: string
	first_seen_at: string
	last_seen_at: string
	acknowledged_at?: string | null
	created_at: string
	updated_at: string
}

export interface UnmanagedInbound {
  PanelID: number
  PanelName: string
  InboundID: number
  Protocol: string
  Port: number
  Remark: string
  Enable: boolean
  ClientCount: number
}

export interface ListResponse<T> {
  items: T[]
  total: number
  // page + page_size land in every paged response from v3.6.1; legacy
  // callers that don't pass page params still get back these fields
  // (defaulting to page=1, the backend-clamped page_size). Optional
  // because not every caller cares to thread them through.
  page?: number
  page_size?: number
}

export interface TagFilter {
  all: boolean
  tags: string[]
  // Conjunction over tags. "" / "all" → AND, "any" → OR. Optional in the
  // wire shape: empty / missing serializes as omitted on legacy rows.
  mode?: 'all' | 'any'
}

export interface Layout {
  separators: { position: number; name: string }[]
  sort: { node_id: number; weight: number }[]
  default_sort_strategy: string
}

export interface Group {
  id: number
  slug: string
  name: string
  tag_filter: TagFilter
  layout: Layout
  remark?: string
  /** Force every local-password member of this group to enroll a second factor. */
  require_2fa?: boolean
  /**
   * The entitlement policy every member inherits unless they override it.
   * null means the group states nothing (resolves to unlimited) — distinct
   * from 0, which states "uncapped" explicitly.
   */
  traffic_limit_gb?: number | null
  ip_limit?: number | null
  device_limit?: number | null
  /** The group's allowlist state (read-only here; staff may read it, never the lists). Absent from an older server. */
  dest_state?: 'off' | 'report' | 'on'
  members: number
}

export interface AuthLoginResponse {
  access_token: string
  refresh_token: string
  user: {
    id: number
    upn: string
    display_name?: string
    role: Role
  }
}

// TwoFAMethod identifies an alternative verification method offered at the login
// 2FA challenge. The server returns the allowed set; the UI renders the "use
// another method" picker from it.
export type TwoFAMethod = 'totp' | 'recovery' | 'passkey' | 'email'

export interface TwoFAChallenge {
  status: '2fa_required'
  pending_token: string
  // The verification methods the server will accept for THIS challenge (always
  // includes totp + recovery; passkey/email are admin opt-in and context-gated).
  methods?: TwoFAMethod[]
}

// AuthLoginResult is what /auth/local/login returns: either a full session
// (AuthLoginResponse) or a 2FA challenge that must be completed via /auth/2fa/*.
export type AuthLoginResult = AuthLoginResponse | TwoFAChallenge

export function isTwoFAChallenge(r: AuthLoginResult): r is TwoFAChallenge {
  return (r as { status?: string }).status === '2fa_required'
}

export type LoginMode = 'sso_redirect' | 'sso_first' | 'dual' | 'local_only'

export interface AuthMethods {
  local: boolean
  sso: boolean
  saml: boolean
  oidc: boolean
  login_mode: LoginMode
  site_title: string
  app_title: string
  icon_url: string
  logo_url: string
  logo_url_dark: string
  footer_text: string
  // Step 1.0 expects these fields once the backend gains theme settings.
  // Until then, the panel returns undefined and the frontend falls back.
  theme_color?: string
  theme_default_mode?: 'light' | 'dark'
  // IANA timezone for system-level calculations (traffic resets, expire_at,
  // default for the admin traffic chart). Empty falls back to server local.
  timezone?: string
  // Login captcha (v3.7.0). captcha_required is the upfront requirement
  // (always mode); after_failures mode flips it on via a captcha_required flag
  // returned on a failed login. site_key is public.
  captcha_enabled?: boolean
  captcha_provider?: CaptchaProvider
  captcha_site_key?: string
  captcha_required?: boolean
  // Per-context captcha (v3.7.0): the register / forgot forms gate their widget
  // on these (always-on when the admin enables that context).
  captcha_register_required?: boolean
  captcha_forgot_required?: boolean
  // Self-service password recovery (v3.7.0). When enabled, the login page shows
  // a "Forgot password?" link; delivery decides whether the reset page expects
  // a token (from the email link) or an OTP code the user types.
  password_recovery_enabled?: boolean
  password_recovery_delivery?: 'link' | 'otp'
  // Self-service registration (v3.7.0). The email-domain allow-list is NOT
  // exposed (server-side only). require_email_verification drives whether the
  // register page shows a "check your email" step.
  registration_enabled?: boolean
  registration_require_email_verification?: boolean
  registration_delivery?: 'link' | 'otp'
  /** Privacy and terms: enabled only when a document can really be opened.
   *  consent_version is the one a signup echoes back as accepted_consent_version. */
  legal?: { enabled: boolean; consent_version: number }
  // Passkeys (v3.7.0). passkey_passwordless gates the login page's "Sign in with
  // a passkey" button (usernameless login); passkey_enabled alone only allows
  // enrollment as a second factor from the profile page.
  passkey_enabled?: boolean
  passkey_passwordless?: boolean
  /** Per-account email-code resend cooldown (seconds); drives the login page's
   *  resend countdown so it matches the server-side throttle. */
  twofa_email_resend_cooldown_sec?: number
}

// PasskeyCredential is the sanitized view of a registered passkey shown in the
// profile management dialog — never the raw credential record or public key.
export interface PasskeyCredential {
  id: number
  name: string
  created_at: string
  last_used_at?: string | null
}

export type CaptchaProvider = 'image' | 'turnstile' | 'recaptcha' | 'hcaptcha'

// CaptchaChallenge is the image-provider challenge issued by GET /auth/captcha.
export interface CaptchaChallenge {
  enabled: boolean
  captcha_id?: string
  image?: string // data:image/...;base64 URL
}

// LoginCaptcha is the captcha response carried on a login attempt. Image
// provider fills id+answer; token providers fill token.
export interface LoginCaptcha {
  captcha_id?: string
  captcha_answer?: string
  captcha_token?: string
}

/** One address family's probe result. `not_probed`: the panel host has no IPv6 egress, so the address was skipped (not a failure). */
export interface FamilyHealthEntry {
  family: 'v4' | 'v6'
  address: string
  port: number
  state: '' | 'unknown' | 'ok' | 'unreachable' | 'inconclusive' | 'not_probed'
  detail?: string
  checked_at?: string | null
}
