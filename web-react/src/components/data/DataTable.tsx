import { memo, useEffect, useId, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type KeyboardEvent, type MouseEvent, type ReactNode } from 'react'
import {
  flexRender, getCoreRowModel, getExpandedRowModel, getPaginationRowModel, getSortedRowModel, useReactTable,
  type ColumnDef, type ColumnSizingState, type ExpandedState, type Row, type SortingState, type VisibilityState,
} from '@tanstack/react-table'
import {
  ArrowDownIcon, ArrowUpDownIcon, ArrowUpIcon, ChevronRightIcon, GripVerticalIcon, SearchXIcon,
} from 'lucide-react'
import { EmptyState } from '@/components/feedback/EmptyState'
import { ErrorState } from '@/components/feedback/ErrorState'
import { Checkbox } from '@/components/ui/checkbox'
import { Skeleton } from '@/components/ui/skeleton'
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { useMediaQuery } from '@/hooks/useMediaQuery'
import { useSpacedT } from '@/i18n/spacing'
import { cn } from '@/lib/utils'
import { BulkActionBar } from './BulkActionBar'
import { ColumnMenu, columnLabel } from './ColumnMenu'
import { DataTablePagination } from './DataTablePagination'
import { MAX_COLUMN_WIDTH, MIN_COLUMN_WIDTH, loadColumnWidths, saveColumnWidths, type ColumnWidths } from './columnWidths'
import { ResizeHandle } from './ResizeHandle'
import { DEFAULT_PAGE_SIZE, clampPage, compareCells, makeCollator } from './dataTableLogic'
import type { BulkContext, DataTableProps, PageChangeReason, RowOptions } from './dataTableTypes'
import { IconButton } from '@/components/common/IconButton'
import { TOUCH_HEIGHT } from '@/components/common/touchTarget'
import { useRowReorder } from './useRowReorder'
import { useWindowedRows } from './useWindowedRows'
import { renderPlan, shouldWindow } from './windowing'

// Anything inside a row that does its own thing on click or on keys: a click or
// Enter there must not also open the row.
const OWN_CLICK = 'a,button,input,select,textarea,label,[role="checkbox"],[role="combobox"],[role="menuitem"],[role="switch"],[data-no-row-click]'

// Widths of the leading columns, so the first data column can stick right after them.
const DRAG_W = 2 // rem
// The select column must render at exactly this width: the sticky columns after
// it are offset by it. On a coarse pointer its checkbox grows to a 32px touch
// box, which with the table's 16px edge inset would make 48px, so the select
// cells drop back to 8px there (`pointer-coarse:first:pl-2`); the box centres
// the 16px mark, which still sits 16px from the border.
const SELECT_W = 2.5 // rem

// A pinned cell must be opaque (scrolled content passes behind it) AND look exactly like the rest of its row. So the
// ROW carries an opaque background for every state (the tint is mixed into the card colour, never a translucent
// overlay) and a pinned cell just takes it with `bg-inherit`: it cannot drift from the row on hover, selected,
// highlighted, active, pending or dimmed, because it has no colour of its own.
const ROW_BG = 'bg-card hover:bg-[color-mix(in_oklab,var(--muted)_50%,var(--card))] data-[state=selected]:bg-muted'
const PIN_BG = 'bg-inherit'
// The separator of the pinned columns: only once the table really is scrolled sideways (the frame gets data-hscrolled).
const PIN_EDGE = 'group-data-[hscrolled=true]/frame:shadow-[1px_0_0_var(--border),8px_0_8px_-6px_rgb(0_0_0/0.25)]'
const HEAD_BG = 'bg-[color-mix(in_oklab,var(--muted),var(--card)_40%)]'
const EMPTY_OPTIONS: RowOptions = {}

function useControlled<V>(value: V | undefined, onChange: ((v: V) => void) | undefined, initial: V): [V, (v: V) => void] {
  const [own, setOwn] = useState(initial)
  const controlled = value !== undefined
  return [controlled ? value : own, (v: V) => { if (!controlled) setOwn(v); onChange?.(v) }]
}

function columnIdOf<T>(def: ColumnDef<T, never>): string | undefined {
  if (def.id) return def.id
  return 'accessorKey' in def && def.accessorKey !== undefined ? String(def.accessorKey) : undefined
}

/**
 * The shared table: TanStack Table for the model, components/ui/table for the
 * markup, and everything a list page needs around it.
 *
 * TWO DATA MODES. `client` (default): `data` is every row; sorting and paging
 * happen here, and the caller filters beforehand (filterRows). `server`: `data`
 * is the page the API returned; sorting and paging are the caller's, reported
 * through onSortingChange / onPageChange / onPageSizeChange, and `total` is the
 * count across pages. Paging and sorting state can be held by the caller (pass
 * page, pageSize, sorting, ...) or left to the table; the same goes for column
 * visibility, selection and expansion, so a page that wants none of it passes
 * nothing. Page numbers are 1-based, as in the URL and the API.
 *
 * PAGE CORRECTIONS. If the page asked for no longer exists (rows were deleted),
 * the table asks for the last one that does, with reason 'correction' so a
 * URL-backed page can REPLACE rather than push. It never corrects while loading or
 * while the total is unknown: a deep link to page 3 must still be page 3 when the
 * first response arrives.
 *
 * SELECTION is by row id and outlives paging and filtering. The bulk bar counts
 * every selected id and says how many are not on screen, with a button to drop
 * them; the bulk callback gets all the ids, and the rows `data` still holds.
 *
 * COLUMNS MUST BE STABLE. Pass `columns` from module scope or `useMemo`: a new array
 * every render makes TanStack rebuild the column model and defeats the row memo (see
 * DataTableBase.columns). Nothing breaks, it just gets slow as the list grows or the
 * parent re-renders often.
 *
 * WINDOWED RENDERING. EVERY row, separator and full-width rows included, must have the same
 * height here: the spacer arithmetic assumes one pitch. A list that can cross 200 rows by
 * filtering or growth should pass `maxHeight={null}`, or its scroll model flips between the
 * page and a 70dvh box as it crosses the threshold. With `pagination={false}` and more than 200 rows (WINDOW_THRESHOLD)
 * the body draws only the rows near the viewport, between two blank spacer rows, so a list of
 * thousands stays cheap to render, scroll and reorder. Rows then have ONE fixed height (the
 * density's --row-h, measured): keep a cell to one line, because a taller row would throw the
 * spacer arithmetic off. The table stays a table for assistive technology: `aria-rowcount`
 * is the whole list and each drawn row carries its real `aria-rowindex`. The PAGE is the
 * scroller (the header sticks below `--shell-bar-h`, the app shell's bar), unless `maxHeight`
 * is given, which makes the table its own scroll box; in that mode, or inside an ancestor
 * that scrolls, the nearest scroller is used. KNOWN LIMIT: because the page scrolls, the frame
 * clips horizontally (`overflow-x: clip`) and a table wider than its frame cannot be scrolled
 * sideways. CSS has no clean way to have both: any `overflow-x` other than visible/clip makes
 * the frame a scroll container too, and the sticky header would then stick to the frame, which
 * never scrolls vertically, instead of to the page. A wide table must fit its columns, or be
 * given a `maxHeight` (its own scroll box scrolls both ways). A row that holds focus, is the tab stop, or is being dragged stays
 * drawn wherever it is, so focus is never lost to scrolling. Column widths are measured once
 * from the first rows drawn and then frozen (fixed table layout) so they cannot change as rows
 * enter and leave; content wider than its column is clipped, and a change of the visible
 * columns or of the table's width measures again. NOT DONE in windowed mode: the browser's
 * find-in-page cannot see rows that are not drawn (offer your own search and
 * `handleRef.scrollToRow`), and the phone card layout is not windowed.
 *
 * COLUMN WIDTHS. By default the browser fits every column to its content (auto table layout), so
 * nothing short is cut off. A column that holds free text (a name, a path, a URL) may carry
 * `meta.className` classes that let it truncate with an ellipsis (the full text goes in `title`);
 * short labels, statuses, numbers and dates never should. An admin can resize any column that has a
 * header by dragging the right edge of its header, or with the arrow keys on the focused edge (16px,
 * Shift 64px); a double click or Home gives it back its fitted width, and "Reset column widths" in the
 * Columns menu clears the table (a table with `columnMenu={false}` has only the handle). Widths are kept in
 * localStorage under `psp.colWidths.v1.<tableId>` (give every call site a stable `tableId`; without one the
 * widths last for the visit).
 *
 * Once any width is set the table switches to FIXED layout with a <colgroup>: the other columns are held at the
 * width they were fitted to at the last measurement (the header cells while the rows are drawn, planned with the
 * frame's clientWidth, the room without its own scrollbar). One column takes the leftover room, so every real
 * column can be made narrower and stays that width: the actions column (no header text, right-aligned) when it is
 * last, and otherwise an empty trailing column (a <col> plus a real, empty, aria-hidden cell in the header and in
 * every row, so backgrounds paint across it). The table is as wide as its frame and never narrower than its
 * columns (min-width); past that the frame scrolls sideways. It measures again when the visible columns change,
 * when the frame's border box changes width (a scrollbar appearing is not that; a frame that was hidden and gets a
 * width is), and when the rows change: for a normal table whenever `data` is a new array (a refetch can make a cell
 * longer), for a windowed one only when the row count or the first or last id changes (never on scroll, and a poll
 * that edits an off-screen row does not refit it to whatever rows are drawn). A windowed list has always been frozen
 * this way (see above); the resizing just feeds it. A table clipped sideways (windowed, page scroll) cannot scroll
 * to a column that does not fit: a column cannot be dragged wider than the room left, and saved widths that no
 * longer fit are scaled down to fit when drawn (the stored values are kept).
 *
 * ROW OVERRIDES (rowOptions): a row can render as a full-width separator, be
 * excluded from selection or opening, and carry a dimmed / pending state, a class
 * and attributes. onRowHover and highlightedIds let a page light up related rows.
 */
