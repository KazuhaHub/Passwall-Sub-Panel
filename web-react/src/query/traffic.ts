import { queryOptions, useQuery } from '@tanstack/react-query'
import {
  getUserNodeUsage,
  getUserServerUsage,
  nodeTrafficHistory,
  serverTrafficHistory,
  topNodes,
  topServers,
  topTraffic,
  trafficBreakdown,
  trafficHistory,
  userTraffic,
  userTrafficHistory,
  type NodeTrafficRow,
  type ServerTrafficRow,
  type TrafficBreakdownBy,
  type TrafficBreakdownResponse,
  type TrafficHistoryParams,
  type TrafficHistoryResponse,
  type TrafficRow,
  type UsageReport,
  type UserNodeUsageRow,
  type UserServerUsageRow,
} from '@/api/traffic'
import { trafficKeys } from './keys'
import { freshness, policies } from './policies'
import type { QueryScope } from './session'

/**
 * The global Top-N usage leaderboard.
 *
 * This is an expensive read — the backend walks every user to build it — so it
 * is deliberately not tied to the list refresh: it loads per `limit` and is
 * invalidated only by writes that actually change usage. Errors stay silent
 * because this only feeds a best-effort column; a blip here must not raise a
 * toast over a page whose primary data loaded fine.
 */
export function topTrafficQuery(scope: QueryScope, limit: number) {
  return queryOptions({
    queryKey: trafficKeys.top(scope, limit),
    queryFn: ({ signal }): Promise<TrafficRow[]> => topTraffic(limit, { silent: true, signal }),
    ...freshness(policies.topTraffic),
  })
}

export function useTopTraffic(scope: QueryScope, limit: number) {
  return useQuery(topTrafficQuery(scope, limit))
}

/** One user's per-node usage breakdown. Keyed by user id so switching the
 *  selected user cannot show one user's nodes under another's heading. */
export function userNodeUsageQuery(scope: QueryScope, userId: number) {
  return queryOptions({
    queryKey: trafficKeys.userNodes(scope, userId),
    queryFn: ({ signal }): Promise<UserNodeUsageRow[]> => getUserNodeUsage(userId, { signal }),
    ...freshness(policies.userBreakdown),
  })
}

export function useUserNodeUsage(scope: QueryScope, userId: number) {
  return useQuery(userNodeUsageQuery(scope, userId))
}

/** One user's per-server usage breakdown. */
export function userServerUsageQuery(scope: QueryScope, userId: number) {
  return queryOptions({
    queryKey: trafficKeys.userServers(scope, userId),
    queryFn: ({ signal }): Promise<UserServerUsageRow[]> => getUserServerUsage(userId, { signal }),
    ...freshness(policies.userBreakdown),
  })
}

export function useUserServerUsage(scope: QueryScope, userId: number) {
  return useQuery(userServerUsageQuery(scope, userId))
}

/** One user's lifetime / period / today totals. */
export function userUsageQuery(scope: QueryScope, userId: number) {
  return queryOptions({
    queryKey: trafficKeys.userUsage(scope, userId),
    queryFn: ({ signal }): Promise<UsageReport> => userTraffic(userId, { signal }),
    ...freshness(policies.userLimits),
  })
}

export function useUserUsage(scope: QueryScope, userId: number) {
  return useQuery(userUsageQuery(scope, userId))
}

/** The node leaderboard with each tunnel line folded under its landing (the Traffic page's rank). */
export function topNodesGroupedQuery(scope: QueryScope, limit: number) {
  return queryOptions({
    queryKey: trafficKeys.topNodesGrouped(scope, limit),
    queryFn: ({ signal }): Promise<NodeTrafficRow[]> => topNodes(limit, { signal, grouped: true }),
    ...freshness(policies.topTraffic),
  })
}

export function useTopNodesGrouped(scope: QueryScope, limit: number) {
  return useQuery(topNodesGroupedQuery(scope, limit))
}

