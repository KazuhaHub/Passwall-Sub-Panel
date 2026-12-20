import type { TFunction } from 'i18next'
import { Button } from '@/components/ui/button'
import { Badge } from '@/components/ui/badge'
import { IconButton } from '@/components/common/IconButton'
import { MoreMenu, type MoreMenuItem } from '@/components/common/MoreMenu'
import { singboxSupports, typeName } from '@/components/rules/ruleTypes'
import { IconAdd, IconArrowDown, IconArrowUp, IconCopy, IconDelete, IconEdit, IconFile } from '@/lib/icons'
import { cn } from '@/lib/utils'
import type { Doc, Line } from '@/utils/ruleset/parse'

export type QuickKind = 'direct' | 'block' | 'proxy'

export interface RowActions {
  onMove: (index: number, to: number) => void
  onEdit: (index: number) => void
  onDuplicate: (index: number) => void
  onDelete: (index: number) => void
  onEditInText: (index: number) => void
}

/**
 * THE LIST VIEW of the personal rules: the same text as the text view, read line by line (the page owns the one draft and
 * writes every edit back through the lossless model, so nothing here can reformat what it does not touch). A blank line is not
 * drawn; a comment is drawn grey; a line the editor cannot read is drawn as it is, with a way to the text view.
 *
 * A row is `type name · value` and `→ target`. On a phone it folds into two lines (what it matches on top, where it goes and
 * the actions below), which is the same grid with the first cell spanning both columns.
 */
export function RulesList({ doc, t, canEdit, locked, highlight, actions, onAdd, onQuick }: {
  doc: Doc
  t: TFunction
  canEdit: boolean
  /** A save is in flight: every control stays drawn but is off, so nothing typed or clicked can be lost to the save finishing. */
  locked: boolean
  /** The row an issue pointed at. */
  highlight: number | null
  actions: RowActions
  onAdd: () => void
  onQuick: (kind: QuickKind) => void
}) {
  const visible = doc.lines.flatMap((l, i) => (l.kind === 'blank' ? [] : [i]))
  if (visible.length === 0) {
    return (
      <div className="flex flex-col items-start gap-3 rounded-lg border border-dashed p-4 sm:p-6" data-testid="rules-empty">
        <p className="font-medium">{canEdit ? t('rules.empty_title') : t('rules.empty_readonly')}</p>
        {canEdit && (
          <>
            <p className="text-sm text-muted-foreground">{t('rules.empty_hint')}</p>
            <div className="flex flex-wrap gap-2">
              <Button variant="outline" disabled={locked} onClick={() => onQuick('direct')}>{t('rules.quick_direct')}</Button>
              <Button variant="outline" disabled={locked} onClick={() => onQuick('block')}>{t('rules.quick_block')}</Button>
              <Button variant="outline" disabled={locked} onClick={() => onQuick('proxy')}>{t('rules.quick_proxy')}</Button>
            </div>
          </>
        )}
      </div>
    )
  }
  return (
    <div className="flex flex-col gap-3">
      <ol className="flex flex-col gap-1.5" aria-label={t('rules.title')}>
        {visible.map((index, n) => (
          <Row
            key={index} index={index} line={doc.lines[index]} t={t} canEdit={canEdit} locked={locked} highlighted={highlight === index}
            first={n === 0} last={n === visible.length - 1}
            // Moving past a hidden blank line goes to the next row that is drawn, so a click always moves a row visibly.
            up={n > 0 ? visible[n - 1] : -1} down={n < visible.length - 1 ? visible[n + 1] : -1}
            actions={actions}
          />
        ))}
      </ol>
      {canEdit && <div><Button variant="outline" disabled={locked} onClick={onAdd}><IconAdd />{t('rules.add_rule')}</Button></div>}
    </div>
  )
}

