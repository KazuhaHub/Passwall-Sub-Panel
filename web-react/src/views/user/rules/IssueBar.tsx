import type { TFunction } from 'i18next'
import { Notice } from '@/components/common/Notice'
import type { Issue, IssueSeverity } from './rulesIssues'

const SHOWN = 8
const TONE = { blocking: 'danger', warning: 'warning', info: 'info' } as const

/** The sentence for one finding. Line numbers are the ones the text view shows (the index plus one). */
export function issueText(t: TFunction, i: Issue): string {
  switch (i.code) {
    case 'value': return t('rules.issues.value', { why: t(`common:ruleset.validate.${i.problem}`) })
    case 'match': return t('rules.issues.match')
    case 'shadowed': return t('rules.issues.shadowed', { by: (i.by ?? 0) + 1 })
    case 'unparsed': return t('rules.issues.unparsed')
    case 'singbox': return t('rules.issues.singbox', { type: i.type })
    case 'target_line': return t('rules.issues.target_line', { name: i.name })
    case 'target_new': return i.near ? t('rules.issues.target_new_near', { name: i.name, near: i.near }) : t('rules.issues.target_new', { name: i.name })
    case 'server': {
      const known = ['yaml', 'not_string', 'line_unavailable', 'line_duplicate', 'target_invalid'].includes(i.serverCode ?? '')
      return t('rules.issues.server', { clients: (i.clients ?? []).map(c => t(`rules.client.${c === 'sing-box' ? 'singbox' : c}`, { defaultValue: c })).join(' / '), why: t(`rules.server.${known ? i.serverCode : 'rule'}`) })
    }
  }
}

/**
 * What the save-time check found, worst first, each finding a button that points at its line. It exists only after a click
 * on Save and goes away as soon as the text changes (the page clears it), so it never describes text that is not there.
 */
export function IssueBar({ issues, t, onShow }: { issues: readonly Issue[]; t: TFunction; onShow: (i: Issue) => void }) {
  if (issues.length === 0) return null
  const groups = (['blocking', 'warning', 'info'] as IssueSeverity[]).map(s => [s, issues.filter(i => i.severity === s)] as const).filter(([, l]) => l.length > 0)
  return (
    <div className="flex flex-col gap-2" data-testid="rules-issues">
      {groups.map(([severity, list]) => (
        <Notice key={severity} tone={TONE[severity]}>
          <p className="font-medium">{t(`rules.issues.${severity}`)}</p>
          <ul className="mt-1 flex flex-col gap-0.5">
            {list.slice(0, SHOWN).map(i => (
              <li key={`${i.code}-${i.serverCode ?? ''}-${i.line}`}>
                {i.line < 0 ? <span>{issueText(t, i)}</span> : (
                  <button type="button" className="text-left underline-offset-2 hover:underline focus-visible:underline" aria-label={t('rules.issues.show', { line: i.line + 1 })} onClick={() => onShow(i)}>
                    <span className="font-medium tabular-nums">{t('rules.issues.line', { line: i.line + 1 })}</span>
                    {' · '}
                    {issueText(t, i)}
                  </button>
                )}
              </li>
            ))}
            {list.length > SHOWN && <li className="text-muted-foreground">{t('rules.issues.more', { count: list.length - SHOWN })}</li>}
          </ul>
        </Notice>
      ))}
    </div>
  )
}
