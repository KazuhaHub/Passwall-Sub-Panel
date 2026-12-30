import type { DestHitsParams } from '@/api/accessControl'
import type { AuditFilter } from '@/api/audit'
import type { AuthEventFilter } from '@/api/authEvents'
import type { EmailLogFilter } from '@/api/emailLogs'
import type { GroupListParams } from '@/api/groups'
import type { NodeIssueListParams } from '@/api/nodeIssues'
import type { NodeListParams } from '@/api/nodes'
import type { ConnectionHistoryParams, FlagRecordParams, LiveParams, QueueParams } from '@/api/riskCenter'
import type { RuleSetListParams } from '@/api/rules'
import type { ServerListParams } from '@/api/servers'
import type { SubLogFilter } from '@/api/subLogs'
import type { SyncTaskListParams } from '@/api/syncTasks'
import type { TemplateListParams } from '@/api/templates'
import type { TrafficHistoryParams } from '@/api/traffic'
import type { UserListParams } from '@/api/users'
import type { QueryScope } from './session'

/**
 * Query key factory. Every private key starts with the session scope, so
 * invalidating one session's data can never reach another's — and a cached
 * body produced for an admin is unreachable once the session becomes an
 * operator (the same URL is redacted differently per caller).
 *
 * Only resources that have actually been migrated get an entry here; adding a
 * key for a view that still fetches by hand would create a second, unread
 * copy of the same data.
 *
 * The params object in a list key must carry every argument that can change the
 * response (page, page_size, keyword, sort, filters). Anything the fetcher
 * closes over but the key omits is a stale-data bug waiting to happen.
 */
const privateRoot = (s: QueryScope) => ['private', s] as const

export const alertKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'alerts'] as const,
}

export const userKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'users'] as const,
  lists: (s: QueryScope) => [...userKeys.all(s), 'list'] as const,
  list: (s: QueryScope, params: UserListParams) => [...userKeys.lists(s), params] as const,
  /** One account, by id (the user picker's name for a picked account).
   *  Under `all`, so a write that invalidates the users invalidates this
   *  too. */
  detail: (s: QueryScope, userId: number) => [...userKeys.all(s), 'detail', userId] as const,
}

export const trafficKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'traffic'] as const,
  top: (s: QueryScope, limit: number) => [...trafficKeys.all(s), 'top', limit] as const,
  /** A panel-wide traffic trend window. Range + timezone are part of the key. */
  history: (s: QueryScope, params: TrafficHistoryParams) => [...trafficKeys.all(s), 'history', params] as const,
  /** The node leaderboard with tunnel lines folded under their landing: a different list, so a different entry. */
  topNodesGrouped: (s: QueryScope, limit: number) => [...trafficKeys.all(s), 'top-nodes-grouped', limit] as const,
  /** Every server's traffic figures. */
  topServers: (s: QueryScope) => [...trafficKeys.all(s), 'top-servers'] as const,
  /** The node trend split by node or by server. Range + timezone + how many series are part of the key. */
  breakdown: (s: QueryScope, by: 'node' | 'server', limit: number, params: TrafficHistoryParams) => [...trafficKeys.all(s), 'breakdown', by, limit, params] as const,
  /** Every server's last days, one series each: the sparklines of the servers list. Keyed by the days and the zone. */
  serverSparks: (s: QueryScope, params: TrafficHistoryParams) => [...trafficKeys.all(s), 'server-sparks', params] as const,
  /** One user's per-node usage breakdown (Traffic page, Trend tab). */
  userNodes: (s: QueryScope, userId: number) => [...trafficKeys.all(s), 'user', userId, 'nodes'] as const,
  /** One user's per-server usage breakdown. */
  userServers: (s: QueryScope, userId: number) => [...trafficKeys.all(s), 'user', userId, 'servers'] as const,
  /** One user's lifetime / period / today totals. */
  userUsage: (s: QueryScope, userId: number) => [...trafficKeys.all(s), 'user', userId, 'usage'] as const,
}

export const dashboardKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'dashboard'] as const,
  summary: (s: QueryScope) => [...dashboardKeys.all(s), 'summary'] as const,
}

