import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'

import { getMyRules, getMyRulesContext, updateMyRules, type RulesContext, type RulesServerError } from '@/api/me'
import { confirm } from '@/components/ConfirmHost'
import { AsyncButton } from '@/components/common/AsyncButton'
import { PageHeader } from '@/components/common/PageHeader'
import { Notice } from '@/components/common/Notice'
import type { CodeEditorHandle } from '@/components/CodeEditor'
import { ErrorState } from '@/components/feedback/ErrorState'
import { pushSnack } from '@/components/feedback/toasts'
import { LazyCodeEditor } from '@/components/LazyCodeEditor'
import { RuleEditDialog, type RuleDraft } from '@/components/rules/RuleEditDialog'
import { isBuiltinTarget, type TargetChoices } from '@/components/rules/targets'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { useUnsavedChanges } from '@/hooks/useUnsavedChanges'
import { IconArrowLeft } from '@/lib/icons'
import { meKeys } from '@/query/keys'
import { useMyProfile } from '@/query/me'
import { useQueryScope } from '@/query/useQueryScope'
import { canWriteField } from '@/utils/ruleset/scalar'
import { appendRule, duplicateLine, editRule, moveLine, removeLine } from '@/utils/ruleset/ops'
import { parseDoc, serializeDoc, type Doc } from '@/utils/ruleset/parse'
import { useMeT } from '../me/useMeT'
import { IssueBar } from './IssueBar'
import { RouteTest } from './RouteTest'
import { RulesList, type QuickKind } from './RulesList'
import { collectIssues, leadingBlankLines, serverIssues, trimRules, type Issue } from './rulesIssues'

type View = 'list' | 'text'

/** Seconds a 429 says to wait: Retry-After, else the body's retry_after, else a few. */
function retrySeconds(e: unknown): number {
  const r = (e as { response?: { headers?: Record<string, string>; data?: { retry_after?: number } } })?.response
  const header = Number(r?.headers?.['retry-after'])
  return Number.isFinite(header) && header > 0 ? header : (r?.data?.retry_after ?? 5)
}
const statusOf = (e: unknown) => (e as { response?: { status?: number } })?.response?.status
type Dialog = { mode: 'add'; initial: RuleDraft; target: string } | { mode: 'edit'; index: number }

/**
 * THE PERSON'S OWN ROUTING RULES, as a page (design: docs/ui-user-personal-rules-design.md, P1). The draft is ONE text. The text
 * view edits it directly; the list view reads it with the lossless line model (utils/ruleset) and every list edit is an edit of
 * those lines written back as text, so switching views never changes a byte that was not edited (comments, blank lines, a line
 * the model cannot read, CRLF, the final newline). Typing in the text view is the code editor's: CodeMirror reads and writes
 * its own line breaks, so a CRLF list typed into there comes back with LF.
 *
 * Nothing is checked while typing: no marks, no request. Clicking Save runs the browser-side checks (rulesIssues), shows what
 * they found, stops on a blocking one, asks before saving over a warning, and only then sends the text. When the administrator
 * has turned self-service off, the same page shows the stored text read-only.
 */
