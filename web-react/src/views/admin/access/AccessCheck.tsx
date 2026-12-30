import { Fragment, useState, type ReactNode } from 'react'
import type { TFunction } from 'i18next'
import { Link } from 'react-router'
import { CheckIcon, ChevronDownIcon, ChevronRightIcon, XIcon } from 'lucide-react'
import type { GroupAccessRule } from '@/api/groups'
import type { Node, TagFilter } from '@/api/types'
import { DataTablePagination } from '@/components/data/DataTablePagination'
import { SegmentedControl } from '@/components/form/SegmentedControl'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { cn } from '@/lib/utils'
import { useGroupAccess } from '@/query/groups'
import { useQueryScope } from '@/query/useQueryScope'
import { useNodesT } from '../nodes/shared/useNodesT'
import { conditionsOf, impossible, isEmpty, judge, lineLabels, nodeLabels, type Labels, type Verdict } from './rules'

const LINK = 'underline underline-offset-2'
const NOTE = 'text-xs text-muted-foreground'

/** At most `max` names, then how many there are: the text takes the same room for five groups and for five hundred. */
function brief(t: TFunction, names: readonly string[], max = 3): string {
  const shown = names.slice(0, max).join(t('nodes.line_labels.group_separator'))
  return names.length > max ? t('nodes.access.names_more', { names: shown, total: names.length, rest: names.length - max }) : shown
}

// Stands for the element while the sentence is translated, so each language decides where it goes.
const HOLE = '\u0001'
/** A translated sentence with an element where its one variable is. */
function Fill({ t, k, name, children }: { t: TFunction; k: string; name: string; children: ReactNode }) {
  const [before, after = ''] = t(k, { [name]: HOLE }).split(HOLE)
  return <>{before}{children}{after}</>
}

function Names({ items, max }: { items: readonly string[]; max: number }) {
  return (
    <span className="mx-0.5 inline-flex max-w-full flex-wrap items-center gap-1 align-middle">
      {items.slice(0, max).map(x => <Badge key={x} variant="secondary" className="max-w-40"><span className="truncate" title={x}>{x}</span></Badge>)}
      {items.length > max && <Badge variant="outline" title={items.slice(max).join(', ')}>+{items.length - max}</Badge>}
    </span>
  )
}

/** A group's condition as one sentence. */
function ConditionSentence({ filter, max = 6 }: { filter: TagFilter; max?: number }) {
  const t = useNodesT()
  const never = impossible(filter)
  let said: ReactNode
  if (filter.all) said = t('nodes.access.conditions.all')
  else if (isEmpty(filter)) said = t('nodes.access.conditions.empty')
  else if (never) said = t(`nodes.access.conditions.never_${never}`)
  else {
    const c = conditionsOf(filter)
    const any = filter.mode === 'any'
    const parts: ReactNode[] = []
    if (c.tags.length) parts.push(<Fill t={t} k={`nodes.access.conditions.${c.tags.length === 1 ? 'tag' : any ? 'tags_any' : 'tags_all'}`} name="names"><Names items={c.tags} max={max} /></Fill>)
    if (c.regions.length) parts.push(<Fill t={t} k="nodes.access.conditions.region" name="names"><Names items={c.regions} max={max} /></Fill>)
    if (c.nodes.length) parts.push(<span title={c.nodes.join(', ')}>{t('nodes.access.conditions.nodes', { count: c.nodes.length })}</span>)
    said = <Fill t={t} k="nodes.access.conditions.sentence" name="parts">{parts.map((p, i) => <Fragment key={i}>{i > 0 && t(`nodes.access.conditions.${any ? 'or' : 'and'}`)}{p}</Fragment>)}</Fill>
  }
  return <span className="leading-7"><Fill t={t} k="nodes.access.conditions.group" name="sentence">{said}</Fill></span>
}