export const nodeKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'nodes'] as const,
  lists: (s: QueryScope) => [...nodeKeys.all(s), 'list'] as const,
  list: (s: QueryScope, params: NodeListParams) => [...nodeKeys.lists(s), params] as const,
  /** The interleaved separator rows shown among the nodes. */
  separators: (s: QueryScope) => [...nodeKeys.all(s), 'separators'] as const,
  /** The global subscription order: every line and separator, with its publication state. */
  order: (s: QueryScope) => [...nodeKeys.all(s), 'order'] as const,
  /** Every node, all pages read and joined to the order by node id. */
  allNodes: (s: QueryScope) => [...nodeKeys.lists(s), 'all'] as const,
  /** Inbounds on a panel that PSP does not manage, for one panel. */
  unmanaged: (s: QueryScope, panelId: number) => [...nodeKeys.all(s), 'unmanaged', panelId] as const,
}

/** Link probe measurements, per entry server. */
export const probeKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'transit-probes'] as const,
  panel: (s: QueryScope, panelId: number) => [...probeKeys.all(s), panelId] as const,
}

/** Routing by destination: one node's ordered routes. */
export const routeKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'node-routes'] as const,
  list: (s: QueryScope, nodeId: number) => [...routeKeys.all(s), 'list', nodeId] as const,
}

/** SNI-shared ports (fronts) and the port-usage view, per server. */
export const frontKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'fronts'] as const,
  list: (s: QueryScope, panelId: number) => [...frontKeys.all(s), 'list', panelId] as const,
  options: (s: QueryScope, panelId: number) => [...frontKeys.all(s), 'options', panelId] as const,
  ports: (s: QueryScope, panelId: number) => [...frontKeys.all(s), 'ports', panelId] as const,
}

/** Certificate issuance/renewal activity (the Logs page's Certificates tab). */
export const certKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'certs'] as const,
  events: (s: QueryScope, page: number, pageSize: number) =>
    [...certKeys.all(s), 'events', page, pageSize] as const,
  /** The Certificates page's three readers. */
  list: (s: QueryScope) => [...certKeys.all(s), 'list'] as const,
  creds: (s: QueryScope) => [...certKeys.all(s), 'creds'] as const,
  accounts: (s: QueryScope) => [...certKeys.all(s), 'accounts'] as const,
}

/** User groups. A dictionary read: written rarely, read by several views. */
export const groupKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'groups'] as const,
  lists: (s: QueryScope) => [...groupKeys.all(s), 'list'] as const,
  list: (s: QueryScope, params: GroupListParams) => [...groupKeys.lists(s), params] as const,
  /** Every group, every page (listAllGroups): for a picker, not a table. */
  catalogue: (s: QueryScope) => [...groupKeys.all(s), 'catalogue'] as const,
  /** Every group's access rule (listGroupAccess). */
  access: (s: QueryScope) => [...groupKeys.all(s), 'access'] as const,
  /** One group, by id (the group's own page). */
  detail: (s: QueryScope, id: number) => [...groupKeys.all(s), 'detail', id] as const,
}

/**
 * The global UI settings blob. One key: every admin settings page edits a slice
 * of the same record, so they must all read the same entry — a per-page key
 * would let two pages hold divergent copies of one record.
 */
export const settingsKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'settings'] as const,
  ui: (s: QueryScope) => [...settingsKeys.all(s), 'ui'] as const,
  mail: (s: QueryScope) => [...settingsKeys.all(s), 'mail'] as const,
  saml: (s: QueryScope) => [...settingsKeys.all(s), 'saml'] as const,
  oidc: (s: QueryScope) => [...settingsKeys.all(s), 'oidc'] as const,
  /** The offline location databases and which one is active. Read by the
   *  risk center's database notices (the queue, the drawer's location row);
   *  the settings page keeps its own copy in local state because it polls it
   *  tightly while an update downloads. */
  geoIPStatus: (s: QueryScope) => [...settingsKeys.all(s), 'geoip-status'] as const,
}

/** YAML-backed rule sets (`<ConfigDir>/rulesets/`). */
export const ruleKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'rules'] as const,
  lists: (s: QueryScope) => [...ruleKeys.all(s), 'list'] as const,
  list: (s: QueryScope, params: RuleSetListParams) => [...ruleKeys.lists(s), params] as const,
  /** One whole rule set (its text included), by slug: what the editor opens. */
  detail: (s: QueryScope, slug: string) => [...ruleKeys.all(s), 'detail', slug] as const,
  /** Which release of the official rules is installed and which is the latest. */
  official: (s: QueryScope) => [...ruleKeys.all(s), 'official'] as const,
}