function Row({ index, line, t, canEdit, locked, highlighted, first, last, up, down, actions }: {
  index: number; line: Line; t: TFunction; canEdit: boolean; locked: boolean; highlighted: boolean; first: boolean; last: boolean; up: number; down: number; actions: RowActions
}) {
  const n = index + 1
  const rule = line.rule
  const menu: MoreMenuItem[] = []
  if (canEdit) {
    if (line.kind === 'rule') menu.push({ id: 'duplicate', disabled: locked, label: t('rules.duplicate'), icon: IconCopy, onSelect: () => actions.onDuplicate(index) })
    if (line.kind === 'text' || (line.kind === 'rule' && !rule?.structured)) menu.push({ id: 'text', disabled: locked, label: t('rules.edit_in_text'), icon: IconFile, onSelect: () => actions.onEditInText(index) })
    menu.push({ id: 'delete', disabled: locked, label: t('rules.delete'), icon: IconDelete, destructive: true, onSelect: () => actions.onDelete(index) })
  }
  const controls = canEdit && (
    <div className="col-start-2 flex items-center justify-self-end sm:col-start-3">
      <IconButton label={t('rules.move_up', { line: n })} size="icon-xs" data-move="up" disabled={first || locked} onClick={() => actions.onMove(index, up)}><IconArrowUp /></IconButton>
      <IconButton label={t('rules.move_down', { line: n })} size="icon-xs" data-move="down" disabled={last || locked} onClick={() => actions.onMove(index, down)}><IconArrowDown /></IconButton>
      {line.kind === 'rule' && rule?.structured && <IconButton label={t('rules.edit', { line: n })} size="icon-xs" disabled={locked} onClick={() => actions.onEdit(index)}><IconEdit /></IconButton>}
      <MoreMenu items={menu} size="icon-xs" label={t('rules.row_menu', { line: n })} />
    </div>
  )
  const shell = cn(
    'grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-0.5 rounded-lg border px-3 py-1.5 sm:grid-cols-[minmax(0,1.5fr)_minmax(0,1fr)_auto]',
    highlighted && 'ring-2 ring-ring',
  )
  const num = <span className="w-7 shrink-0 text-right text-xs text-muted-foreground tabular-nums" aria-hidden>{n}</span>

  if (line.kind === 'comment') {
    return (
      <li data-line={index} className={shell}>
        <div className="col-span-2 flex min-w-0 items-baseline gap-2 sm:col-span-2">{num}<span className="truncate font-mono text-xs text-muted-foreground">{line.raw.replace(/\r$/, '')}</span></div>
        {controls}
      </li>
    )
  }
  if (line.kind !== 'rule' || !rule) {
    return (
      <li data-line={index} className={shell}>
        <div className="col-span-2 flex min-w-0 items-baseline gap-2 sm:col-span-2">
          {num}
          <code className="truncate text-xs">{line.raw.replace(/\r$/, '')}</code>
          <Badge variant="outline" className="shrink-0">{t('rules.unparsed')}</Badge>
        </div>
        {controls}
      </li>
    )
  }
  const upper = rule.type.toUpperCase()
  return (
    <li data-line={index} className={shell}>
      <div className="col-span-2 flex min-w-0 items-baseline gap-2 sm:col-span-1">
        {num}
        <span className="shrink-0 text-sm font-medium">{typeName(t, rule.type, rule.known)}</span>
        {upper !== 'MATCH' && <><span aria-hidden className="text-muted-foreground">·</span><code className="min-w-0 truncate text-sm">{rule.value}</code></>}
      </div>
      <div className="flex min-w-0 items-center gap-1.5 text-sm">
        <span aria-hidden className="text-muted-foreground">→</span>
        <span className="min-w-0 truncate font-medium">{rule.target}</span>
        {rule.options.some(o => o.toLowerCase() === 'no-resolve') && <Badge variant="outline" className="shrink-0">{t('rules.no_resolve')}</Badge>}
        {!singboxSupports(upper) && <Badge variant="secondary" className="shrink-0" title={t('rules.issues.singbox', { type: rule.type })}>{t('common:ruleset.matchers.support_mihomo')}</Badge>}
      </div>
      {controls}
    </li>
  )
}