export function DataTable<T>(props: DataTableProps<T>) {
  const {
    data, columns, getRowId, mode = 'client', total: serverTotal, pagination = true, pageSizeOptions,
    columnMenu = true, selectable, rowLabel, bulkActions, onRowOpen, activeRowId, rowClassName, toolbar,
    loading, error, onRetry, empty, onReorder, getSubRows, defaultExpanded, renderCard, maxHeight: maxHeightProp, className, flush = false,
    rowOptions, onRowHover, highlightedIds, relatedIds, tableId,
  } = props
  const { t, i18n } = useSpacedT()
  const server = mode === 'server'

  // ---- state: each piece is the caller's if they pass it, the table's otherwise ----
  const [page, setPageRaw] = useControlled<number>(props.page, undefined, 1)
  const setPage = (p: number, reason: PageChangeReason = 'user') => {
    if (props.page === undefined) setPageRaw(p)
    props.onPageChange?.(p, reason)
  }
  const [pageSize, setPageSize] = useControlled(props.pageSize, props.onPageSizeChange, DEFAULT_PAGE_SIZE)
  const [sorting, setSorting] = useControlled<SortingState>(props.sorting, props.onSortingChange, [])
  const initialVisibility = useMemo(() => {
    const v: VisibilityState = {}
    for (const def of columns) {
      const id = columnIdOf(def as ColumnDef<T, never>)
      if (id && def.meta?.defaultHidden) v[id] = false
    }
    return v
    // Only the first render's columns decide the starting visibility.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  const [chosenVisibility, setVisibility] = useControlled<VisibilityState>(props.columnVisibility, props.onColumnVisibilityChange, initialVisibility)
  // A caller that holds the state (useTableViewState) starts from {} and would
  // otherwise show defaultHidden columns; explicit choices still win.
  const visibility = useMemo(() => ({ ...initialVisibility, ...chosenVisibility }), [initialVisibility, chosenVisibility])
  const [selection, setSelection] = useControlled<Record<string, boolean>>(props.selection, props.onSelectionChange, {})
  const [expanded, setExpanded] = useControlled<ExpandedState>(props.expanded, props.onExpandedChange, defaultExpanded ? true : {})

  const tree = getSubRows !== undefined
  const total = server ? (serverTotal ?? data.length) : data.length
  // Until the first response there is no total to measure the page against.
  const settled = !loading && (!server || serverTotal !== undefined)
  const effectivePage = pagination && settled ? clampPage(page, total, pageSize) : page

  useEffect(() => {
    if (pagination && settled && page !== effectivePage) props.onPageChange?.(effectivePage, 'correction')
    if (pagination && settled && page !== effectivePage && props.page === undefined) setPageRaw(effectivePage)
    // The callbacks are recreated each render; the page numbers are the trigger.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [page, effectivePage, pagination, settled])

  // Text sorts with the UI language's collation (pinyin under zh), numbers as
  // numbers, empties last in both directions; see compareCells.
  const collator = useMemo(() => makeCollator(i18n.language), [i18n.language])
  const sortingRef = useRef(sorting)
  sortingRef.current = sorting

  const paginationState = useMemo(
    () => ({ pageIndex: Math.max(effectivePage, 1) - 1, pageSize: pagination ? pageSize : Math.max(data.length, 1) }),
    [effectivePage, pageSize, pagination, data.length],
  )
  // Widths the admin chose, per column id. Reloaded when the table id changes (one component instance can
  // show two tables, RankTab does), by the "adjust state while rendering" pattern.
  const [widthState, setWidthState] = useState(() => ({ id: tableId, w: loadColumnWidths(tableId) }))
  let userWidths: ColumnWidths = widthState.w
  if (widthState.id !== tableId) {
    userWidths = loadColumnWidths(tableId)
    setWidthState({ id: tableId, w: userWidths })
  }
  const widthsRef = useRef(userWidths)
  widthsRef.current = userWidths
  const updateWidths = (updater: (prev: ColumnWidths) => ColumnWidths, commit: boolean) => {
    const next = updater(widthsRef.current)
    widthsRef.current = next
    setWidthState({ id: tableId, w: next })
    if (commit) saveColumnWidths(tableId, next)
  }

  const table = useReactTable<T>({
    data: data as T[],
    columns,
    getRowId,
    state: {
      sorting,
      columnVisibility: visibility,
      rowSelection: selection,
      expanded,
      pagination: paginationState,
      columnSizing: userWidths as ColumnSizingState,
    },
    enableColumnResizing: true,
    columnResizeMode: 'onChange',
    onColumnSizingChange: u => updateWidths(prev => (typeof u === 'function' ? u(prev as ColumnSizingState) : u) as ColumnWidths, true),
    defaultColumn: {
      minSize: MIN_COLUMN_WIDTH,
      maxSize: MAX_COLUMN_WIDTH,
      // false: undefined is an ordinary value to compareCells, not tanstack's flip-with-direction default.
      sortUndefined: false,
      sortingFn: (a, b, id) => compareCells(a.getValue(id), b.getValue(id), sortingRef.current.find(x => x.id === id)?.desc === true, collator),
    },
    onSortingChange: u => setSorting(typeof u === 'function' ? u(sorting) : u),
    onColumnVisibilityChange: u => setVisibility(typeof u === 'function' ? u(visibility) : u),
    onRowSelectionChange: u => setSelection(typeof u === 'function' ? u(selection) : u),
    onExpandedChange: u => setExpanded(typeof u === 'function' ? u(expanded) : u),
    getCoreRowModel: getCoreRowModel(),
    getSortedRowModel: server ? undefined : getSortedRowModel(),
    // Also when pagination is off: with paginateExpandedRows false, tanstack applies
    // row expansion inside the pagination model, so leaving it out loses tree children.
    getPaginationRowModel: server ? undefined : getPaginationRowModel(),
    getExpandedRowModel: tree ? getExpandedRowModel() : undefined,
    getSubRows,
    manualSorting: server,
    manualPagination: server,
    paginateExpandedRows: false,
    enableSubRowSelection: false,
    enableMultiSort: false,
    // First click is ascending for every column, numbers included (tanstack
    // guesses descending for numbers), so the arrow always means the same thing.
    sortDescFirst: false,
  })

  const rows = table.getRowModel().rows
  const topLevelShown = tree ? rows.filter(r => r.depth === 0).length : rows.length
  const rowIds = useMemo(() => rows.map(r => r.id), [rows])
  const visibleColumns = table.getVisibleLeafColumns()
  const optsOf = (row: Row<T>): RowOptions => rowOptions?.(row.original) ?? EMPTY_OPTIONS
  const canSelect = (row: Row<T>) => selectable === true && optsOf(row).selectable !== false
  const canOpen = (row: Row<T>) => onRowOpen !== undefined && optsOf(row).openable !== false
  const nameOf = (row: Row<T>) => rowLabel?.(row.original) ?? row.id
  const highlighted = useMemo(() => new Set(highlightedIds ?? []), [highlightedIds])
  const related = useMemo(() => new Set(relatedIds ?? []), [relatedIds])

  // ---- selection ----
  const selectedIds = Object.keys(selection).filter(id => selection[id])
  const shownIds = new Set(rowIds)
  const hiddenIds = selectedIds.filter(id => !shownIds.has(id))
  const coreById = table.getCoreRowModel().rowsById
  const selectableRows = rows.filter(canSelect)
  const allOnPage = selectableRows.length > 0 && selectableRows.every(r => selection[r.id])
  const someOnPage = selectableRows.some(r => selection[r.id])
  const toggleAll = (on: boolean) => {
    const next = { ...selection }
    for (const r of selectableRows) { if (on) next[r.id] = true; else delete next[r.id] }
    setSelection(next)
  }
  const clear = () => setSelection({})
  const clearHidden = () => {
    const next = { ...selection }
    for (const id of hiddenIds) delete next[id]
    setSelection(next)
  }
  const bulkCtx: BulkContext<T> = {
    ids: selectedIds,
    loadedRows: selectedIds.map(id => coreById[id]?.original).filter((r): r is T => r !== undefined),
    hiddenCount: hiddenIds.length,
    clear,
    clearHidden,
  }

  const phone = useMediaQuery('(max-width: 767px)')
  const cards = phone && renderCard !== undefined
  const showError = error !== undefined && error !== null && error !== false

  // ---- windowing ----
  const bodyRef = useRef<HTMLTableSectionElement>(null)
  const headRef = useRef<HTMLTableSectionElement>(null)
  const headRowRef = useRef<HTMLTableRowElement>(null)
  const frameRef = useRef<HTMLDivElement>(null)
  const windowed = !cards && !showError && shouldWindow(rows.length, pagination)
  // The page scrolls unless the caller gave a height (see DataTableBase.maxHeight).
  const maxHeight = maxHeightProp === undefined ? (windowed ? null : '70dvh') : maxHeightProp
  const ownScroller = maxHeight !== null
  const win = useWindowedRows({ enabled: windowed, count: rows.length, ownScroller, frameRef, bodyRef, headRef })
  const indexOfId = useMemo(() => new Map(rowIds.map((id, i) => [id, i])), [rowIds])
  const revealIndex = (i: number, align?: 'nearest' | 'center') => {
    if (windowed) return win.scrollToIndex(i, align)
    const id = rowIds[i]
    const el = id === undefined ? null : bodyRef.current?.querySelector<HTMLElement>(`[data-id="${CSS.escape(id)}"]`)
    if (!el) return false
    el.scrollIntoView?.({ block: align === 'center' ? 'center' : 'nearest' })
    return true
  }
  useImperativeHandle(props.handleRef, () => ({
    scrollToRow: (id, opts) => { const i = indexOfId.get(id); return i === undefined ? false : revealIndex(i, opts?.align) },
  }))

  // ---- reorder ----
  const headId = useId()
  const hintId = `${useId()}-reorder-hint`
  const reasonId = `${useId()}-reorder-reason`
  const reorderCol = onReorder !== undefined
  const blocked: 'sorted' | 'tree' | 'paged' | 'custom' | null = !reorderCol ? null
    : tree ? 'tree'
      : (pagination !== false || server) ? 'paged'
        : sorting.length > 0 ? 'sorted'
          : props.reorderBlockedReason ? 'custom' : null
  const blockedText = blocked === 'custom' ? props.reorderBlockedReason! : blocked ? t(`ui.data.reorder_blocked_${blocked}`) : ''
  useEffect(() => {
    if (reorderCol && (pagination !== false || server)) {
      console.error('DataTable: onReorder needs pagination={false} and client mode: a reorder is reported relative to the rows on screen, so on a page (or a server page) the last slot would move the row to the end of the whole list.')
    }
  }, [reorderCol, pagination, server])
  const reorder = useRowReorder({
    enabled: reorderCol && blocked === null,
    ids: rowIds,
    nameOf: id => { const r = rows.find(x => x.id === id); return r ? nameOf(r) : id },
    onReorder,
    bodyRef,
    scrollRef: frameRef,
    geometry: windowed ? win.geometry : undefined,
    reveal: i => { revealIndex(i) },
  })

  // ---- row focus and keys ----
  const [tabId, setTabId] = useState<string | null>(null)
  // Windowed: with no tab stop chosen yet it is the first row in view, not row 0, or Tab
  // from the header would jump the page back to the top.
  const tabStop = tabId !== null && indexOfId.has(tabId) ? tabId : rowIds[windowed ? win.first : 0]
  // The row holding focus inside (a checkbox, a menu button) and one a key press is about to focus.
  const [focusId, setFocusId] = useState<string | null>(null)
  const pendingFocus = useRef<string | null>(null)
  const focusRowAt = (i: number) => {
    const id = rowIds[i]
    if (id === undefined) return
    win.scrollToIndex(i)
    const el = bodyRef.current?.querySelector<HTMLElement>(`[data-id="${CSS.escape(id)}"]`)
    if (el) el.focus({ preventScroll: true })
    else { pendingFocus.current = id; setTabId(id) }
  }
  useLayoutEffect(() => {
    const id = pendingFocus.current
    if (id === null) return
    if (!indexOfId.has(id)) { pendingFocus.current = null; return }
    const el = bodyRef.current?.querySelector<HTMLElement>(`[data-id="${CSS.escape(id)}"]`)
    if (el) { pendingFocus.current = null; el.focus({ preventScroll: true }) }
  })
  const interactive = onRowOpen !== undefined || selectable === true || tree

  const onRowKeyDown = (e: KeyboardEvent<HTMLElement>, row: Row<T>) => {
    // Only when the row itself has focus: keys typed into an input or a menu in a cell are theirs.
    if (e.target !== e.currentTarget || e.defaultPrevented) return
    const el = e.currentTarget
    if (e.key === 'Enter' && canOpen(row)) { e.preventDefault(); onRowOpen!(row.original); return }
    if (e.key === ' ' && canSelect(row)) { e.preventDefault(); row.toggleSelected(); return }
    if (tree && e.key === 'ArrowRight' && row.getCanExpand() && !row.getIsExpanded()) { e.preventDefault(); row.toggleExpanded(true); return }
    if (tree && e.key === 'ArrowLeft') {
      e.preventDefault()
      if (row.getIsExpanded()) row.toggleExpanded(false)
      else if (row.getParentRow() && windowed) focusRowAt(indexOfId.get(row.getParentRow()!.id) ?? 0)
      else if (row.getParentRow()) el.parentElement?.querySelector<HTMLElement>(`[data-id="${CSS.escape(row.getParentRow()!.id)}"]`)?.focus()
      return
    }
    if (windowed && (e.key === 'ArrowDown' || e.key === 'ArrowUp' || e.key === 'Home' || e.key === 'End')) {
      // The neighbouring row may not be drawn: move by index, not by sibling.
      e.preventDefault()
      const at = indexOfId.get(row.id) ?? 0
      const to = e.key === 'Home' ? 0 : e.key === 'End' ? rows.length - 1 : at + (e.key === 'ArrowDown' ? 1 : -1)
      if (to >= 0 && to < rows.length) focusRowAt(to)
      return
    }
    let next: Element | null | undefined
    if (e.key === 'ArrowDown') next = el.nextElementSibling
    else if (e.key === 'ArrowUp') next = el.previousElementSibling
    else if (e.key === 'Home') next = el.parentElement?.querySelector('[data-row]')
    else if (e.key === 'End') { const all = el.parentElement?.querySelectorAll('[data-row]'); next = all?.[all.length - 1] }
    else return
    e.preventDefault()
    if (next instanceof HTMLElement && next.hasAttribute('data-row')) next.focus()
  }
  const onRowClick = (e: MouseEvent<HTMLElement>, row: Row<T>) => {
    if (!canOpen(row) || e.defaultPrevented || e.button !== 0) return
    // A click inside a popover rendered in a portal bubbles through React but is not in the row.
    if (!e.currentTarget.contains(e.target as Node)) return
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
    if ((e.target as HTMLElement).closest(OWN_CLICK)) return
    const sel = window.getSelection()
    if (sel && !sel.isCollapsed && sel.anchorNode && e.currentTarget.contains(sel.anchorNode)) return
    onRowOpen!(row.original)
  }
  const rowEvents = (row: Row<T>) => ({
    'data-row': '',
    'data-id': row.id,
    tabIndex: interactive ? (row.id === tabStop ? 0 : -1) : undefined,
    onFocus: (e: React.FocusEvent<HTMLElement>) => { if (e.target === e.currentTarget) { setTabId(row.id); onRowHover?.(row.id) } },
    onBlur: (e: React.FocusEvent<HTMLElement>) => { if (e.target === e.currentTarget) onRowHover?.(null) },
    onMouseEnter: onRowHover ? () => onRowHover(row.id) : undefined,
    onMouseLeave: onRowHover ? () => onRowHover(null) : undefined,
    onClick: onRowOpen ? (e: MouseEvent<HTMLElement>) => onRowClick(e, row) : undefined,
    onKeyDown: interactive ? (e: KeyboardEvent<HTMLElement>) => onRowKeyDown(e, row) : undefined,
  })
  const rowStateClasses = (row: Row<T>, o: RowOptions) => cn(
    o.state === 'dimmed' && 'bg-muted/40 text-foreground/70 [&_.text-muted-foreground]:text-foreground/70',
    o.state === 'pending' && 'bg-warning/[0.07] [&>td:first-child]:shadow-[inset_3px_0_0_var(--warning)]',
    highlighted.has(row.id) && 'bg-brand/[0.09]',
    activeRowId === row.id && 'bg-brand/[0.07] hover:bg-brand/10',
    o.className,
    rowClassName?.(row.original),
  )
  const rowDataAttrs = (row: Row<T>, o: RowOptions, selected: boolean) => ({
    'data-state': selected ? 'selected' : undefined,
    'data-active': activeRowId === row.id ? 'true' : undefined,
    'data-row-state': o.state,
    'data-highlight': highlighted.has(row.id) ? 'true' : undefined,
    'data-related': related.has(row.id) ? 'true' : undefined,
    ...o.data,
  })

  // ---- layout bits ----
  const leadWidth = (reorderCol ? DRAG_W : 0) + (selectable ? SELECT_W : 0)
  const pin = (first: boolean): { className?: string; style?: CSSProperties } =>
    first ? { className: 'sticky z-[1]', style: { left: `${leadWidth}rem` } } : {}
  const colSpan = visibleColumns.length + (reorderCol ? 1 : 0) + (selectable ? 1 : 0)

  const skeleton = loading === true && data.length === 0 && !showError
  const isEmpty = !loading && !showError && rows.length === 0
  const checkLabel = (row: Row<T>, n: number) => rowLabel ? t('ui.data.select_row_named', { name: nameOf(row) }) : t('ui.data.select_row', { n })

  // Rows are memoised (DataRow): hovering one row must re-render that row and the
  // one it replaces, not all of them. The handlers rows need live behind one ref'd
  // object, so a row's props do not change just because the parent re-rendered.
  const apiRef = useRef<RowApi<T>>(null as unknown as RowApi<T>)
  apiRef.current = {
    focus: id => { setTabId(id); onRowHover?.(id) },
    blur: () => onRowHover?.(null),
    enter: id => onRowHover?.(id),
    leave: () => onRowHover?.(null),
    click: onRowClick,
    key: onRowKeyDown,
    pointerDown: (e, id) => reorder.onPointerDown(e, id),
    handleKey: (e, id) => reorder.onKeyDown(e, id),
    handleBlur: id => reorder.onBlur(id),
    hovering: onRowHover !== undefined,
    clickable: onRowOpen !== undefined,
  }
  // Fixed column widths. Measured from the header while the rows are drawn, then frozen into a <colgroup> with a
  // fixed table layout, so the widths cannot change as other rows scroll in. That is needed when the list is
  // windowed, and whenever the admin has set a width (a resized column needs the others to hold still). It measures
  // again for a different set of columns, a different frame width (also a frame that had none, because it was hidden),
  // and whenever `data` is a new array (a refetch may have made a cell longer: a status from "Active" to a longer
  // label would otherwise be clipped). Scrolling never changes `data`, so it never measures.
  const hasUserWidths = visibleColumns.some(c => userWidths[c.id] !== undefined)
  const fixedMode = !cards && !showError && (windowed || hasUserWidths)
  const leadCols = (reorderCol ? 1 : 0) + (selectable === true ? 1 : 0)
  const freezeKey = `${visibleColumns.map(c => c.id).join('|')}:${reorderCol}:${selectable === true}`
  const [frozen, setFrozen] = useState<{ key: string; data: readonly T[]; rowsKey: string; widths: number[]; frameW: number; frameOff: number } | null>(null)
  const [frameTick, setFrameTick] = useState(0)
  // The rows on screen, cheaply (count, first and last id). A windowed list uses only this, not the array's identity: a
  // poll that changes an off-screen row must not refit the table to whatever rows happen to be drawn at this scroll position.
  const rowsKey = `${rows.length}:${rows[0]?.id ?? ''}:${rows[rows.length - 1]?.id ?? ''}`
  const fresh = frozen !== null && frozen.key === freezeKey && (windowed ? frozen.rowsKey === rowsKey : frozen.data === data)
  const frozenWidths = fixedMode && fresh ? frozen.widths : null
  useLayoutEffect(() => {
    if (!fixedMode) { setFrozen(prev => (prev ? null : prev)); return }
    if (frozenWidths) return
    const cells = headRowRef.current?.children
    if (!cells || cells.length !== colSpan) return
    const widths = [...cells].map(c => c.getBoundingClientRect().width)
    // Nothing to freeze while hidden (every width is 0): the frame observer asks again once it has a width.
    if (widths.every(w => w > 0)) setFrozen({ key: freezeKey, data, rowsKey, widths, frameW: frameRef.current?.clientWidth ?? 0, frameOff: frameRef.current?.offsetWidth ?? 0 })
  }, [fixedMode, frozenWidths, freezeKey, data, rowsKey, windowed, colSpan, frameTick])
  // What the table is drawn with: the admin's width where there is one, the fitted width otherwise.
  const isResizable = (c: (typeof visibleColumns)[number]) => c.getCanResize() && c.columnDef.header !== undefined && c.columnDef.header !== ''
  const baseWidths = frozenWidths?.map((w, i) => (i >= leadCols ? userWidths[visibleColumns[i - leadCols]?.id] ?? w : w)) ?? null
  // A table clipped sideways (the page scrolls, see "KNOWN LIMIT") cannot scroll to a column that does not fit. If the
  // saved widths no longer fit this frame (a narrower window), the saved ones are scaled down together, never below
  // the minimum, so every column stays reachable. The stored values are untouched: a wider window gets them back.
  const clipped = windowed && !ownScroller
  const frameW = frozen?.frameW ?? 0
  if (clipped && hasUserWidths && baseWidths && frameW > 0) {
    const set = baseWidths.map((_, i) => i).filter(i => i >= leadCols && userWidths[visibleColumns[i - leadCols]?.id] !== undefined)
    const room = set.reduce((a, i) => a + Math.max(0, baseWidths[i] - MIN_COLUMN_WIDTH), 0)
    const cut = Math.min(baseWidths.reduce((a, b) => a + b, 0) - frameW, room)
    if (cut > 0) for (const i of set) baseWidths[i] -= cut * Math.max(0, baseWidths[i] - MIN_COLUMN_WIDTH) / room
  }
  const shownWidths = baseWidths
  // Once a width is set, one column has NO width in the colgroup and takes what the frame has left, so every real
  // column (the last one too) can be made narrower and then stays that width. That is the last column when it is the
  // actions column (no header text, right-aligned: it stays at the right edge); otherwise an empty trailing <col> with
  // no cells behind it. The table is as wide as its frame, and never narrower than all its columns (min-width), so the
  // absorbing column is never squeezed below the width it was fitted to; past that the frame scrolls.
  const lastColumn = visibleColumns[visibleColumns.length - 1]
  const absorberAt = hasUserWidths && lastColumn && !isResizable(lastColumn) ? leadCols + visibleColumns.length - 1 : -1
  const filler = hasUserWidths && absorberAt < 0
  // The empty trailing column must be a real cell in the header and in every row (a <col> alone paints nothing, and the
  // header band and the row backgrounds would stop short). Only while frozen: the measuring pass has none.
  const fillerCell = filler && frozenWidths !== null
  const spanAll = colSpan + (fillerCell ? 1 : 0)
  const rowCtx = useMemo<RowCtx>(() => ({
    columns, visibility, tree, selectable: selectable === true, reorderCol, interactive,
    blockedText, hintId, reasonId, leadWidth, filler: fillerCell,
  }), [columns, visibility, tree, selectable, reorderCol, interactive, blockedText, hintId, reasonId, leadWidth, fillerCell])
  const tableMinWidth = hasUserWidths && shownWidths ? shownWidths.reduce((a, b) => a + b, 0) : null
  // A column may not grow past what its frame has room for when the table cannot scroll sideways.
  const maxWidthOf = (i: number): number => {
    if (!clipped || frameW <= 0 || !shownWidths) return MAX_COLUMN_WIDTH
    return frameW - (shownWidths.reduce((a, b) => a + b, 0) - shownWidths[i])
  }
  const canResetWidths = Object.keys(userWidths).length > 0
  const resetWidths = () => { updateWidths(() => ({}), true) }
  // The pinned columns get their separator only once the table is scrolled sideways (data-hscrolled on the frame).
  useEffect(() => {
    const frame = frameRef.current
    if (!frame) return
    const sync = () => { if ((frame.scrollLeft > 0) !== (frame.dataset.hscrolled === 'true')) frame.dataset.hscrolled = String(frame.scrollLeft > 0) }
    sync()
    frame.addEventListener('scroll', sync, { passive: true })
    return () => frame.removeEventListener('scroll', sync)
  }, [cards])
  useLayoutEffect(() => {
    const frame = frameRef.current
    if (!fixedMode || !frame || typeof ResizeObserver === 'undefined') return
    // Whether the frame was resized is decided by its border box (offsetWidth): its own scrollbar appearing or leaving
    // changes clientWidth but not that, and treating it as a resize could feed back (fit -> scrollbar -> fit ...).
    // The fitting itself uses clientWidth, the room the columns really have.
    let last = frame.offsetWidth
    const ro = new ResizeObserver(() => {
      const w = frame.offsetWidth
      if (Math.abs(w - last) <= 1) return
      last = w
      setFrozen(prev => (prev && Math.abs(prev.frameOff - w) > 1 ? null : prev))
      setFrameTick(n => n + 1)
    })
    ro.observe(frame)
    return () => ro.disconnect()
  }, [fixedMode])

  const bodyContent = (): ReactNode => {
    if (showError) {
      return <TableRow className="hover:bg-transparent"><TableCell colSpan={spanAll} className="whitespace-normal"><ErrorState compact reason={error} retry={onRetry} /></TableCell></TableRow>
    }
    if (skeleton) {
      return Array.from({ length: 6 }, (_, i) => (
        <TableRow key={i} data-skeleton-row="" className="hover:bg-transparent">
          {Array.from({ length: spanAll }, (_, j) => (
            <TableCell key={j}><Skeleton className={cn('h-4', j === 0 ? 'w-32' : 'w-20')} /></TableCell>
          ))}
        </TableRow>
      ))
    }
    if (isEmpty) {
      return (
        <TableRow className="hover:bg-transparent">
          <TableCell colSpan={spanAll} className="h-32 whitespace-normal text-center text-muted-foreground">
            {empty ?? <EmptyState compact icon={<SearchXIcon />} title={t('empty')} />}
          </TableCell>
        </TableRow>
      )
    }
    const drawRow = (row: Row<T>, index: number) => {
      const o = optsOf(row)
      return (
        <DataRow
          key={row.id}
          api={apiRef}
          ctx={rowCtx}
          row={row}
          index={index}
          name={nameOf(row)}
          checkLabel={checkLabel(row, index + 1 + (effectivePage - 1) * pageSize)}
          selected={selection[row.id] === true}
          active={activeRowId === row.id}
          highlighted={highlighted.has(row.id)}
          related={related.has(row.id)}
          tabStop={row.id === tabStop}
          expanded={tree ? row.getIsExpanded() : false}
          canSelect={canSelect(row)}
          canOpen={canOpen(row)}
          state={o.state}
          extraClass={cn(o.className, rowClassName?.(row.original))}
          dataKey={o.data ? JSON.stringify(o.data) : ''}
          dataAttrs={o.data}
          fullWidth={o.fullWidth}
          dropBefore={reorder.insertion === index}
          dropAfter={reorder.insertion === rows.length && index === rows.length - 1}
          moving={reorder.movingId === row.id}
          motion={reorder.motion}
          shift={reorder.shiftOf(row.id, index)}
          ariaRowIndex={windowed ? index + 2 : undefined}
        />
      )
    }
    if (!windowed) return rows.map(drawRow)
    // Windowed: the rows in view plus the pinned ones, with blank rows standing in for the rest.
    const pinned = [tabStop, focusId, reorder.movingId, pendingFocus.current].map(id => (id == null ? -1 : indexOfId.get(id) ?? -1))
    const plan = renderPlan(rows.length, win.range.start, win.range.end, pinned)
    const gap = (key: string, n: number) => (
      <tr key={key} data-spacer="" aria-hidden="true" style={{ height: n * win.rowH }}>
        <td colSpan={spanAll} style={{ padding: 0, border: 0, height: n * win.rowH }} />
      </tr>
    )
    const out: ReactNode[] = []
    for (const it of plan.items) {
      if (it.gapBefore > 0) out.push(gap(`gap-${it.index}`, it.gapBefore))
      out.push(drawRow(rows[it.index], it.index))
    }
    if (plan.tail > 0) out.push(gap('gap-end', plan.tail))
    return out
  }

  return (
    <div data-slot="data-table" className={cn('flex min-w-0 flex-col', className)}>
      {(toolbar || columnMenu) && (
        <div className={cn('flex flex-wrap items-center gap-2', flush ? 'px-3 py-3' : 'mb-3')}>
          <div className="min-w-0 flex-1">{toolbar}</div>
          {columnMenu && !cards && <ColumnMenu table={table} onResetWidths={resetWidths} canResetWidths={canResetWidths} />}
        </div>
      )}

      {/* Windowed with the page as scroller: clip, not hidden. A hidden-overflow ancestor is a scroll container and the sticky header would stick to it, not to the page. */}
      <div className={cn(flush ? 'border-t' : 'rounded-xl border bg-card', windowed && !ownScroller ? 'overflow-clip' : 'overflow-hidden')}>
        {cards ? (
          <ul aria-label={props['aria-label']} aria-busy={loading || undefined} className="divide-y">
            {selectable && rows.length > 0 && (
              <li className="flex items-center gap-2 bg-muted/40 px-3 py-2 text-sm text-muted-foreground">
                <CheckBox checked={allOnPage} indeterminate={!allOnPage && someOnPage} onCheckedChange={v => toggleAll(v === true)} aria-label={t('ui.data.select_all')} />
                <span aria-hidden="true">{t('ui.data.select_all')}</span>
              </li>
            )}
            {showError && <li className="list-none"><ErrorState compact reason={error} retry={onRetry} /></li>}
            {skeleton && Array.from({ length: 4 }, (_, i) => <li key={i} className="p-3"><Skeleton className="h-12 w-full" /></li>)}
            {/* A custom node gets the padding and muted centred text the table cell gives it, so both modes look alike. */}
            {isEmpty && <li className="list-none">{empty ? <div className="p-8 text-center text-sm text-muted-foreground">{empty}</div> : <EmptyState compact icon={<SearchXIcon />} title={t('empty')} />}</li>}
            {!showError && rows.map((row, i) => {
              const o = optsOf(row)
              const selected = selection[row.id] === true
              const open = canOpen(row) ? () => onRowOpen!(row.original) : undefined
              return (
                <li
                  key={row.id}
                  {...rowEvents(row)}
                  {...rowDataAttrs(row, o, selected)}
                  className={cn('flex items-start gap-2 p-3 outline-none focus-visible:bg-muted', open && 'cursor-pointer', selected && 'bg-muted', rowStateClasses(row, o))}
                >
                  {canSelect(row) && (
                    <CheckBox data-no-row-click="" className="mt-0.5" checked={selected} onCheckedChange={v => row.toggleSelected(v === true)} aria-label={checkLabel(row, i + 1)} />
                  )}
                  <div className="min-w-0 flex-1">{o.fullWidth ?? renderCard(row.original, { selected, active: activeRowId === row.id, open })}</div>
                </li>
              )
            })}
          </ul>
        ) : (
          <div ref={frameRef} className={cn('group/frame', windowed && !ownScroller ? 'overflow-x-clip' : 'scroll-pt-(--row-h) overflow-auto')} style={maxHeight ? { maxHeight } : undefined}>
            <table
              data-slot="table"
              aria-label={props['aria-label']}
              aria-busy={loading || undefined}
              aria-rowcount={windowed ? rows.length + 1 : undefined}
              // Fixed layout clips: a cell wider than its column ends in an ellipsis (a child capped by its own max-width is held to the cell).
              className={cn('w-full caption-bottom text-sm', frozenWidths && '[&_td]:overflow-hidden [&_td]:text-ellipsis [&_td>*]:max-w-full [&_th]:overflow-hidden')}
              style={frozenWidths ? { tableLayout: 'fixed', ...(tableMinWidth !== null ? { minWidth: `${tableMinWidth}px` } : null) } : undefined}
            >
              {shownWidths && <colgroup>{shownWidths.map((w, i) => <col key={i} style={i === absorberAt ? undefined : { width: `${w}px` }} />)}{filler && <col />}</colgroup>}
              <TableHeader
                ref={headRef}
                className={cn('sticky top-0 z-10 shadow-[0_1px_0_0_var(--border)] [&_tr]:border-b-0', HEAD_BG)}
                // Below the shell's bar when the page scrolls; 0 in a scroll box of its own.
                style={windowed && !ownScroller && win.kind === 'window' ? { top: 'var(--shell-bar-h, 0px)' } : undefined}
              >
                <tr ref={headRowRef} className="h-(--row-h)" aria-rowindex={windowed ? 1 : undefined}>
                  {reorderCol && <TableHead className={cn('sticky left-0 z-20 w-8 min-w-8 px-0 first:pl-0', HEAD_BG)}><span className="sr-only">{t('ui.data.reorder_column')}</span></TableHead>}
                  {selectable && (
                    <TableHead className={cn('sticky z-20 w-10 min-w-10 pointer-coarse:first:pl-2', HEAD_BG)} style={{ left: `${reorderCol ? DRAG_W : 0}rem` }}>
                      <CheckBox
                        checked={allOnPage}
                        indeterminate={!allOnPage && someOnPage}
                        onCheckedChange={v => toggleAll(v === true)}
                        aria-label={t('ui.data.select_all')}
                      />
                    </TableHead>
                  )}
                  {table.getHeaderGroups()[0]?.headers.map((header, hi) => {
                    const col = header.column
                    const meta = col.columnDef.meta
                    const sorted = col.getIsSorted()
                    const canSort = col.getCanSort()
                    const p = pin(hi === 0)
                    const headerDef = col.columnDef.header
                    // An empty header (a row-actions column) is still a column header: name it for readers.
                    const unnamed = headerDef === undefined || headerDef === ''
                    const label = unnamed
                      ? <span className="sr-only">{meta?.label ?? t('ui.data.actions_column')}</span>
                      : flexRender(headerDef, header.getContext())
                    // A column with no header text is an actions column: it keeps the width its buttons need.
                    const resizable = !unnamed && !header.isPlaceholder && isResizable(col) && !cards
                    const cellIndex = leadCols + hi
                    return (
                      <TableHead
                        key={header.id}
                        scope="col"
                        // Named by its label alone: the resize handle inside is a control, not part of the column's name.
                        aria-labelledby={resizable ? `${headId}-${hi}` : undefined}
                        aria-sort={canSort ? (sorted === 'asc' ? 'ascending' : sorted === 'desc' ? 'descending' : 'none') : undefined}
                        style={p.style}
                        className={cn(
                          p.className ? `${p.className} z-20 ${HEAD_BG}` : resizable && 'relative',
                          meta?.align === 'right' && 'text-right',
                          meta?.align === 'center' && 'text-center',
                          meta?.headerClassName,
                        )}
                      >
                        <span id={resizable ? `${headId}-${hi}` : undefined} className="contents">
                        {header.isPlaceholder ? null : canSort ? (
                          <button
                            type="button"
                            onClick={col.getToggleSortingHandler()}
                            title={t('ui.data.sort_by', { column: columnLabel(col) })}
                            className={cn(
                              TOUCH_HEIGHT,
                              '-mx-1.5 inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 font-medium outline-none hover:bg-muted focus-visible:ring-3 focus-visible:ring-ring/50',
                              meta?.align === 'right' && 'flex-row-reverse',
                            )}
                          >
                            {label}
                            {sorted === 'asc' ? <ArrowUpIcon className="size-3.5" aria-hidden="true" />
                              : sorted === 'desc' ? <ArrowDownIcon className="size-3.5" aria-hidden="true" />
                                : <ArrowUpDownIcon className="size-3.5 opacity-40" aria-hidden="true" />}
                          </button>
                        ) : label}
                        </span>
                        {resizable && (
                          <ResizeHandle
                            name={columnLabel(col)}
                            width={shownWidths?.[cellIndex]}
                            // The width the column SHOWS (a saved width scaled down to fit differs from the stored one); a change made since the last render wins.
                            getWidth={() => (widthsRef.current[col.id] !== userWidths[col.id] ? widthsRef.current[col.id] : undefined) ?? shownWidths?.[cellIndex] ?? headRowRef.current?.children[cellIndex]?.getBoundingClientRect().width ?? 0}
                            getMax={() => maxWidthOf(cellIndex)}
                            canGrow={maxWidthOf(cellIndex) > (shownWidths?.[cellIndex] ?? 0) + 0.5}
                            onResize={w => updateWidths(prev => ({ ...prev, [col.id]: w }), false)}
                            onCommit={() => saveColumnWidths(tableId, widthsRef.current)}
                            onReset={() => updateWidths(prev => { const { [col.id]: _drop, ...rest } = prev; return rest }, true)}
                          />
                        )}
                      </TableHead>
                    )
                  })}
                  {fillerCell && <TableHead aria-hidden="true" className="p-0 last:pr-0" />}
                </tr>
              </TableHeader>
              <TableBody
                ref={bodyRef}
                onFocus={windowed ? e => setFocusId((e.target as HTMLElement).closest('[data-row]')?.getAttribute('data-id') ?? null) : undefined}
                onBlur={windowed ? e => { if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setFocusId(null) } : undefined}
              >
                {bodyContent()}
              </TableBody>
            </table>
          </div>
        )}

        {pagination && !showError && (
          <DataTablePagination
            page={Math.max(effectivePage, 1)}
            pageSize={pageSize}
            total={total}
            shown={topLevelShown}
            disabled={loading && data.length === 0}
            pageSizeOptions={pageSizeOptions}
            onPageChange={p => setPage(p, 'user')}
            onPageSizeChange={n => { setPageSize(n); setPage(1, 'user') }}
          />
        )}
      </div>

      {reorderCol && (
        <>
          <p id={hintId} className="sr-only">{t('ui.data.reorder_hint')}</p>
          {blocked && <p id={reasonId} className="sr-only">{blockedText}</p>}
          <p role="status" className="sr-only">{reorder.announcement}</p>
        </>
      )}
      {(bulkActions || selectable) && (
        <BulkActionBar count={selectedIds.length} hidden={hiddenIds.length} onClear={clear} onClearHidden={clearHidden}>
          {bulkActions?.(bulkCtx)}
        </BulkActionBar>
      )}
    </div>
  )
}

/**
 * The row checkbox. On a coarse pointer its real box grows to 2rem inside a wrapper
 * (the checkbox's own invisible hit area, which reached into the drag handle beside
 * it, is switched off), so two controls in one row never overlap.
 */
function CheckBox({ className, ...props }: React.ComponentProps<typeof Checkbox>) {
  return (
    <span className="inline-flex items-center justify-center pointer-coarse:size-8">
      <Checkbox {...props} className={cn('after:hidden', className)} />
    </span>
  )
}

function DragHandle({ name, blockedText, reasonId, describedBy, ...handlers }: {
  name: string
  /** Empty while dragging works; otherwise why it does not, shown as the tooltip and described to readers. */
  blockedText: string
  reasonId: string
  describedBy: string
  onPointerDown: (e: React.PointerEvent) => void
  onKeyDown: (e: React.KeyboardEvent) => void
  onBlur: () => void
}) {
  const { t } = useSpacedT()
  const off = blockedText !== ''
  return (
    <IconButton
      label={t('ui.data.drag_handle', { name })}
      tooltip={off ? blockedText : undefined}
      size="icon-xs"
      aria-disabled={off || undefined}
      aria-describedby={off ? `${describedBy} ${reasonId}` : describedBy}
      aria-roledescription="sortable"
      // touch-action none: without it a finger drag on the handle scrolls the page instead.
      className="cursor-grab touch-none text-muted-foreground active:cursor-grabbing"
      {...handlers}
    >
      <GripVerticalIcon />
    </IconButton>
  )
}


interface RowApi<T> {
  focus: (id: string) => void
  blur: () => void
  enter: (id: string) => void
  leave: () => void
  click: (e: MouseEvent<HTMLElement>, row: Row<T>) => void
  key: (e: KeyboardEvent<HTMLElement>, row: Row<T>) => void
  pointerDown: (e: React.PointerEvent, id: string) => void
  handleKey: (e: React.KeyboardEvent, id: string) => void
  handleBlur: (id: string) => void
  hovering: boolean
  clickable: boolean
}

/** What every row shares and only a column, visibility or mode change alters. */
interface RowCtx {
  columns: unknown
  visibility: VisibilityState
  tree: boolean
  selectable: boolean
  reorderCol: boolean
  interactive: boolean
  blockedText: string
  hintId: string
  reasonId: string
  leadWidth: number
  /** An empty trailing cell, so backgrounds paint across the leftover width of a table that has a filler column. */
  filler: boolean
}

interface DataRowProps<T> {
  api: { current: RowApi<T> }
  ctx: RowCtx
  row: Row<T>
  index: number
  name: string
  checkLabel: string
  selected: boolean
  active: boolean
  highlighted: boolean
  related: boolean
  tabStop: boolean
  expanded: boolean
  canSelect: boolean
  canOpen: boolean
  state: RowOptions['state']
  extraClass: string
  dataKey: string
  dataAttrs: Record<string, string> | undefined
  fullWidth: ReactNode
  dropBefore: boolean
  dropAfter: boolean
  moving: boolean
  /** The rows physically move (lift, slide, settle); with reduced motion only the drop line cues. */
  motion: boolean
  /** Vertical offset in px while a reorder is in progress; undefined when none is (see useRowReorder.shiftOf). */
  shift: number | undefined
  /** 1-based position in the whole list, header included; set only when the table is windowed. */
  ariaRowIndex: number | undefined
}

function DataRowInner<T>(p: DataRowProps<T>) {
  const { t } = useSpacedT()
  const { row, ctx, api, selected } = p
  const lead = `sticky z-[1] ${PIN_BG}`
  const { tree, selectable, reorderCol } = ctx

  return (
    <TableRow
      data-row=""
      data-id={row.id}
      data-depth={tree ? row.depth : undefined}
      data-state={selected ? 'selected' : undefined}
      data-active={p.active ? 'true' : undefined}
      data-row-state={p.state}
      data-highlight={p.highlighted ? 'true' : undefined}
      data-related={p.related ? 'true' : undefined}
      data-drop={p.dropBefore ? 'before' : p.dropAfter ? 'after' : undefined}
      data-moving={p.moving ? 'true' : undefined}
      style={p.shift === undefined ? undefined : { transform: `translateY(${p.shift}px)` }}
      aria-rowindex={p.ariaRowIndex}
      {...p.dataAttrs}
      tabIndex={ctx.interactive ? (p.tabStop ? 0 : -1) : undefined}
      onFocus={e => { if (e.target === e.currentTarget) api.current.focus(row.id) }}
      onBlur={e => { if (e.target === e.currentTarget) api.current.blur() }}
      // Always attached and decided when the event fires: onRowHover / onRowOpen may only
      // become defined after the row was first rendered (a memoised row is not re-rendered for that).
      onMouseEnter={() => api.current.enter(row.id)}
      onMouseLeave={() => api.current.leave()}
      onClick={e => api.current.click(e, row)}
      onKeyDown={ctx.interactive ? e => api.current.key(e, row) : undefined}
      className={cn(
        'group/row outline-none focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring',
        p.canOpen && 'cursor-pointer',
        // Carried: lifted above the rows it passes, with a soft shadow (a filter, because a table
        // row does not paint box-shadow in every browser). Reduced motion keeps the old dimming.
        p.moving && (p.motion ? 'relative z-[3] [filter:drop-shadow(0_6px_10px_rgb(0_0_0/0.22))]' : 'opacity-50'),
        // The others slide on a transition, except the row the pointer is dragging (it follows it).
        p.motion && p.shift !== undefined && 'transition-transform duration-150 ease-out',
        // The slot line is the only cue without motion; with it the gap itself is the cue.
        !p.motion && p.dropBefore && '[&>td]:shadow-[inset_0_2px_0_0_var(--brand)]',
        !p.motion && p.dropAfter && '[&>td]:shadow-[inset_0_-2px_0_0_var(--brand)]',
        // Dimmed is colour, not opacity: opacity takes muted text to about 2:1. A page adds
        // its own cue (a tag) in the cells; the row only softens its background and text.
        ROW_BG,
        p.state === 'dimmed' && 'bg-[color-mix(in_oklab,var(--muted)_40%,var(--card))] text-foreground/70 [&_.text-muted-foreground]:text-foreground/70',
        p.state === 'pending' && 'bg-[color-mix(in_oklab,var(--warning)_7%,var(--card))] [&>td:first-child]:shadow-[inset_3px_0_0_var(--warning)]',
        p.highlighted && 'bg-[color-mix(in_oklab,var(--brand)_9%,var(--card))]',
        p.active && 'bg-[color-mix(in_oklab,var(--brand)_8%,var(--card))] hover:bg-[color-mix(in_oklab,var(--brand)_10%,var(--card))]',
        p.extraClass,
      )}
    >
      {reorderCol && (
        <TableCell data-no-row-click="" className={cn(lead, 'left-0 w-8 min-w-8 px-0 first:pl-0 text-center')}>
          <DragHandle
            blockedText={ctx.blockedText}
            reasonId={ctx.reasonId}
            name={p.name}
            onPointerDown={e => api.current.pointerDown(e, row.id)}
            onKeyDown={e => api.current.handleKey(e, row.id)}
            onBlur={() => api.current.handleBlur(row.id)}
            describedBy={ctx.hintId}
          />
        </TableCell>
      )}
      {selectable && (
        <TableCell data-no-row-click="" className={cn(lead, 'w-10 min-w-10 pr-0 pointer-coarse:first:pl-2')} style={{ left: `${reorderCol ? DRAG_W : 0}rem` }}>
          {p.canSelect && <CheckBox checked={selected} onCheckedChange={v => row.toggleSelected(v === true)} aria-label={p.checkLabel} />}
        </TableCell>
      )}
      {p.fullWidth !== undefined ? (
        <TableCell colSpan={row.getVisibleCells().length + (ctx.filler ? 1 : 0)} className="whitespace-normal">{p.fullWidth}</TableCell>
      ) : row.getVisibleCells().map((cell, ci) => {
        const meta = cell.column.columnDef.meta
        const first = ci === 0
        const pinned = first ? { className: 'sticky z-[1]', style: { left: `${ctx.leadWidth}rem` } as CSSProperties } : {}
        return (
          <TableCell
            key={cell.id}
            style={pinned.style}
            className={cn(
              pinned.className && `${pinned.className} ${PIN_BG} ${PIN_EDGE}`,
              meta?.align === 'right' && 'text-right',
              meta?.align === 'center' && 'text-center',
              meta?.className,
            )}
          >
            {first && tree ? (
              <div className="flex items-center gap-1" style={{ paddingLeft: `${row.depth * 1.25}rem` }}>
                {row.getCanExpand() ? (
                  <IconButton
                    label={t(p.expanded ? 'ui.data.collapse_row' : 'ui.data.expand_row', { name: p.name })}
                    size="icon-xs"
                    aria-expanded={p.expanded}
                    data-no-row-click=""
                    onClick={() => row.toggleExpanded()}
                  >
                    <ChevronRightIcon className={cn('transition-transform', p.expanded && 'rotate-90')} />
                  </IconButton>
                ) : <span className="inline-block size-6 shrink-0" aria-hidden="true" />}
                {flexRender(cell.column.columnDef.cell, cell.getContext())}
              </div>
            ) : flexRender(cell.column.columnDef.cell, cell.getContext())}
          </TableCell>
        )
      })}
      {ctx.filler && p.fullWidth === undefined && <TableCell aria-hidden="true" className="p-0 last:pr-0" />}
    </TableRow>
  )
}

// A row re-renders only when something that shows on it changed. `api` is a stable
// ref. `fullWidth` (a separator's content) is compared by IDENTITY: a page builds that
// JSX again on every render, so a separator re-renders whenever its page does and can
// never show a stale count, a busy flag or a permission that has changed. Separators are
// few; the hundreds of ordinary rows are what the memo is for.
const DataRow = memo(DataRowInner, (a, b) => {
  const keys = Object.keys(a) as (keyof DataRowProps<unknown>)[]
  for (const k of keys) {
    // dataAttrs is compared through dataKey (its JSON), because the page builds a new object each render.
    if (k === 'dataAttrs') continue
    if (a[k] !== b[k]) return false
  }
  return true
}) as typeof DataRowInner