/** Why, in words. */
function reasonOf(t: TFunction, v: Verdict): string {
  const names = (xs: readonly string[]) => brief(t, xs)
  if (v.ok) {
    if (v.about.tags.length) return t('nodes.access.ok.tags', { names: names(v.about.tags) })
    return t(v.about.regions.length || v.about.nodes.length ? 'nodes.access.ok.met' : 'nodes.access.ok.all')
  }
  if (v.gate === 'group' || v.gate === 'server') return t(`nodes.access.why.${v.gate}`)
  const c = v.about
  const parts = [
    c.tags.length > 0 && t(`nodes.access.why.${c.tags.length === 1 ? 'tag_any' : v.any ? 'tags_any' : 'tags_all'}`, { names: names(c.tags) }),
    c.regions.length > 0 && t('nodes.access.why.region', { names: names(c.regions) }),
    c.nodes.length > 0 && t('nodes.access.why.node_address'),
    // One of several conditions being blank does not matter when any of the others would do.
    c.blank > 0 && (!v.any || c.tags.length + c.regions.length + c.nodes.length === 0) && t('nodes.access.why.blank'),
  ].filter(Boolean)
  return t(`nodes.access.why.${v.gate}`, { parts: parts.join(t('nodes.access.why.sep')) })
}

interface Row { id: string; name: string; verdict: Verdict; body: ReactNode }

/** Searchable and paged, so it takes the same room however many entries there are. A reason shows only for the entry opened. */
function CheckList({ rows, placeholder }: { rows: Row[]; placeholder: string }) {
  const t = useNodesT()
  const [show, setShow] = useState<'yes' | 'no'>('yes')
  const [q, setQ] = useState('')
  const [page, setPage] = useState(1)
  const [size, setSize] = useState(5)
  const [row, setRow] = useState<string | null>(null)
  const yes = rows.filter(r => r.verdict.ok).length
  const key = q.trim().toLowerCase()
  // A search looks through both halves: the question is whether this one can, not whether it is on this list.
  const found = rows.filter(r => (key ? r.name.toLowerCase().includes(key) : r.verdict.ok === (show === 'yes')))
  const at = Math.min(page, Math.max(1, Math.ceil(found.length / size)))
  const shown = found.slice((at - 1) * size, at * size)
  const reset = () => { setPage(1); setRow(null) }
  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2">
        <Input className="min-w-40 flex-1" aria-label={placeholder} placeholder={placeholder} value={q}
          onKeyDown={e => { if (e.key === 'Enter') e.preventDefault() }} onChange={e => { setQ(e.target.value); reset() }} />
        {/* The switch's own border takes the quarter rem, so it stands exactly as tall as the box beside it. */}
        {!key && <SegmentedControl className="[&>button]:h-[calc(var(--control-h)-0.25rem)]" aria-label={t('nodes.access.show')} value={show} onChange={v => { setShow(v); reset() }}
          options={[{ value: 'yes', label: t('nodes.access.yes_n', { n: yes }) }, { value: 'no', label: t('nodes.access.no_n', { n: rows.length - yes }) }]} />}
      </div>
      <div className="overflow-hidden rounded-lg border bg-background">
        {shown.map(r => {
          const open = row === r.id || (!!key && found.length === 1)
          const ok = r.verdict.ok
          const word = t(ok ? 'nodes.access.yes' : 'nodes.access.no')
          return (
            <div key={r.id} className="border-b last:border-b-0">
              <button type="button" aria-expanded={open} onClick={() => setRow(open ? null : r.id)}
                className="flex min-h-9 w-full items-center gap-2 px-3 py-1.5 text-left text-sm outline-none hover:bg-muted/50 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset">
                {open ? <ChevronDownIcon className="size-4 shrink-0 text-muted-foreground" /> : <ChevronRightIcon className="size-4 shrink-0 text-muted-foreground" />}
                <span className="min-w-0 flex-1 truncate" title={r.name}>{r.name}</span>
                {ok ? <CheckIcon role="img" className="size-4 shrink-0 text-success" aria-label={word} /> : <XIcon role="img" className="size-4 shrink-0 text-muted-foreground" aria-label={word} />}
              </button>
              {open && (
                <div className="flex flex-col items-start gap-2 px-3 pb-3 pl-9 text-sm">
                  <p data-testid="access-reason" className={cn(ok ? 'text-success' : 'text-destructive')}>{t('nodes.access.verdict', { verdict: word, reason: reasonOf(t, r.verdict) })}</p>
                  {r.body}
                </div>
              )}
            </div>
          )
        })}
        {shown.length === 0 && <p className="p-3 text-center text-sm text-muted-foreground">{t(`nodes.access.${key ? 'not_found' : show === 'yes' ? 'none_yes' : 'none_no'}`)}</p>}
        {found.length > 5 && <DataTablePagination page={at} pageSize={size} total={found.length} shown={shown.length} pageSizeOptions={[5, 10, 25]} onPageChange={setPage} onPageSizeChange={n => { setSize(n); setPage(1) }} />}
      </div>
    </div>
  )
}

