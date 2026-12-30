import { client } from './client'

export interface UsageReport {
  user_id: number
  permanent_total_bytes: number
  period_used_bytes: number
  today_used_bytes: number
}

export interface TrafficRow extends UsageReport {
  upn: string
}

export type TrafficHistoryPeriod = 'hour' | 'day' | 'week' | 'month'

export interface TrafficHistoryItem {
  date: string
  up_bytes: number
  down_bytes: number
  total_bytes: number
}

export interface TrafficHistoryResponse {
  scope: 'all' | 'user' | 'node' | 'server'
  user_id?: number
  period: TrafficHistoryPeriod
  since: string
  until: string
  users_count?: number
  items: TrafficHistoryItem[]
}

export interface TrafficHistoryParams {
  user_id?: number
  period?: TrafficHistoryPeriod
  since?: string
  until?: string
  // IANA timezone name (e.g. "Asia/Shanghai", "America/Los_Angeles"). The
  // backend uses this to parse `since` / `until` and to bucket snapshots —
  // without it a browser in PT asking for "today" against a UTC server
  // drops the last 7+ hours of data. Auto-injected by `withTz` below
  // when the caller doesn't pass one, so most call sites can ignore this.
  tz?: string
}

// browser's current IANA tz name. Reads it on demand (not at module load)
// so the value reflects any user-level timezone changes between calls.
function browserTz(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone
  } catch {
    return 'UTC'
  }
}

function withTz<T extends TrafficHistoryParams>(params: T): T {
  return { ...params, tz: params.tz ?? browserTz() }
}

export async function topTraffic(
  limit = 20,
  opts: { silent?: boolean; signal?: AbortSignal } = {},
) {
  // `silent` flips the axios global error toast off for callers that
  // treat this as best-effort enrichment (DashboardView's top-5 widget,
  // UsersView's per-row usage column). Without it, a transient failure
  // on these auxiliary fetches surfaces "Network error" toasts on
  // pages whose primary data loaded fine, confusing the admin.
  const { data } = await client.get<{ items: TrafficRow[] }>('/admin/traffic/top', {
    params: { limit },
    _skipErrorToast: opts.silent,
    signal: opts.signal,
  })
  return data.items
}

export async function trafficHistory(params: TrafficHistoryParams = {}, opts: { signal?: AbortSignal } = {}) {
  const { data } = await client.get<TrafficHistoryResponse>('/admin/traffic/history', {
    params: withTz(params),
    signal: opts.signal,
  })
  return data
}

export async function userTrafficHistory(userId: number, params: TrafficHistoryParams = {}, opts: { signal?: AbortSignal } = {}) {
  const { data } = await client.get<TrafficHistoryResponse>(`/admin/traffic/user/${userId}/history`, {
    params: withTz(params),
    signal: opts.signal,
  })
  return data
}

export async function userTraffic(userId: number, opts: { signal?: AbortSignal } = {}) {
  const { data } = await client.get<UsageReport>(`/admin/traffic/user/${userId}`, { signal: opts.signal })
  return data
}

export async function setUserTraffic(userId: number, periodUsedGB: number) {
  const { data } = await client.put<UsageReport>(`/admin/traffic/user/${userId}`, {
    period_used_gb: periodUsedGB,
  })
  return data
}

export async function pollTrafficNow() {
  await client.post('/admin/traffic/poll')
}

export interface NodeTrafficRow {
  node_id: number
  display_name: string
  panel_name: string
  region: string
  tags: string[]
  permanent_total_bytes: number
  period_used_bytes: number
  today_used_bytes: number
  /** Set on a tunnel line's hidden listener: the row is read as its line of the landing. */
  tunnel_line?: boolean
  parent_node_id?: number
  parent_name?: string
  line_name?: string
  /**
   * Grouped reads only, on a landing with tunnel lines or measured forward lines: the row's own figures are then the
   * sum of `own` (its own listener) and `lines` (its tunnel lines).
   */
  own?: TrafficFigures
  lines?: NodeTrafficRow[]
  /**
   * The landing's forward lines that are measured (a Passwall Node server is the entry and reports what it relayed),
   * and `direct`, what is left of `own` without them. Both are parts OF `own`, never added to it.
   */
  forwards?: ForwardTrafficRow[]
  direct?: TrafficFigures
}

/** One measured forward line of a landing: the bytes its entry server relayed. */
export interface ForwardTrafficRow extends TrafficFigures {
  line_id: string
  line_name: string
  entry_panel_id: number
  entry_panel_name: string
}

/** The three figures every traffic row carries. */
export interface TrafficFigures {
  permanent_total_bytes: number
  period_used_bytes: number
  today_used_bytes: number
}

/**
 * The node leaderboard. `grouped` folds each tunnel line under its landing (the landing then ranks by everything its
 * users used), which is what the Traffic page shows; without it every listener is a row of its own.
 */
export async function topNodes(limit = 20, opts: { signal?: AbortSignal; grouped?: boolean } = {}) {
  const { data } = await client.get<{ items: NodeTrafficRow[] }>('/admin/traffic/nodes/top', {
    params: opts.grouped ? { limit, group: 'landing' } : { limit },
    signal: opts.signal,
  })
  return data.items
}