/** YAML-backed subscription templates (`<ConfigDir>/templates/`). */
export const templateKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'templates'] as const,
  lists: (s: QueryScope) => [...templateKeys.all(s), 'list'] as const,
  list: (s: QueryScope, params: TemplateListParams) => [...templateKeys.lists(s), params] as const,
}

/** Uploaded runtime language packs (`<ConfigDir>/locales/`). */
export const localeKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'locales'] as const,
  list: (s: QueryScope) => [...localeKeys.all(s), 'list'] as const,
}

/** Observable sync tasks for one user (or the caller's own). */
export const syncStatusKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'sync-status'] as const,
  user: (s: QueryScope, userId: number) => [...syncStatusKeys.all(s), 'user', userId] as const,
  mine: (s: QueryScope) => [...syncStatusKeys.all(s), 'me'] as const,
}

export const serverKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'servers'] as const,
  lists: (s: QueryScope) => [...serverKeys.all(s), 'list'] as const,
  list: (s: QueryScope, params: ServerListParams) => [...serverKeys.lists(s), params] as const,
}

/** A Passwall Node's latest host sample, as the server page's overview reads it. */
export const nodeMetricsKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'node-metrics'] as const,
  current: (s: QueryScope, serverId: number) => [...nodeMetricsKeys.all(s), 'current', serverId] as const,
}

export const authEventKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'auth-events'] as const,
  /** The admin auth-log page, with its own filters. */
  list: (s: QueryScope, filter: AuthEventFilter) => [...authEventKeys.all(s), 'list', filter] as const,
  /** One user's slice of the sign-in log, as shown by the edit dialog. */
  forUser: (s: QueryScope, userId: number, pageSize: number) =>
    [...authEventKeys.all(s), 'user', userId, pageSize] as const,
}

/** The Logs page's per-tab lists. Each tab has its own filters and paging. */
export const logKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'logs'] as const,
  subs: (s: QueryScope, filter: SubLogFilter) => [...logKeys.all(s), 'sub', filter] as const,
  audit: (s: QueryScope, filter: AuditFilter) => [...logKeys.all(s), 'audit', filter] as const,
  email: (s: QueryScope, filter: EmailLogFilter) => [...logKeys.all(s), 'email', filter] as const,
}

/** The terms and privacy administration (Settings > Privacy and terms). One
 *  publish moves the consent version both documents share, so a write
 *  invalidates `all`. */
export const legalKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'legal'] as const,
  admin: (s: QueryScope, kind: string) => [...legalKeys.all(s), 'admin', kind] as const,
  affected: (s: QueryScope) => [...legalKeys.all(s), 'affected'] as const,
}

/** The caller's own self-service reads (`/user/me/*`). */
export const meKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'me'] as const,
  profile: (s: QueryScope) => [...meKeys.all(s), 'profile'] as const,
  usage: (s: QueryScope) => [...meKeys.all(s), 'usage'] as const,
}

/**
 * The risk center's own reads. `lives` is the prefix of every live-view page
 * (each filter set is its own entry), so a refresh invalidates them all: the
 * snapshot behind every page has changed. `queues` is the prefix of every
 * queue page, for the same reason after a review action or a policy save.
 * Every action invalidates `all`: an account's summary, its queue row, the
 * Users column and its records all move together.
 */
export const riskCenterKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'risk-center'] as const,
  lives: (s: QueryScope) => [...riskCenterKeys.all(s), 'live'] as const,
  live: (s: QueryScope, params: LiveParams) => [...riskCenterKeys.lives(s), params] as const,
  history: (s: QueryScope, params: ConnectionHistoryParams) => [...riskCenterKeys.all(s), 'history', params] as const,
  flags: (s: QueryScope, params: FlagRecordParams) => [...riskCenterKeys.all(s), 'flags', params] as const,
  queues: (s: QueryScope) => [...riskCenterKeys.all(s), 'queue'] as const,
  queue: (s: QueryScope, params: QueueParams) => [...riskCenterKeys.queues(s), params] as const,
  /** One account's drawer summary. */
  user: (s: QueryScope, userId: number) => [...riskCenterKeys.all(s), 'user', userId] as const,
  /** The Users page's risk column: one read for the whole list. */
  levels: (s: QueryScope) => [...riskCenterKeys.all(s), 'levels'] as const,
  /** The policy tab: the 48 keys with their defaults and values in effect. */
  policy: (s: QueryScope) => [...riskCenterKeys.all(s), 'policy'] as const,
}

