import { useMemo } from 'react'
import { Link } from 'react-router'
import type { ColumnDef } from '@tanstack/react-table'
import type { NodeTrafficRow, ServerTrafficRow, TrafficFigures, TrafficRow } from '@/api/traffic'
import { AsyncButton } from '@/components/common/AsyncButton'
import { DataTable } from '@/components/data/DataTable'
import { NativeSelect } from '@/components/ui/native-select'
import { Label } from '@/components/ui/label'
import { IconRefresh } from '@/lib/icons'
import { bytesToHuman } from '@/utils/trafficBytes'
import { useAdminT } from './useAdminT'

export const RANK_LIMITS = [10, 20, 50] as const

const NUM = 'whitespace-nowrap tabular-nums'

/**
 * A row of the node rank. A landing with tunnel lines or measured forward lines is a parent; under it come its own
 * listener and one row per tunnel line, which together are the parent's figures. The listener counts everything that
 * reaches the landing directly or through a forwarded line. Where an entry server measures a forward line, the
 * listener's row is split instead: one row per measured forward line, and one for what is left (direct use and the
 * lines nothing measures). Every other row has no parts.
 */
interface NodeRankRow extends TrafficFigures {
  id: string
  kind: 'node' | 'own' | 'forward' | 'line' | 'orphan-line'
  name: string
  panel: string
  region: string
  parts?: NodeRankRow[]
}

function nodeRankRows(rows: readonly NodeTrafficRow[], t: (k: string, o?: Record<string, unknown>) => string): NodeRankRow[] {
  const figures = (r: TrafficFigures): TrafficFigures => ({ permanent_total_bytes: r.permanent_total_bytes, period_used_bytes: r.period_used_bytes, today_used_bytes: r.today_used_bytes })
  return rows.map(r => {
    if (r.tunnel_line) {
      // A tunnel listener whose landing is not in the list: still read as that landing's line, never by its hidden name.
      return { ...figures(r), id: String(r.node_id), kind: 'orphan-line' as const, panel: r.panel_name, region: r.region,
        name: t('traffic.node_tunnel_line', { parent: r.parent_name ?? `#${r.parent_node_id ?? 0}`, line: r.line_name ?? '' }) }
    }
    const row: NodeRankRow = { ...figures(r), id: String(r.node_id), kind: 'node', name: r.display_name, panel: r.panel_name, region: r.region }
    if (r.own && (r.lines?.length || r.forwards?.length)) {
      const split = r.direct && r.forwards?.length
      row.parts = [
        split
          ? { ...figures(r.direct!), id: `${r.node_id}:own`, kind: 'own', name: t('traffic.node_direct'), panel: r.panel_name, region: '' }
          : { ...figures(r.own), id: `${r.node_id}:own`, kind: 'own', name: t('traffic.node_own'), panel: r.panel_name, region: '' },
        // A forward line is measured on its entry server, so that is the server its row names.
        ...(r.forwards ?? []).map(f => ({ ...figures(f), id: `${r.node_id}:fwd:${f.line_id}`, kind: 'forward' as const, name: t('traffic.node_forward', { line: f.line_name }), panel: f.entry_panel_name, region: '' })),
        ...(r.lines ?? []).map(l => ({ ...figures(l), id: String(l.node_id), kind: 'line' as const, name: t('traffic.node_line', { line: l.line_name ?? '' }), panel: l.panel_name, region: '' })),
      ]
    }
    return row
  })
}

/**
 * The leaderboard: the heaviest users or nodes of the current period. The server decides the order, so
 * no column sorts; the table shows the whole list (at most 50) without paging. A user's name opens that
 * user's trend.
 */
