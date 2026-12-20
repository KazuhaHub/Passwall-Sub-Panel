import { useState, type ReactNode } from 'react'
import type { TFunction } from 'i18next'
import { Notice } from '@/components/common/Notice'
import { Button } from '@/components/ui/button'
import type { ExplainReason, ExplainResponse, ExplainRuleRef, ExplainWarning } from '@/api/rules'

/**
 * What the view reads of an answer: the admin's ExplainResponse is one, and so is the signed-in person's own (which has no group,
 * template or user id, and names a rule set by its display name).
 */
export type ExplainView = Pick<ExplainResponse, 'result' | 'branches' | 'branches_total' | 'also_matching' | 'also_matching_total' | 'personal_rules'> & { pass_skipped?: ExplainRuleRef[]; warnings?: ExplainWarning[] }
import { isBuiltinTarget } from '@/components/rules/targets'

const SHOWN_ALSO = 8
const SHOWN_BRANCHES = 5

const WARNING_TONE: Record<ExplainWarning, 'warning' | 'info'> = { draft_not_in_template: 'warning', draft_disabled: 'warning', unconfirmed_lines: 'info' }

/**
 * The server's answer to "where does this connection go in the subscription a client of this template gets" (design 4.2 B4),
 * worded: the first rule that matches and where it is (the user's personal rules, the direct subscription domain rule, a rule
 * set or the template itself), whether matching goes on past it, the lines that could not be decided, the rules below that match
 * too, and what the server said about how the answer was put together.
 *
 * A line of THIS rule set is a link to that line in the editor; a line of any other source is only named.
 */