/** Adds what is missing to the DRAFT being edited: nothing is stored until the form's own Save. */
function AddTags({ verdict, gain, target, onAdd }: {
  verdict: Verdict
  /** The other groups that would get it too with these tags added. */
  gain: (tags: string[]) => string[]
  target: 'node' | 'line'
  onAdd: (tags: string[]) => void
}) {
  const t = useNodesT()
  const [chosen, setChosen] = useState<string | null>(null)
  // One tag is enough: the first offer is the one that lets in the fewest other groups.
  const choices = verdict.any ? [...verdict.addable].sort((a, b) => gain([a]).length - gain([b]).length) : []
  const add = verdict.any ? [chosen !== null && choices.includes(chosen) ? chosen : choices[0]] : verdict.addable
  const others = gain(add)
  return (
    <>
      <div className="flex flex-wrap items-center gap-2">
        {choices.length > 1 && (
          <NativeSelect aria-label={t('nodes.access.fix.tag')} className="w-40" value={add[0]} onChange={e => setChosen(e.target.value)}>
            {choices.map(x => <option key={x} value={x}>{x}</option>)}
          </NativeSelect>
        )}
        <Button type="button" size="sm" variant="outline" onClick={() => onAdd(add)}>{t(`nodes.access.fix.add_${target}`, { names: brief(t, add) })}</Button>
      </div>
      <p className={NOTE}>{others.length ? t('nodes.access.fix.others', { count: others.length, names: brief(t, others) }) : t('nodes.access.fix.others_none')}</p>
    </>
  )
}

/**
 * Under the labels of a node or a line being edited: how many groups would get it, in one line. Looking a group up,
 * the reason and the fix stay folded until asked for.
 */
export function GroupAccess({ node, line, nodeId, panelId, onAdd }: {
  node: Labels
  /** The line's labels as drafted; absent when the node itself is what is edited. */
  line?: Labels
  nodeId: number
  panelId: number
  onAdd: (tags: string[]) => void
}) {
  const t = useNodesT()
  const { data: groups, isError } = useGroupAccess(useQueryScope())
  const [open, setOpen] = useState(false)
  if (!groups) return isError ? <p data-testid="group-access" className={NOTE}>{t('nodes.access.unknown')}</p> : null

  const ask = (g: GroupAccessRule, more: string[] = []) => {
    const add = (l: Labels): Labels => ({ ...l, tags: [...l.tags, ...more] })
    return line ? judge(g, node, add(line), panelId) : judge(g, add(node), undefined, panelId)
  }
  const fix = (g: GroupAccessRule, v: Verdict): ReactNode => {
    if (v.ok) return null
    if (v.gate === 'group') return <Link className={LINK} to={`/admin/groups/${g.id}?tab=nodes`}>{t('nodes.access.fix.group')}</Link>
    if (v.gate === 'server') return <Link className={LINK} to="/admin/access-control">{t('nodes.access.fix.server')}</Link>
    if (line && v.gate === 'node') return <p className={NOTE}>{t('nodes.access.fix.node_first')} <Link className={LINK} to={`/admin/nodes/${nodeId}?tab=general`}>{t('nodes.access.fix.node')}</Link></p>
    if (v.addable.length === 0) return <p className={NOTE}>{t('nodes.access.fix.not_tags')}</p>
    return <AddTags verdict={v} target={line ? 'line' : 'node'} onAdd={onAdd}
      gain={tags => groups.filter(x => x.id !== g.id && !ask(x).ok && ask(x, tags).ok).map(x => x.name)} />
  }
  const rows = groups.map((g): Row => { const verdict = ask(g); return { id: String(g.id), name: g.name, verdict, body: open && fix(g, verdict) } })
  const ok = rows.filter(r => r.verdict.ok).map(r => r.name)
  return (
    <div className="flex flex-col gap-2" data-testid="group-access">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-sm">
        <span data-testid="group-access-summary" className={ok.length ? 'text-muted-foreground' : 'text-destructive'}>
          {ok.length ? t('nodes.access.summary', { count: ok.length, names: brief(t, ok) }) : t('nodes.access.summary_none')}
        </span>
        <Button type="button" size="sm" variant="outline" aria-expanded={open} onClick={() => setOpen(!open)}>{t(open ? 'nodes.access.collapse' : 'nodes.access.check_group')}</Button>
      </div>
      {open && <CheckList rows={rows} placeholder={t('nodes.access.find_group')} />}
    </div>
  )
}