/** The upstream sync-task queue, as shown on the Sync tasks page. */
export const syncTaskKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'sync-tasks'] as const,
  list: (s: QueryScope, params: SyncTaskListParams) => [...syncTaskKeys.all(s), 'list', params] as const,
}

/** The node agents' issue reports, as shown on the Node issues page. */
export const nodeIssueKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'node-issues'] as const,
  list: (s: QueryScope, params: NodeIssueListParams) => [...nodeIssueKeys.all(s), 'list', params] as const,
}

/**
 * The admin diagnostics page's registry read. One entry: the response is the
 * whole registry, and the reset writes through it (invalidated after a clear).
 */
export const diagnosticsKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'diagnostics'] as const,
  metrics: (s: QueryScope) => [...diagnosticsKeys.all(s), 'metrics'] as const,
}

/**
 * The access-control page's reads. One prefix for all of them; a write
 * invalidates the specific entries the plan's matrix names (§7.3), never the
 * prefix, because the status read (polled while nodes apply) must not be
 * refetched by every list edit more than it has to be.
 */
function cleanHitParams(params: DestHitsParams): DestHitsParams {
  return Object.fromEntries(Object.entries(params).filter(([, v]) => v !== undefined && v !== '' && v !== null)) as DestHitsParams
}

export const accessControlKeys = {
  all: (s: QueryScope) => [...privateRoot(s), 'access-control'] as const,
  status: (s: QueryScope) => [...accessControlKeys.all(s), 'status'] as const,
  policies: (s: QueryScope) => [...accessControlKeys.all(s), 'policies'] as const,
  lists: (s: QueryScope) => [...accessControlKeys.all(s), 'lists'] as const,
  /** One list's detail; `text` asks for the pasted source too. */
  list: (s: QueryScope, id: number, text: boolean) => [...accessControlKeys.all(s), 'list', id, text] as const,
  /** Every cached list detail (the prefix of `list`). */
  listDetails: (s: QueryScope) => [...accessControlKeys.all(s), 'list'] as const,
  catalog: (s: QueryScope) => [...accessControlKeys.all(s), 'catalog'] as const,
  exemptions: (s: QueryScope) => [...accessControlKeys.all(s), 'exemptions'] as const,
  sourceRules: (s: QueryScope) => [...accessControlKeys.all(s), 'source-rules'] as const,
  sourceRule: (s: QueryScope, nodeId: number) => [...accessControlKeys.all(s), 'source-rule', nodeId] as const,
  geositeStatus: (s: QueryScope) => [...accessControlKeys.all(s), 'geosite', 'status'] as const,
  geositeCategories: (s: QueryScope) => [...accessControlKeys.all(s), 'geosite', 'categories'] as const,
  /** One account's group, exemption and recent hits (the drawer's "access" tab). */
  user: (s: QueryScope, id: number) => [...accessControlKeys.usersAll(s), id] as const,
  /** Every cached account view (the prefix of `user`): a policy's name is in each of them. */
  usersAll: (s: QueryScope) => [...accessControlKeys.all(s), 'user'] as const,
  /**
   * One hit-records read. The params are the server's: the keyword `q` is among
   * them (it is request state, not URL state), and an empty one is no key at all.
   */
  hits: (s: QueryScope, params: DestHitsParams) => [...accessControlKeys.hitsAll(s), cleanHitParams(params)] as const,
  /** Every cached hit read (the prefix of `hits`). */
  hitsAll: (s: QueryScope) => [...accessControlKeys.all(s), 'hits'] as const,
  settings: (s: QueryScope) => [...accessControlKeys.all(s), 'settings'] as const,
  /** Every allowlist-group read (the prefix of the four below). */
  groupsAll: (s: QueryScope) => [...accessControlKeys.all(s), 'groups'] as const,
  groups: (s: QueryScope) => [...accessControlKeys.groupsAll(s), 'list'] as const,
  /** One group with its readiness. */
  group: (s: QueryScope, id: number) => [...accessControlKeys.groupsAll(s), 'one', id] as const,
  /** What a state and a choice of lists would do (read only). */
  groupPreview: (s: QueryScope, id: number, state: string, listIds: readonly number[]) => [...accessControlKeys.groupsAll(s), 'preview', id, state, [...listIds].sort((a, b) => a - b)] as const,
  groupReport: (s: QueryScope, id: number, days: number) => [...accessControlKeys.groupsAll(s), 'report', id, days] as const,
}
