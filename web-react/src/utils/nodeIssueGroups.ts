import type { NodeAgentIssue } from '@/api/types'

export type NodeIssueCategory = 'statistics' | 'sync' | 'tasks' | 'other'

const categories: Readonly<Record<string, NodeIssueCategory>> = {
  core_telemetry_failed: 'statistics',
  core_convergence_failed: 'sync',
  object_pending_timeout: 'sync',
  object_rejected_timeout: 'sync',
  segment_rejected: 'sync',
  roster_ahead_of_config: 'sync',
  attachment_unknown_listener: 'sync',
  directives_ahead_of_roster: 'sync',
  directive_unknown_client: 'sync',
  report_missing_object: 'sync',
  front_withheld: 'sync',
  tunnel_listener_orphan: 'sync',
  tunnel_factor_stale: 'sync',
  cdn_landing_unfit: 'sync',
  cdn_line_client_tls: 'sync',
  source_guard_withheld: 'sync',
  source_guard_refused: 'sync',
  source_rule_spoofable: 'sync',
  source_set_file_failed: 'sync',
  roster_identity_capacity: 'sync',
  desired_state_rebuilt: 'sync',
  routes_not_sent: 'sync',
  route_listener_withheld: 'sync',
  route_skipped: 'sync',
  route_regexp_skipped: 'sync',
  route_policy_approximate: 'sync',
  destination_policy_report_only_not_deployed: 'sync',
  destination_policy_resolve_not_deployed: 'sync',
  task_identity_conflict: 'tasks',
  task_replay_fenced: 'tasks',
  legacy_task_result_quarantined: 'tasks',
}

export interface NodeIssueGroup {
  id: string
  agentID: string
  code: string
  category: NodeIssueCategory
  issues: NodeAgentIssue[]
  lastSeenAt: string
  unacknowledgedCount: number
}

/** Presentation groups for one API page; every durable issue remains intact. */
export function groupNodeIssues(items: readonly NodeAgentIssue[]): NodeIssueGroup[] {
  const groups = new Map<string, NodeIssueGroup>()
  const latestTimestamps = new Map<string, number>()

  for (const issue of items) {
    // Unknown codes remain visible; no raw diagnostic is used as display copy.
    const category = Object.hasOwn(categories, issue.code) ? categories[issue.code] : 'other'
    const id = JSON.stringify([issue.agent_id, category])
    const timestamp = Date.parse(issue.last_seen_at)
    let group = groups.get(id)

    if (!group) {
      group = {
        id,
        agentID: issue.agent_id,
        code: issue.code,
        category,
        issues: [],
        lastSeenAt: issue.last_seen_at,
        unacknowledgedCount: 0,
      }
      groups.set(id, group)
      latestTimestamps.set(id, Number.isFinite(timestamp) ? timestamp : -Infinity)
    } else if (Number.isFinite(timestamp) && timestamp > latestTimestamps.get(id)!) {
      group.lastSeenAt = issue.last_seen_at
      latestTimestamps.set(id, timestamp)
    }

    group.issues.push(issue)
    if (!issue.acknowledged_at) group.unacknowledgedCount += 1
  }

  // If no timestamp parses, retain the group's first value without inventing a time.
  return [...groups.values()]
}