/** In a group's editor: the drafted condition as a sentence, and the look-up the other way round, folded until asked for. */
export function LineAccess({ filter, groupId, nodes, failed }: { filter: TagFilter; groupId: number | null; nodes: readonly Node[] | undefined; /** The node list could not be read. */ failed: boolean }) {
  const t = useNodesT()
  const [open, setOpen] = useState(false)
  const access = useGroupAccess(useQueryScope())
  // A new group has no allowlist, so nothing is closed to it.
  const saved = groupId === null ? { blocked_panel_ids: [] } : access.data?.find(g => g.id === groupId)
  const unknown = (!nodes && failed) || (!saved && (access.isError || access.isSuccess))
  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-muted/60 p-3 text-sm">
        <span data-testid="group-condition" className="min-w-0"><ConditionSentence filter={filter} /></span>
        {nodes && saved && <Button type="button" size="sm" variant="outline" aria-expanded={open} onClick={() => setOpen(!open)}>{t(open ? 'nodes.access.collapse' : 'nodes.access.check_line')}</Button>}
      </div>
      {unknown && <p className={NOTE}>{t('nodes.access.unknown_lines')}</p>}
      {open && nodes && saved && <CheckList rows={lineRows(t, { tag_filter: filter, blocked_panel_ids: saved.blocked_panel_ids }, nodes)} placeholder={t('nodes.access.find_line')} />}
    </div>
  )
}

/** Every line that is on: what is switched off reaches nobody, whatever its labels. */
function lineRows(t: TFunction, rule: Pick<GroupAccessRule, 'tag_filter' | 'blocked_panel_ids'>, nodes: readonly Node[]): Row[] {
  const row = (n: Node, id: string, name: string, labels?: Labels): Row => {
    const verdict = judge(rule, nodeLabels(n), labels, n.panel_id)
    let body: ReactNode = null
    if (verdict.gate === 'node') body = <Link className={LINK} to={`/admin/nodes/${n.id}?tab=general`}>{t('nodes.access.fix.node')}</Link>
    if (verdict.gate === 'line') body = <Link className={LINK} to={`/admin/nodes/${n.id}`}>{t('nodes.access.fix.line')}</Link>
    if (verdict.gate === 'server') body = <Link className={LINK} to="/admin/access-control">{t('nodes.access.fix.server')}</Link>
    return { id: `${n.id}.${id}`, name, verdict, body }
  }
  return nodes.filter(n => n.enabled && n.kind !== 'separator').flatMap(n => [
    ...(n.hide_direct ? [] : [row(n, 'direct', n.display_name)]),
    ...(n.relays ?? []).filter(r => r.enabled).map(r => {
      const own = r.name || r.address
      return row(n, r.id ?? own, r.only_line_name ? own : `${n.display_name} · ${own}`, lineLabels(n, r))
    }),
  ])
}

/** The node list's "who" column: only a number; the first names are its tooltip. */
export function AccessCount({ node, lineId }: { node?: Node; lineId?: string }) {
  const t = useNodesT()
  const { data: groups, isError } = useGroupAccess(useQueryScope())
  if (!node) return null
  if (!groups) return isError ? <span className="text-muted-foreground" title={t('nodes.access.unknown')}>—</span> : null
  const relay = lineId && lineId !== 'direct' ? node.relays?.find(r => r.id === lineId) : undefined
  const ok = groups.filter(g => judge(g, nodeLabels(node), relay && lineLabels(node, relay), node.panel_id).ok).map(g => g.name)
  return ok.length
    ? <span className="tabular-nums" title={brief(t, ok, 8)}>{t('nodes.access.groups', { count: ok.length })}</span>
    : <span className="text-muted-foreground">{t('nodes.access.nobody')}</span>
}