export function RankTab({ scope, userRows, nodeRows, serverRows, limit, onLimit, loading, failed, fetching, onRefresh }: {
  scope: 'user' | 'node' | 'server'
  userRows: TrafficRow[]
  nodeRows: NodeTrafficRow[]
  serverRows: ServerTrafficRow[]
  limit: number
  onLimit: (n: number) => void
  loading: boolean
  failed: boolean
  fetching: boolean
  onRefresh: () => unknown
}) {
  const t = useAdminT()

  const userColumns = useMemo<ColumnDef<TrafficRow, any>[]>(() => [
    { id: 'rank', header: t('traffic.rank_table.rank'), enableSorting: false,
      meta: { label: t('traffic.rank_table.rank'), hideable: false, className: 'w-12 text-muted-foreground tabular-nums' }, cell: c => c.row.index + 1 },
    { id: 'upn', header: t('traffic.rank_table.upn'), enableSorting: false,
      meta: { label: t('traffic.rank_table.upn'), hideable: false, className: 'max-w-0 w-full' },
      cell: c => (
        <Link to={`/admin/traffic?user=${c.row.original.user_id}`} className="block truncate font-medium hover:underline" title={c.row.original.upn}>{c.row.original.upn}</Link>
      ) },
    { id: 'period', header: t('traffic.rank_table.period_used'), enableSorting: false,
      meta: { label: t('traffic.rank_table.period_used'), align: 'right', className: NUM }, cell: c => bytesToHuman(c.row.original.period_used_bytes) },
    { id: 'today', header: t('traffic.rank_table.today_used'), enableSorting: false,
      meta: { label: t('traffic.rank_table.today_used'), align: 'right', className: NUM }, cell: c => bytesToHuman(c.row.original.today_used_bytes) },
    { id: 'permanent', header: t('traffic.rank_table.permanent'), enableSorting: false,
      meta: { label: t('traffic.rank_table.permanent'), align: 'right', className: NUM }, cell: c => bytesToHuman(c.row.original.permanent_total_bytes) },
  ], [t])

  const nodeTree = useMemo(() => nodeRankRows(nodeRows, t), [nodeRows, t])
  // The name leads so the tree's expander sits beside it; the rank is the muted number in front, on top-level rows.
  const nodeColumns = useMemo<ColumnDef<NodeRankRow, any>[]>(() => [
    { id: 'name', header: t('traffic.node_table.name'), enableSorting: false,
      // No max-w-0 here: with the expander and the rank in the same cell, a cell allowed to shrink to nothing left the
      // name no room at all on a narrow screen. The name keeps a floor and truncates past a ceiling; the frame scrolls.
      meta: { label: t('traffic.node_table.name'), hideable: false, className: 'md:w-2/5' },
      cell: c => {
        const r = c.row.original
        return (
          <span className="flex max-w-80 min-w-36 items-baseline gap-2 xl:max-w-136">
            {/* A part has no rank number; the spacer keeps its name to the right of the landing's, not left of it. */}
            {c.row.depth === 0
              ? <span className="w-6 shrink-0 text-muted-foreground tabular-nums">{c.row.index + 1}</span>
              : <span className="w-3 shrink-0" aria-hidden />}
            <span className={c.row.depth === 0 ? 'block truncate font-medium' : 'block truncate text-muted-foreground'} title={r.name}>{r.name}</span>
          </span>
        )
      } },
    { id: 'panel', header: t('traffic.node_table.panel'), enableSorting: false,
      meta: { label: t('traffic.node_table.panel'), className: 'max-w-0 w-1/5 text-muted-foreground' },
      cell: c => <span className="block truncate" title={c.row.original.panel}>{c.row.original.panel}</span> },
    { id: 'region', header: t('traffic.node_table.region'), enableSorting: false,
      meta: { label: t('traffic.node_table.region'), className: 'whitespace-nowrap' }, cell: c => c.row.original.region },
    { id: 'period', header: t('traffic.node_table.month_used'), enableSorting: false,
      meta: { label: t('traffic.node_table.month_used'), align: 'right', className: NUM }, cell: c => bytesToHuman(c.row.original.period_used_bytes) },
    { id: 'today', header: t('traffic.rank_table.today_used'), enableSorting: false,
      meta: { label: t('traffic.rank_table.today_used'), align: 'right', className: NUM }, cell: c => bytesToHuman(c.row.original.today_used_bytes) },
    { id: 'permanent', header: t('traffic.rank_table.permanent'), enableSorting: false,
      meta: { label: t('traffic.rank_table.permanent'), align: 'right', className: NUM }, cell: c => bytesToHuman(c.row.original.permanent_total_bytes) },
  ], [t])

  const serverColumns = useMemo<ColumnDef<ServerTrafficRow, any>[]>(() => [
    { id: 'rank', header: t('traffic.rank_table.rank'), enableSorting: false,
      meta: { label: t('traffic.rank_table.rank'), hideable: false, className: 'w-12 text-muted-foreground tabular-nums' }, cell: c => c.row.index + 1 },
    { id: 'name', header: t('traffic.server_table.name'), enableSorting: false,
      meta: { label: t('traffic.server_table.name'), hideable: false, className: 'md:w-2/5' },
      cell: c => (
        <Link to={`/admin/traffic?scope=server&server=${c.row.original.panel_id}`} className="block max-w-80 min-w-28 truncate font-medium hover:underline xl:max-w-136" title={c.row.original.name}>{c.row.original.name}</Link>
      ) },
    { id: 'listeners', header: t('traffic.server_table.listeners'), enableSorting: false,
      meta: { label: t('traffic.server_table.listeners'), className: 'whitespace-nowrap text-muted-foreground' },
      cell: c => {
        const r = c.row.original
        return r.lines_count > 0
          ? t('traffic.server_table.listeners_with_lines', { nodes: r.nodes_count, lines: r.lines_count })
          : t('traffic.server_table.listeners_nodes', { nodes: r.nodes_count })
      } },
    // What the server relayed for other servers' nodes, this month. Beside its own figures, not in them: the landing
    // servers count those bytes. A server that is no forward's entry and relayed nothing has nothing measured here,
    // so a dash, not a zero.
    { id: 'forwarded', header: t('traffic.server_table.forwarded'), enableSorting: false,
      meta: { label: t('traffic.server_table.forwarded'), align: 'right', className: `${NUM} text-muted-foreground` },
      cell: c => {
        const r = c.row.original
        const f = r.forwarded
        if (!f || (!r.forwards_count && !f.period_used_bytes && !f.today_used_bytes)) return '—'
        return <span title={t('traffic.server_table.forwarded_title', { count: r.forwards_count ?? 0, today: bytesToHuman(f.today_used_bytes) })}>{bytesToHuman(f.period_used_bytes)}</span>
      } },
    { id: 'period', header: t('traffic.node_table.month_used'), enableSorting: false,
      meta: { label: t('traffic.node_table.month_used'), align: 'right', className: NUM }, cell: c => bytesToHuman(c.row.original.period_used_bytes) },
    { id: 'today', header: t('traffic.rank_table.today_used'), enableSorting: false,
      meta: { label: t('traffic.rank_table.today_used'), align: 'right', className: NUM }, cell: c => bytesToHuman(c.row.original.today_used_bytes) },
    { id: 'permanent', header: t('traffic.rank_table.permanent'), enableSorting: false,
      meta: { label: t('traffic.rank_table.permanent'), align: 'right', className: NUM }, cell: c => bytesToHuman(c.row.original.permanent_total_bytes) },
  ], [t])

  const common = { pagination: false as const, loading, error: failed, onRetry: () => void onRefresh(), maxHeight: null }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-end gap-x-3 gap-y-3">
        {/* Servers are listed whole: there are a handful, and the list is "the servers", not "the top N". */}
        {scope !== 'server' && (
          <div className="min-w-0">
            <Label htmlFor="traffic-limit" className="mb-1.5">{t('traffic.rank_limit')}</Label>
            <NativeSelect id="traffic-limit" className="w-36" value={limit} onChange={e => onLimit(Number(e.target.value))}>
              {RANK_LIMITS.map(n => <option key={n} value={n}>{t(`traffic.limit.${n}`)}</option>)}
            </NativeSelect>
          </div>
        )}
        {/* The button's wait is the query's fetching state, not isPending: that is false once data exists,
            so a refetch on a slow link would look like a click that did nothing. */}
        <AsyncButton variant="outline" icon={<IconRefresh />} pending={fetching} onClick={onRefresh}>{t('traffic.refresh')}</AsyncButton>
      </div>
      {/* Under the controls, at the table's width: beside them it wrapped into a tall narrow column. */}
      <p className="text-xs text-muted-foreground">
        {t('traffic.rank_note')}{scope === 'server' && <> {t('traffic.server_note')} {t('traffic.server_forwarded_note')}</>}{scope === 'node' && <> {t('traffic.node_note')}</>}
      </p>
      {scope === 'user'
        ? <DataTable tableId="admin.traffic.rankUsers" aria-label={t('traffic.tab_rank')} data={userRows} columns={userColumns} getRowId={r => String(r.user_id)} columnMenu={false} {...common} />
        : scope === 'server'
          ? <DataTable tableId="admin.traffic.rankServers" aria-label={t('traffic.tab_rank')} data={serverRows} columns={serverColumns} getRowId={r => String(r.panel_id)} columnMenu={false} {...common} />
          : <DataTable tableId="admin.traffic.rankNodes" aria-label={t('traffic.tab_rank')} data={nodeTree} columns={nodeColumns} getRowId={r => r.id} getSubRows={r => r.parts} rowLabel={r => r.name} columnMenu={false} {...common} />}
    </div>
  )
}