/** One server's traffic: what users sent through the listeners it runs (its nodes, and the tunnel lines it is the entry of). */
export interface ServerTrafficRow extends TrafficFigures {
  panel_id: number
  name: string
  nodes_count: number
  lines_count: number
  /**
   * The forward lines of other servers' nodes this server is now the entry of, and what it relayed for forward lines
   * this month and today. Those bytes are in the landing servers' figures, so they stand beside this server's own and
   * are never part of them.
   */
  forwards_count?: number
  forwarded?: { period_used_bytes: number; today_used_bytes: number }
}

/** Every server, busiest this month first. */
export async function topServers(opts: { silent?: boolean; signal?: AbortSignal } = {}) {
  const { data } = await client.get<{ items: ServerTrafficRow[] }>('/admin/traffic/servers/top', { _skipErrorToast: opts.silent, signal: opts.signal })
  return data.items
}

export async function serverTrafficHistory(
  params: TrafficHistoryParams & { panel_id: number },
  opts: { signal?: AbortSignal } = {},
) {
  const { data } = await client.get<TrafficHistoryResponse>('/admin/traffic/servers/history', {
    params: withTz(params),
    signal: opts.signal,
  })
  return data
}

export type TrafficBreakdownBy = 'node' | 'server'

export interface TrafficBreakdownSeries {
  /** A node id or a server id, by the read's `by`. */
  id: number
  name: string
  panel_name?: string
  tunnel_line?: boolean
  total_bytes: number
  items: TrafficHistoryItem[]
}

/** The node traffic trend split into its busiest series plus everything else; the series add up to the all-nodes trend. */
export interface TrafficBreakdownResponse {
  by: TrafficBreakdownBy
  period: TrafficHistoryPeriod
  since: string
  until: string
  series: TrafficBreakdownSeries[]
  other: { total_bytes: number; items: TrafficHistoryItem[] }
}

export async function trafficBreakdown(
  params: TrafficHistoryParams & { by: TrafficBreakdownBy; limit: number },
  opts: { silent?: boolean; signal?: AbortSignal } = {},
) {
  const { data } = await client.get<TrafficBreakdownResponse>('/admin/traffic/breakdown', {
    params: withTz(params),
    // For a caller that draws it as an extra beside primary data (the servers list): see topTraffic.
    _skipErrorToast: opts.silent,
    signal: opts.signal,
  })
  return data
}

export async function nodeTrafficHistory(
  params: TrafficHistoryParams & { node_id?: number } = {},
  opts: { signal?: AbortSignal } = {},
) {
  const { data } = await client.get<TrafficHistoryResponse>('/admin/traffic/nodes/history', {
    params: withTz(params),
    signal: opts.signal,
  })
  return data
}

// UserNodeUsageRow is one (user, node) usage line — lifetime / current-period
// / today, each split up+down. Returned sorted by period usage desc.
export interface UserNodeUsageRow {
  node_id: number
  display_name: string
  panel_name: string
  region: string
  client_email: string
  lifetime_up_bytes: number
  lifetime_down_bytes: number
  lifetime_total_bytes: number
  period_up_bytes: number
  period_down_bytes: number
  period_total_bytes: number
  today_up_bytes: number
  today_down_bytes: number
  today_total_bytes: number
  /** The node's direct-line multiplier in thousandths. The byte fields above are RAW. */
  traffic_factor_milli: number
  /** Totals after applying the multiplier; there is no charged up/down split or charged "today". */
  charged_lifetime_bytes: number
  charged_period_bytes: number
}

export async function getUserNodeUsage(userId: number, opts: { signal?: AbortSignal } = {}) {
  const { data } = await client.get<{ items: UserNodeUsageRow[] }>(`/admin/traffic/user/${userId}/nodes`, {
    signal: opts.signal,
  })
  return data.items ?? []
}

// UserServerUsageRow is one (user, server/panel) usage line — the per-node rows
// aggregated by 3X-UI server. Returned sorted by period usage desc.
export interface UserServerUsageRow {
  panel_id: number
  server_name: string
  node_count: number
  lifetime_up_bytes: number
  lifetime_down_bytes: number
  lifetime_total_bytes: number
  period_up_bytes: number
  period_down_bytes: number
  period_total_bytes: number
  today_up_bytes: number
  today_down_bytes: number
  today_total_bytes: number
  /** Multiplier in thousandths when every line of the user on this server is priced the same; null = mixed. The byte fields above are RAW. */
  traffic_factor_milli: number | null
  /** Totals after applying the multiplier; there is no charged up/down split or charged "today". */
  charged_lifetime_bytes: number
  charged_period_bytes: number
}

export async function getUserServerUsage(userId: number, opts: { signal?: AbortSignal } = {}) {
  const { data } = await client.get<{ items: UserServerUsageRow[] }>(`/admin/traffic/user/${userId}/servers`, {
    signal: opts.signal,
  })
  return data.items ?? []
}

export async function getMyUsage(opts: { signal?: AbortSignal } = {}) {
  const { data } = await client.get<UsageReport>('/user/me/traffic', { signal: opts.signal })
  return data
}

export async function getMyTrafficHistory(params: TrafficHistoryParams = {}) {
  const { data } = await client.get<TrafficHistoryResponse>('/user/me/traffic/history', { params: withTz(params) })
  return data
}
