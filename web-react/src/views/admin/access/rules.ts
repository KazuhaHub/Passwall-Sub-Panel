import type { GroupAccessRule } from '@/api/groups'
import type { Node, RelayLine, TagFilter } from '@/api/types'

// Why a group may or may not use a line, judged on labels that are still being typed (ADR 0046 §4). A port of the
// server's matcher (internal/service/group: matchOne, matchFilter, Eligible, lineMatches), held to it by
// access.vectors.json, which both test suites run. It only explains: the server decides what a subscription holds.

/** What a condition is matched against: a node's own labels, or one line's. */
export interface Labels { region: string; tags: readonly string[]; address: string }

/**
 * Which test refused, the first in this order. `group`: the group states no condition. `node`: the node fails it; a
 * line can only narrow what its node allows (ADR 0041). `line`: the line's own labels fail it. `server`: the group
 * has an allowlist the node's server cannot enforce.
 */
export type Gate = 'group' | 'node' | 'line' | 'server'

export interface Conditions { tags: string[]; regions: string[]; nodes: string[]; /** Blank conditions, which nothing matches. */ blank: number }

export interface Verdict {
  ok: boolean
  gate?: Gate
  /** One of the conditions is enough, or all are needed. */
  any: boolean
  /** The conditions met (when `ok`) or not met (when refused by the node or the line). */
  about: Conditions
  /** Tags that would open the gate: any one of them, or all of them when every condition is needed. Empty when tags cannot. */
  addable: string[]
}

/** The server's splitCond: a colon separates a key only when something precedes it. */
function splitCond(cond: string): { key: string; value: string } {
  const c = cond.trim()
  const i = c.indexOf(':')
  return i > 0 ? { key: c.slice(0, i).trim(), value: c.slice(i + 1).trim() } : { key: '', value: c }
}

/** Conditions by what they test. Anything but region: and node: is a tag: `tag:x` and `x` test x, `vendor:x` tests the literal tag. */
export function conditionsOf(filter: TagFilter): Conditions {
  const out: Conditions = { tags: [], regions: [], nodes: [], blank: 0 }
  const add = (list: string[], v: string) => { if (!list.includes(v)) list.push(v) }
  for (const cond of filter.tags ?? []) {
    const { key, value } = splitCond(cond)
    if (key === 'region') add(out.regions, value)
    else if (key === 'node') add(out.nodes, value)
    else {
      const tag = key === '' || key === 'tag' ? value : `${key}:${value}`
      if (tag) add(out.tags, tag)
      else out.blank++
    }
  }
  return out
}

/** No condition at all is nobody, whatever the mode; everything is the match-all switch. */
export const isEmpty = (f: TagFilter) => !f.all && (f.tags ?? []).length === 0

/**
 * Why no line can ever meet a condition that is not empty: every one of them is needed and two regions, or two nodes,
 * were asked of a line that has one, or one is blank. Null when some line could.
 */
export function impossible(f: TagFilter): 'regions' | 'nodes' | 'blank' | null {
  if (f.all || isEmpty(f)) return null
  const c = conditionsOf(f)
  if (f.mode === 'any') return c.blank > 0 && size(c) === c.blank ? 'blank' : null
  const several = (xs: string[]) => new Set(xs.map(x => x.toLowerCase())).size > 1
  return c.blank > 0 ? 'blank' : several(c.regions) ? 'regions' : several(c.nodes) ? 'nodes' : null
}

const size = (c: Conditions) => c.tags.length + c.regions.length + c.nodes.length + c.blank
const same = (a: string, b: string) => a.toLowerCase() === b.toLowerCase()

function test(f: TagFilter, l: Labels) {
  const all = conditionsOf(f)
  const part = (met: boolean): Conditions => ({
    tags: all.tags.filter(x => l.tags.includes(x) === met),
    regions: all.regions.filter(x => same(x, l.region) === met),
    nodes: all.nodes.filter(x => same(x, l.address) === met),
    blank: met ? 0 : all.blank,
  })
  const met = part(true); const unmet = part(false); const any = f.mode === 'any'
  return { ok: any ? size(met) > 0 : size(unmet) === 0, any, met, unmet }
}

const NONE: Conditions = { tags: [], regions: [], nodes: [], blank: 0 }

/** Whether a group may use the node (`line` absent) or one of its lines. `panelId` is the node's server. */
export function judge(g: Pick<GroupAccessRule, 'tag_filter' | 'blocked_panel_ids'>, node: Labels, line?: Labels, panelId?: number): Verdict {
  const f = g.tag_filter
  const closed = panelId !== undefined && g.blocked_panel_ids.includes(panelId)
  if (isEmpty(f)) return { ok: false, gate: 'group', any: false, about: NONE, addable: [] }
  if (!f.all) {
    for (const [gate, labels] of [['node', node], ['line', line]] as const) {
      const r = labels && test(f, labels)
      if (!r || r.ok) continue
      const others = r.unmet.regions.length + r.unmet.nodes.length + r.unmet.blank
      return { ok: false, gate, any: r.any, about: r.unmet, addable: r.any || others === 0 ? r.unmet.tags : [] }
    }
  }
  if (closed) return { ok: false, gate: 'server', any: false, about: NONE, addable: [] }
  const last = f.all ? null : test(f, line ?? node)
  return { ok: true, any: last?.any ?? false, about: last?.met ?? NONE, addable: [] }
}

type LabelledNode = Pick<Node, 'region' | 'tags' | 'server_address'>
export const nodeLabels = (n: LabelledNode): Labels => ({ region: n.region, tags: n.tags ?? [], address: n.server_address })
/** A line's labels; a following line's are the node's as given, so an unsaved node edit shows on its lines. */
export const lineLabels = (n: LabelledNode, l: Pick<RelayLine, 'region' | 'tags' | 'follow_node'>): Labels =>
  (l.follow_node ? nodeLabels(n) : { region: l.region ?? '', tags: l.tags ?? [], address: n.server_address })
