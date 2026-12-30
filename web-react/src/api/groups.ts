import { client } from './client'
import type { ReadOptions } from './requestOptions'
import type { Group, Layout, ListResponse, TagFilter } from './types'

export interface GroupListParams {
  page?: number
  page_size?: number
  keyword?: string
  sort_by?: string
  sort_dir?: 'asc' | 'desc'
}

export async function listGroups(params: GroupListParams = {}, signal?: AbortSignal) {
  // Callers that don't pass page params want "everything visible" —
  // small lists are the typical case. Default to a generous page_size
  // that the backend will clamp to 200.
  const merged = { page: 1, page_size: 200, ...params }
  const { data } = await client.get<ListResponse<Group>>('/admin/groups', { params: merged, signal })
  return data
}

// Settings pickers need the complete group catalogue, not just the first
// backend-clamped page. Keep the pagination detail here so every caller gets
// the same stable id-ordered list and no form silently omits group 201+.
export async function listAllGroups(signal?: AbortSignal) {
  const pageSize = 200
  const items: Group[] = []
  let page = 1
  let total = 0

  do {
    const data = await listGroups({ page, page_size: pageSize, sort_by: 'id', sort_dir: 'asc' }, signal)
    items.push(...data.items)
    total = data.total
    if (data.items.length === 0) break
    page += 1
  } while (items.length < total)

  return items
}

/** One group, with its member count. `silent` for the group page, which answers a failure in its own frame. */
export async function getGroup(id: number, opts: ReadOptions = {}) {
  const { data } = await client.get<Group>(`/admin/groups/${id}`, {
    signal: opts.signal,
    ...(opts.silent ? { _skipErrorToast: true } : {}),
  })
  return data
}

export async function createGroup(req: {
  slug: string
  name: string
  tag_filter?: TagFilter
  layout?: Layout
  remark?: string
  require_2fa?: boolean
  traffic_limit_gb?: number
  ip_limit?: number
  device_limit?: number
}) {
  const { data } = await client.post<Group>('/admin/groups', req)
  return data
}

export async function updateGroup(
  id: number,
  req: {
    name?: string
    tag_filter?: TagFilter
    remark?: string
    require_2fa?: boolean
    traffic_limit_gb?: number
    ip_limit?: number
    device_limit?: number
    /** Clear the policy back to "states nothing". Wins over the value. */
    clear_traffic_limit?: boolean
    clear_ip_limit?: boolean
    clear_device_limit?: boolean
  },
) {
  const { data } = await client.put<{ group: Group; resync_errors?: string[] }>(
    `/admin/groups/${id}`,
    req,
  )
  return data
}

export async function updateGroupLayout(id: number, layout: Layout) {
  const { data } = await client.put<Group>(`/admin/groups/${id}/layout`, { layout })
  return data
}

export async function deleteGroup(id: number) {
  await client.delete(`/admin/groups/${id}`)
}

/** What decides which lines one group may use (ADR 0046): its condition and the servers closed to it. */
export interface GroupAccessRule {
  id: number
  name: string
  tag_filter: TagFilter
  /** Servers that cannot enforce the group's allowlist, so their nodes are closed to it. Empty for a group without one. */
  blocked_panel_ids: number[]
}

/** Every group's access rule. A malformed reply is a failed read, never "no group". */
export async function listGroupAccess(signal?: AbortSignal): Promise<GroupAccessRule[]> {
  const { data } = await client.get<{ groups: GroupAccessRule[] }>('/admin/groups/access', { signal, _skipErrorToast: true })
  if (!Array.isArray(data?.groups) || !data.groups.every(g => g?.tag_filter && Array.isArray(g.blocked_panel_ids))) {
    throw new Error('malformed group access rules')
  }
  return data.groups
}

/** What a draft tag_filter would include (ADR 0042 §1). */
export interface GroupNodePreview {
  nodes: { id: number; name: string; region: string; visible_lines: number; total_lines: number }[]
  excluded: { id: number; name: string; reason: string }[]
  added: number[]
  removed: number[]
  members: number
}

/** Read-only and unaudited; `groupId` null previews a group being created. A
 *  reply missing any list is treated as unreadable, never as "no nodes". */
export async function previewGroupNodes(groupId: number | null, tagFilter: TagFilter, signal?: AbortSignal): Promise<GroupNodePreview> {
  const url = groupId ? `/admin/groups/${groupId}/node-preview` : '/admin/groups/node-preview'
  const { data } = await client.post<GroupNodePreview>(url, { tag_filter: tagFilter }, { signal, _skipErrorToast: true })
  if (!data || ![data.nodes, data.excluded, data.added, data.removed].every(Array.isArray) || typeof data.members !== 'number') {
    throw new Error('malformed group node preview')
  }
  return data
}