export function ExplainResultView({ t, response, draftSlug = '', draftName = '', stale, onJump, onJumpPersonal }: {
  t: TFunction
  response: ExplainView
  /** The rule set being edited, when the page edits one: its lines open in the editor. */
  draftSlug?: string
  draftName?: string
  /** What is on screen differs from what was asked: say so rather than let an old answer pass for the current one. */
  stale: boolean
  /** Opens a line (counted from 0) of this rule set's rules in the editor; absent when that is not possible. */
  onJump?: (line: number) => void
  /** Opens a line (1-based, as the server counts) of the person's own personal rules; absent when that is not possible. */
  onJumpPersonal?: (line: number) => void
}) {
  const { result, branches, branches_total: branchesTotal, also_matching: also, also_matching_total: alsoTotal, pass_skipped: passed = [], warnings = [] } = response
  const [allAlso, setAllAlso] = useState(false)
  const first = result.rule !== undefined ? (result as ExplainRuleRef) : null

  // The admin answer always numbers a rule; the portal's answer omits the line for anything but
  // the person's own rules (a rule-set line number tells them nothing they can open), so a missing
  // line reads as 0, "no line to show".
  const lineOf = (r: ExplainRuleRef) => r.line ?? 0
  const sourceLabel = (r: ExplainRuleRef) => (r.source === 'rule_set'
    ? t('common:ruleset.explain.source.rule_set', { name: r.rule_set === draftSlug ? (draftName || draftSlug) : r.rule_set })
    : t(`common:ruleset.explain.source.${r.source}`))
  // Only a line of this rule set can be opened here; the line is 1-based in the response and counted from 0 by the editor.
  const own = (r: ExplainRuleRef) => r.source === 'rule_set' && r.rule_set === draftSlug && lineOf(r) > 0 && onJump !== undefined
  const where = (r: ExplainRuleRef): ReactNode => {
    const line = lineOf(r)
    const label = t('common:ruleset.explain.line', { line: line.toLocaleString() })
    return (
      <span className="flex flex-wrap items-center gap-x-1.5 text-xs">
        <span className="font-medium">{sourceLabel(r)}</span>
        {line > 0 && r.source !== 'subscription_domain' && r.source !== 'node_addresses' && (
          <>
            <span aria-hidden className="text-muted-foreground">·</span>
            {r.source === 'personal' && onJumpPersonal
              ? <button type="button" className="font-medium underline underline-offset-4" aria-label={t('common:ruleset.explain.go_to_line', { line: line.toLocaleString() })} onClick={() => onJumpPersonal(line)}>{label}</button>
              : own(r)
              ? <button type="button" className="font-medium underline underline-offset-4" aria-label={t('common:ruleset.explain.go_to_line', { line: line.toLocaleString() })} onClick={() => onJump!(line - 1)}>{label}</button>
              : <span className="text-muted-foreground">{label}</span>}
          </>
        )}
      </span>
    )
  }
  const card = (r: ExplainRuleRef, key: string, extra?: ReactNode) => (
    <li key={key} className="flex min-w-0 flex-col gap-0.5 rounded-md border px-2 py-1.5">
      {where(r)}
      <code className="font-mono text-xs break-all">{r.rule}</code>
      {extra}
    </li>
  )
  const reasonText = (r: ExplainRuleRef) => {
    const reason = (r.reason ?? 'unsupported') as ExplainReason
    return t(`common:ruleset.explain.server.reason.${reason}`)
  }

  const target = result.target ?? ''
  const goes = first && (isBuiltinTarget(target) && target !== 'PASS'
    ? t('common:ruleset.explain.goes_builtin', { action: t(`common:ruleset.explain.action.${target}`) })
    : result.group_default
      ? t('common:ruleset.explain.server.goes_group_default', { target, default: result.group_default })
      : t('common:ruleset.explain.goes_group', { target }))
  const shownAlso = allAlso ? also : also.slice(0, SHOWN_ALSO)
  const allUnreachable = also.length > 0 && also.every(a => a.status === 'unreachable')

  return (
    <>
      {stale && <Notice tone="info">{t('common:ruleset.explain.server.stale')}</Notice>}
      {warnings.map(w => <Notice key={w} tone={WARNING_TONE[w] ?? 'info'}>{t(`common:ruleset.explain.server.warning.${w}`)}</Notice>)}
      {response.personal_rules === 'not_in_template' && <Notice tone="warning">{t('common:ruleset.explain.server.personal.not_in_template')}</Notice>}
      {response.personal_rules !== 'not_in_template' && <p className="text-xs text-muted-foreground">{t(`common:ruleset.explain.server.personal.${response.personal_rules}`)}</p>}

      {result.state === 'undecided' && (
        <>
          <Notice tone="warning">
            <p className="font-medium">{t('common:ruleset.explain.uncertain_title')}</p>
            <p>{t('common:ruleset.explain.uncertain_body')}</p>
          </Notice>
          <ul className="flex flex-col gap-1.5">
            {branches.slice(0, SHOWN_BRANCHES).map((b, i) => card(b, `b${i}`, (
              <>
                <span className="text-xs">{reasonText(b)}</span>
                {b.target !== '' && <span className="text-xs text-muted-foreground">{t('common:ruleset.explain.branch_if_match', { target: b.target })}</span>}
              </>
            )))}
            {branchesTotal > SHOWN_BRANCHES && <li className="text-xs text-muted-foreground">{t('common:ruleset.explain.more_count', { count: (branchesTotal - SHOWN_BRANCHES).toLocaleString() })}</li>}
          </ul>
          {first && <p className="text-xs text-muted-foreground">{t('common:ruleset.explain.branch_else')}</p>}
        </>
      )}

      {passed.map((p, i) => (
        <p key={`p${i}`} className="text-xs text-muted-foreground">{t('common:ruleset.explain.server.passed', { rule: p.rule, where: lineOf(p) > 0 && p.source !== 'subscription_domain' && p.source !== 'node_addresses' ? `${sourceLabel(p)} · ${t('common:ruleset.explain.line', { line: lineOf(p).toLocaleString() })}` : sourceLabel(p) })}</p>
      ))}

      {first ? (
        <div className="flex flex-col gap-2 rounded-lg border bg-muted/30 p-3">
          <ul className="flex flex-col">{card(first, 'first')}</ul>
          <p className="font-medium">{goes}</p>
        </div>
      ) : result.state === 'no_match' ? (
        <p>{t('common:ruleset.explain.no_match')}</p>
      ) : (
        <p>{t('common:ruleset.explain.no_certain')}</p>
      )}

      {result.state === 'continues' && first && (
        <Notice tone="warning">
          <p className="font-medium">{t('common:ruleset.explain.continues_title')}</p>
          <p>{t(`common:ruleset.explain.server.via.${result.continues_via ?? 'pass'}`, { target })}</p>
        </Notice>
      )}

      {alsoTotal > 0 && (
        <div className="flex flex-col gap-1.5">
          <p className="text-xs text-muted-foreground">{t(allUnreachable ? 'common:ruleset.explain.also_matching' : 'common:ruleset.explain.also_may_apply', { count: alsoTotal.toLocaleString() })}</p>
          <ul className="flex flex-col gap-1.5">
            {shownAlso.map((a, i) => card(a, `a${i}`, <span className="text-xs text-muted-foreground">{a.target}</span>))}
          </ul>
          {!allAlso && alsoTotal > SHOWN_ALSO && (
            <div><Button variant="ghost" size="sm" onClick={() => setAllAlso(true)}>{t('common:ruleset.explain.more_count', { count: (Math.max(also.length, SHOWN_ALSO) - SHOWN_ALSO).toLocaleString() })}</Button></div>
          )}
        </div>
      )}
    </>
  )
}