export default function RulesPage() {
  const { t } = useMeT()
  const { t: tc } = useTranslation('common')
  const scope = useQueryScope()
  const profileQuery = useMyProfile(scope)
  const queryClient = useQueryClient()
  // Set when a save is refused with 403: the administrator switched self-service off after this page loaded.
  const [forbidden, setForbidden] = useState(false)
  const canEdit = !!profileQuery.data?.can_edit_personal_rules && !forbidden

  const [draft, setDraft] = useState('')
  const [saved, setSaved] = useState('')
  const [ready, setReady] = useState(false)
  const [loadError, setLoadError] = useState<unknown>(null)
  // What the subscription offers as targets and where the template puts these rules. null until it has loaded, and after a
  // failure: the page then works with what the text itself shows, and the server's save-time check still holds.
  const [ctx, setCtx] = useState<RulesContext | null>(null)
  const [attempt, setAttempt] = useState(0)
  const [view, setView] = useState<View>('list')
  const [issues, setIssues] = useState<Issue[] | null>(null)
  const [highlight, setHighlight] = useState<number | null>(null)
  const [dialog, setDialog] = useState<Dialog | null>(null)
  const [busy, setBusy] = useState(false)
  const editor = useRef<CodeEditorHandle>(null)
  const listBox = useRef<HTMLDivElement>(null)
  // The draft as of the latest render, for the end of a save, which must not act on the draft of the render that started it.
  const draftRef = useRef(draft)
  draftRef.current = draft
  // Which move button to focus once a moved row has been drawn at its new place.
  const refocus = useRef<{ line: number; dir: 'up' | 'down' } | null>(null)

  // Read fresh on every visit, so the page never shows a copy older than the visit (the old dialog did the same on open).
  useEffect(() => {
    let live = true
    setLoadError(null)
    getMyRules()
      .then(r => { if (live) { setDraft(r); setSaved(r); setReady(true) } })
      .catch(e => { if (live) setLoadError(e) })
    return () => { live = false }
  }, [attempt])

  // Counts successful saves. A context answer asked before a save describes the rules as they were then, so its
  // `degraded` is dropped when a save has gone through since (the rest of it, groups and the like, is still good).
  const saves = useRef(0)
  useEffect(() => {
    let live = true
    const askedAt = saves.current
    getMyRulesContext()
      .then(r => { if (live) setCtx(saves.current === askedAt ? r : { ...r, degraded: null }) })
      .catch(e => { if (live && statusOf(e) === 429) pushSnack(t('rules.rate_limited', { seconds: retrySeconds(e) }), 'warning') })
    return () => { live = false }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- t is stable per language and a change of it is no reason to ask again
  }, [attempt])

  const doc = useMemo(() => parseDoc(draft), [draft])
  // A line outside the dialect the list understands (parse.ts foreignOf) makes the document text-only, the way the admin
  // editor does: an edit beside such a line could change what the server reads.
  const textOnly = doc.foreign.length > 0
  const shown: View = textOnly ? 'text' : view
  // Not tied to canEdit: after a 403 the page is read-only but still shows text that was never saved, and leaving must still ask.
  const dirty = trimRules(draft) !== trimRules(saved)

  useUnsavedChanges(dirty, {
    confirm: () => confirm({ title: tc('ui.form.unsaved'), message: tc('ui.form.unsaved_leave'), confirmText: tc('ui.form.discard'), destructive: true, initialFocus: 'cancel' }),
  })

  // Every change of the text goes through here: what the save-time check said is about the text that was checked.
  const change = useCallback((text: string) => { setDraft(text); setIssues(null); setHighlight(null) }, [])
  const apply = (next: Doc) => change(serializeDoc(next))

  // Rows are keyed by position, so after a move the focused button stays on the slot while the line has gone to the next one:
  // the next Enter would move the other line back. Follow the line instead, to the same button on its new row, or to its
  // other move button where that one is off (the first or last row).
  useEffect(() => {
    const want = refocus.current
    if (!want) return
    refocus.current = null
    const row = listBox.current?.querySelector(`[data-line="${want.line}"]`)
    const pick = (d: string) => row?.querySelector<HTMLButtonElement>(`button[data-move="${d}"]`)
    const same = pick(want.dir)
    ;(same && !same.disabled ? same : pick(want.dir === 'up' ? 'down' : 'up'))?.focus()
  }, [draft])

  // The subscription's own groups when the server has answered; until then (or if it never does) the groups the list already
  // sends traffic to, in the order they first appear. Lines are never offered: a rule bound to a line breaks when it stops.
  const choices: TargetChoices = useMemo(() => {
    if (ctx) return { groups: ctx.groups, rematch: [] }
    const groups: string[] = []
    for (const l of doc.lines) {
      const target = l.kind === 'rule' ? l.rule?.target : undefined
      if (target && !isBuiltinTarget(target) && !groups.includes(target)) groups.push(target)
    }
    return { groups, rematch: [] }
  }, [doc, ctx])
  // Where a new rule goes by default, and what the examples name: the subscription's first group, else straight out.
  // A name the line format cannot hold (a comma, " #", a quote...) is not put into text we write: the example goes direct.
  const firstGroup = ctx?.groups[0] && !canWriteField(ctx.groups[0]) ? ctx.groups[0] : undefined
  const example = t('rules.example', { group: firstGroup ?? 'DIRECT', interpolation: { escapeValue: false } })

  // The text view mounts lazily, so a reveal asked while it is still loading is retried until the editor answers.
  const revealInText = useCallback((line: number) => {
    let tries = 0
    const go = () => {
      if (editor.current) { editor.current.revealLine(line); return }
      if (++tries < 20) setTimeout(go, 100)
    }
    go()
  }, [])

  // What the subscription dropped from the STORED rules. Its line numbers are the stored text's, so it is shown only
  // while the draft is still that text: after an edit the numbers would point at the wrong lines.
  const degraded = ctx?.degraded
  const degradedLines = degraded && !dirty
    ? { all: degraded.all, lines: [...new Set(degraded.lines.map(l => l.line))].sort((a, b) => a - b) }
    : null
  function showLine(line: number) {
    if (shown === 'text') { revealInText(line + 1); return }
    setHighlight(line)
    listBox.current?.querySelector(`[data-line="${line}"]`)?.scrollIntoView?.({ block: 'center' })
  }
  const show = (i: Issue) => showLine(i.line)

  function guarded(edit: () => void) {
    try { edit() } catch { pushSnack(t('rules.edit_failed'), 'error') }
  }

  const actions = {
    onMove: (index: number, to: number) => {
      if (to < 0) return
      const next = moveLine(doc, index, to)
      // Swapping two equal lines changes no text, so nothing is drawn again and a pending focus would fire on a later,
      // unrelated change.
      if (serializeDoc(next) !== draft) refocus.current = { line: to, dir: to < index ? 'up' : 'down' }
      apply(next)
    },
    onEdit: (index: number) => setDialog({ mode: 'edit', index }),
    onDuplicate: (index: number) => apply(duplicateLine(doc, index)),
    onDelete: (index: number) => apply(removeLine(doc, index)),
    onEditInText: (index: number) => { setView('text'); revealInText(index + 1) },
  }

  function quick(kind: QuickKind) {
    setDialog({ mode: 'add', initial: { type: 'DOMAIN-SUFFIX', value: '', options: [] }, target: kind === 'direct' ? 'DIRECT' : kind === 'block' ? 'REJECT' : firstGroup ?? '' })
  }

  function submitRule(rule: RuleDraft) {
    const target = rule.target ?? ''
    guarded(() => {
      if (dialog?.mode === 'edit') apply(editRule(doc, dialog.index, { type: rule.type, value: rule.value, target, options: rule.options }))
      else apply(appendRule(doc, { type: rule.type, value: rule.value, options: rule.options }, target))
    })
    setDialog(null)
  }

  async function save() {
    if (!canEdit || busy) return
    const found = collectIssues(doc, ctx ? { groups: ctx.groups, builtins: ctx.builtins, lines: ctx.lines } : null)
    setIssues(found)
    if (found.some(i => i.severity === 'blocking')) return
    if (found.some(i => i.severity === 'warning')) {
      const ok = await confirm({ title: t('rules.save_anyway_title'), message: t('rules.save_anyway_message'), confirmText: t('rules.save_anyway_confirm') })
      if (!ok) return
    }
    setBusy(true)
    const sentFrom = draft
    const next = trimRules(sentFrom)
    try {
      await updateMyRules(next)
      setSaved(next)
      // The server cleared what it had recorded as dropped when the rules were saved, so the notice from the context
      // fetched before is about text that is gone. Cleared here rather than refetching the context (a preview render and
      // a token); the next visit asks again. The profile's copy (the card on the overview, cached for 30 s) is refreshed.
      saves.current += 1
      setCtx(c => (c ? { ...c, degraded: null } : c))
      void queryClient.invalidateQueries({ queryKey: meKeys.profile(scope) })
      // The server stores the trimmed text, so the box shows what is stored, but only if nothing was typed since the click:
      // otherwise the newer text stays, and stays unsaved. Trimming moves line numbers only when blank lines were cut off the
      // top, in which case the findings (which named the old numbers) go.
      if (draftRef.current === sentFrom && next !== sentFrom) change(next)
      pushSnack(t('rules.saved'), 'success')
    } catch (e) {
      // 403 = the admin turned self-service editing off. The backend's own text is English only, so it is said here.
      const status = statusOf(e)
      const body = (e as { response?: { data?: { code?: string; errors?: RulesServerError[] } } })?.response?.data
      if (status === 400 && body?.code === 'personal_rules_invalid' && body.errors?.length) {
        // The server rendered the text and it does not build: the same bar, the same click-to-line, nothing was saved. Its line
        // numbers count from the trimmed text, which the blank lines cut off the top moved.
        if (draftRef.current === sentFrom) setIssues(serverIssues(body.errors, leadingBlankLines(sentFrom)))
        pushSnack(t('rules.not_built'), 'error')
      } else if (status === 429) {
        pushSnack(t('rules.rate_limited', { seconds: retrySeconds(e) }), 'warning')
      } else {
        if (status === 403) { setForbidden(true); void profileQuery.refetch() }
        pushSnack(status === 403 ? t('rules.disabled_toast') : t('rules.save_failed'), 'error')
      }
    } finally { setBusy(false) }
  }

  const frame = (children: React.ReactNode) => <div className="mx-auto w-full max-w-3xl p-4 sm:p-6">{children}</div>
  const back = (
    <Link to="/user/me" className="mb-3 inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
      <IconArrowLeft className="size-4" />{t('rules.back')}
    </Link>
  )

  if (loadError || profileQuery.isError) {
    return frame(<>{back}<ErrorState title={t('load_failed')} reason={loadError ?? profileQuery.error} retry={() => { setReady(false); setAttempt(a => a + 1); void profileQuery.refetch() }} /></>)
  }
  if (!ready || !profileQuery.data) {
    return frame(<>{back}<div role="status" aria-busy="true"><span className="sr-only">{tc('ui.feedback.loading')}</span><Skeleton className="mb-4 h-8 w-56" /><Skeleton className="h-60 w-full" /></div></>)
  }

  const exampleShown = shown === 'text' && canEdit && !draft.trim()
  return frame(
    <>
      {back}
      <PageHeader
        title={t('rules.title')}
        description={canEdit ? t('rules.hint') : t('rules.readonly_hint')}
        secondary={(
          <Tabs value={shown} onValueChange={v => setView(v as View)}>
            <TabsList aria-label={t('rules.view_label')}>
              <TabsTrigger value="list" disabled={textOnly}>{t('rules.view_list')}</TabsTrigger>
              <TabsTrigger value="text">{t('rules.view_text')}</TabsTrigger>
            </TabsList>
          </Tabs>
        )}
        primary={canEdit ? <AsyncButton disabled={!dirty} pending={busy} onClick={save}>{t('rules.save')}</AsyncButton> : undefined}
      />

      <div className="flex flex-col gap-3">
        {textOnly && (
          <Notice tone="info">
            <p className="font-medium">{t('rules.foreign_title')}</p>
            <ul className="mt-1 list-disc pl-4">
              {doc.foreign.slice(0, 6).map(f => <li key={f.id}>{t('rules.foreign_line', { line: f.line + 1, why: t(`rules.foreign_reason.${f.reason}`) })}</li>)}
              {doc.foreign.length > 6 && <li>{t('rules.foreign_more', { count: doc.foreign.length - 6 })}</li>}
            </ul>
          </Notice>
        )}
        {degradedLines && (
          <Notice tone="warning" testId="rules-degraded">
            {degradedLines.all ? <p>{t(degraded?.code === 'yaml' ? 'rules.degraded.all' : 'rules.degraded.all_render')}</p> : (
              <div>
                <p>{t('rules.degraded.lines_title')}</p>
                <p className="mt-1 flex flex-wrap gap-2">
                  {degradedLines.lines.map(n => (
                    <button key={n} type="button" className="font-medium underline underline-offset-4" onClick={() => showLine(n - 1 + leadingBlankLines(draft))}>{t('rules.degraded.line', { line: n })}</button>
                  ))}
                </p>
              </div>
            )}
          </Notice>
        )}
        {ctx?.placement === 'absent' && <Notice tone="warning">{t('rules.placement_absent')}</Notice>}
        {forbidden && dirty && <Notice tone="danger">{t('rules.not_saved_notice')}</Notice>}
        {issues && <IssueBar issues={issues} t={t} onShow={show} />}

        {shown === 'list' ? (
          <div ref={listBox}>
            <RulesList doc={doc} t={t} canEdit={canEdit} locked={busy} highlight={highlight} actions={actions} onQuick={quick}
              onAdd={() => setDialog({ mode: 'add', initial: { type: 'DOMAIN-SUFFIX', value: '', options: [] }, target: '' })} />
          </div>
        ) : (
          <div className="flex flex-col gap-2">
            <p className="text-xs text-muted-foreground">{t('rules.text_hint')}</p>
            <div className="overflow-hidden rounded-lg border">
              <LazyCodeEditor
                ref={editor} value={draft} onChange={change} language="plain" tabMovesFocus wrap readOnly={!canEdit} disabled={busy}
                ariaLabel={t('rules.title')} placeholder={example} minRows={12} maxRows={32}
              />
            </div>
            {/* One click to a starting point that can then be changed, instead of staring at the placeholder. */}
            {exampleShown && <div><Button type="button" variant="outline" disabled={busy} onClick={() => change(example)}>{t('rules.insert_example')}</Button></div>}
          </div>
        )}
      </div>

      {/* Open to a read-only account too: it changes nothing, and it asks only when Test is clicked. */}
      <div className="mt-4"><RouteTest t={t} draft={draft} onShowLine={showLine} /></div>

      {dialog && (() => {
        if (dialog.mode === 'add') {
          return <RuleEditDialog mode="add" initial={dialog.initial} target={{ value: dialog.target, choices }} onSubmit={submitRule} onClose={() => setDialog(null)} />
        }
        const rule = doc.lines[dialog.index]?.rule
        if (!rule) return null
        return (
          <RuleEditDialog
            mode="edit" initial={{ type: rule.type, value: rule.value, options: rule.options }} target={{ value: rule.target, choices }}
            onSubmit={submitRule} onClose={() => setDialog(null)}
          />
        )
      })()}
    </>,
  )
}