/** Every server's traffic figures: the server rank, and the names the server picker offers. */
export function topServersQuery(scope: QueryScope) {
  return queryOptions({
    queryKey: trafficKeys.topServers(scope),
    // Silent: every reader shows the failure in place (the rank's and the trend's error state, a dash on a server's overview).
    queryFn: ({ signal }): Promise<ServerTrafficRow[]> => topServers({ signal, silent: true }),
    ...freshness(policies.topTraffic),
  })
}

export function useTopServers(scope: QueryScope, opts: { enabled?: boolean } = {}) {
  return useQuery({ ...topServersQuery(scope), enabled: opts.enabled ?? true })
}

/** The node trend split into its busiest nodes or servers. `limit` is how many get a series of their own. */
export function trafficBreakdownQuery(scope: QueryScope, by: TrafficBreakdownBy, limit: number, params: TrafficHistoryParams) {
  return queryOptions({
    queryKey: trafficKeys.breakdown(scope, by, limit, params),
    queryFn: ({ signal }): Promise<TrafficBreakdownResponse> => trafficBreakdown({ ...params, by, limit }, { signal }),
    ...freshness(policies.trafficTrend),
  })
}

export function useTrafficBreakdown(scope: QueryScope, by: TrafficBreakdownBy, limit: number, params: TrafficHistoryParams, opts: { enabled?: boolean } = {}) {
  return useQuery({ ...trafficBreakdownQuery(scope, by, limit, params), enabled: opts.enabled ?? true })
}

/** The endpoint's own cap on series: more than a panel has servers, so every server gets one. */
export const EVERY_SERVER = 100

/**
 * Every server's recent days in ONE read, for the sparklines of the servers list. Silent: it decorates a list whose own
 * data loaded, and a failure shows as a dash in the column.
 */
export function serverSparksQuery(scope: QueryScope, params: TrafficHistoryParams) {
  return queryOptions({
    queryKey: trafficKeys.serverSparks(scope, params),
    queryFn: ({ signal }): Promise<TrafficBreakdownResponse> => trafficBreakdown({ ...params, by: 'server', limit: EVERY_SERVER }, { signal, silent: true }),
    ...freshness(policies.trafficTrend),
  })
}

export function useServerSparks(scope: QueryScope, params: TrafficHistoryParams) {
  return useQuery(serverSparksQuery(scope, params))
}

/**
 * Which series a history window is drawn from. Modelled explicitly so the
 * panel-wide, per-user and per-node answers cannot share a cache entry — they
 * come from three different endpoints and mean different things.
 */
export type HistoryTarget =
  | { kind: 'panel' }
  | { kind: 'user'; userId: number }
  | { kind: 'node'; nodeId: number }
  /** One server (panelId > 0), or every server, which is the all-nodes trend. */
  | { kind: 'server'; panelId: number }

export function historyTargetQuery(scope: QueryScope, target: HistoryTarget, params: TrafficHistoryParams) {
  return queryOptions({
    queryKey: [...trafficKeys.history(scope, params), target] as const,
    // The whole envelope, not just `items`: the range display reads the
    // server-resolved since/until back off it.
    queryFn: ({ signal }): Promise<TrafficHistoryResponse> => {
      if (target.kind === 'node') {
        // nodeId 0 means "every node", which the endpoint expresses by omitting it.
        const p = target.nodeId > 0 ? { ...params, node_id: target.nodeId } : params
        return nodeTrafficHistory(p, { signal })
      }
      if (target.kind === 'server') {
        // Every server together is every listener together: the all-nodes history.
        return target.panelId > 0
          ? serverTrafficHistory({ ...params, panel_id: target.panelId }, { signal })
          : nodeTrafficHistory(params, { signal })
      }
      if (target.kind === 'user') {
        return userTrafficHistory(target.userId, params, { signal })
      }
      return trafficHistory(params, { signal })
    },
    ...freshness(policies.trafficTrend),
  })
}

export function useHistoryTarget(scope: QueryScope, target: HistoryTarget, params: TrafficHistoryParams) {
  return useQuery(historyTargetQuery(scope, target, params))
}
