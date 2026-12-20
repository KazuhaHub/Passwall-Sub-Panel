import { continuation } from '@/utils/ruleset/continuation'
import { findShadowed } from '@/utils/ruleset/lint'
import type { Doc } from '@/utils/ruleset/parse'
import { singboxSupports } from '@/components/rules/ruleTypes'
import { validateRuleValue, type ValueProblem } from '@/utils/ruleset/validate'

export type IssueSeverity = 'blocking' | 'warning' | 'info'

/**
 * One thing the save-time check found. `line` is the index in the document (from 0; the page shows it plus one, the number the
 * text view shows).
 */
export interface Issue {
  severity: IssueSeverity
  code: 'value' | 'match' | 'shadowed' | 'singbox' | 'unparsed'
  line: number
  /** `value`: which problem, as the key under `common:ruleset.validate`. */
  problem?: ValueProblem
  /** `shadowed`: the earlier line that already decides it. */
  by?: number
  /** `singbox`: the type sing-box skips. */
  type?: string
}

// Go's unicode.IsSpace, spelled out. Not `\s`: that includes U+FEFF and leaves out U+0085, and the server must read the same text.
const WS = '\\t\\n\\v\\f\\r \\u0085\\u00a0\\u1680\\u2000-\\u200a\\u2028\\u2029\\u202f\\u205f\\u3000'
const LEADING_WS = new RegExp(`^[${WS}]+`)
const TRAILING_WS = new RegExp(`[${WS}]+$`)
const BLANK = new RegExp(`^[${WS}]*$`)
const STARTS_WITH_WS = new RegExp(`^[${WS}]`)

/**
 * What is sent to the server (the backend's `trimPersonalRules` does the same, and both are tested against one table):
 * leading blank lines and trailing whitespace go. The first non-blank line's leading run R of plain spaces is kept only when
 * it can be the list's indent: R is not empty, what follows it is not whitespace (a tab or a full-width space is not YAML
 * indentation), and there is a later line that is neither blank nor a comment and every such line starts with R. Otherwise all
 * of that line's leading whitespace goes. Why: yaml.v3 reads " - a\n- b" as a ONE-item sequence without an error, so rule b
 * would silently vanish from the subscription; and for "  - a\n  - b" stripping only line one would make line two read as
 * indented differently.
 */
export function trimRules(s: string): string {
  const lines = s.split('\n')
  while (lines.length > 0 && BLANK.test(lines[0])) lines.shift()
  if (lines.length === 0) return ''
  const first = lines[0]
  const run = /^ */.exec(first)![0]
  let keep = run !== '' && !STARTS_WITH_WS.test(first.slice(run.length, run.length + 1))
  if (keep) {
    const later = lines.slice(1).filter(l => { const body = l.replace(LEADING_WS, ''); return body !== '' && !BLANK.test(body) && !body.startsWith('#') })
    keep = later.length > 0 && later.every(l => l.startsWith(run))
  }
  if (!keep) lines[0] = first.replace(LEADING_WS, '')
  return lines.join('\n').replace(TRAILING_WS, '')
}

const ORDER: Record<IssueSeverity, number> = { blocking: 0, warning: 1, info: 2 }

/**
 * THE BROWSER-SIDE CHECK OF A PERSONAL LIST, run once when the person asks to save (never while they type).
 *  - blocking: a value the form would refuse (a CIDR that is not one);
 *  - warning: a MATCH, which ends the list so the site rules that come after the personal ones never apply;
 *  - info: a rule an earlier one already covers, and a type sing-box silently skips.
 * Only structured rules are value-checked: a logical rule or a type the form does not know is the person's own text, which
 * the editor does not claim to understand. A document with a foreign line (see parse.ts) is checked line by line only, since
 * statements about order are unreliable there (findShadowed already declines).
 */
export function collectIssues(doc: Doc): Issue[] {
  const out: Issue[] = []
  doc.lines.forEach((l, line) => {
    // Kept as written, but the editor does not understand it, so nobody can say what it does to the subscription.
    if (l.kind === 'text') out.push({ severity: 'info', code: 'unparsed', line })
    const rule = l.rule
    if (l.kind !== 'rule' || !rule) return
    const upper = rule.type.toUpperCase()
    if (rule.structured) {
      const problem = validateRuleValue(rule.type, rule.value)
      if (problem) out.push({ severity: 'blocking', code: 'value', line, problem })
    }
    if (upper === 'MATCH') out.push({ severity: 'warning', code: 'match', line })
    if (!singboxSupports(upper)) out.push({ severity: 'info', code: 'singbox', line, type: rule.type })
  })
  // Nothing is known here about the subscriber's groups, so every group counts as one Mihomo may carry on past (the
  // conservative reading: a finding is only reported when the earlier rule certainly ends the match).
  for (const f of findShadowed(doc, continuation(null, []))) {
    out.push({ severity: 'info', code: 'shadowed', line: f.line, by: f.by })
  }
  return out.sort((a, b) => ORDER[a.severity] - ORDER[b.severity] || a.line - b.line)
}
