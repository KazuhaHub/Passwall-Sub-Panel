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
  code: 'value' | 'match' | 'shadowed' | 'singbox' | 'unparsed' | 'target_new' | 'target_line' | 'server'
  /** Index in the document; -1 for a server finding that names no line. */
  line: number
  /** `value`: which problem, as the key under `common:ruleset.validate`. */
  problem?: ValueProblem
  /** `shadowed`: the earlier line that already decides it. */
  by?: number
  /** `singbox`: the type sing-box skips. */
  type?: string
  /** `target_new` / `target_line`: the target as written. */
  name?: string
  /** `target_new`: the existing group whose name is closest, when one is close. */
  near?: string
  /** `server`: the server's code (yaml, not_string, line_unavailable, ...) and the clients that failed on it. */
  serverCode?: string
  clients?: string[]
}

/** What the page knows about the subscription's targets (GET /user/me/rules/context); absent until it has loaded. */
export interface TargetContext { groups: readonly string[]; builtins: readonly string[]; lines: readonly string[] }

function distance(a: string, b: string): number {
  const prev = Array.from({ length: b.length + 1 }, (_, i) => i)
  for (let i = 1; i <= a.length; i++) {
    let diag = prev[0]
    prev[0] = i
    for (let j = 1; j <= b.length; j++) {
      const up = prev[j]
      prev[j] = Math.min(prev[j] + 1, prev[j - 1] + 1, diag + (a[i - 1] === b[j - 1] ? 0 : 1))
      diag = up
    }
  }
  return prev[b.length]
}

/**
 * The existing group a mistyped target most likely meant: same name ignoring case and surrounding space, one containing the other,
 * or a few edits apart (a third of the length at most, so a short name must be nearly identical). null when nothing is close.
 */
export function nearestGroup(name: string, groups: readonly string[]): string | null {
  const n = name.trim().toLowerCase()
  if (!n) return null
  let best: string | null = null
  let bestScore = Infinity
  for (const g of groups) {
    const x = g.trim().toLowerCase()
    const d = x === n ? 0 : (x.includes(n) || n.includes(x)) && Math.min(x.length, n.length) >= 2 ? 1 : distance(x, n)
    if (d <= Math.max(1, Math.floor(Math.max(x.length, n.length) / 3)) && d < bestScore) { best = g; bestScore = d }
  }
  return best
}

/** How many blank lines trimRules takes off the top: the server counts its lines from after them. */
export function leadingBlankLines(s: string): number {
  const lines = s.split('\n')
  let n = 0
  while (n < lines.length && BLANK.test(lines[n])) n++
  return n
}

/**
 * The server's findings (a 400 from PUT /user/me/rules) as issues of the document that was sent. `lead` is leadingBlankLines of
 * the draft: the server numbers the trimmed text. Both clients usually fail on the same line for the same reason, so those are
 * one finding naming both.
 */
export function serverIssues(errors: readonly { client: string; line: number; code: string }[], lead: number): Issue[] {
  const merged = new Map<string, Issue>()
  for (const e of errors) {
    const line = e.line >= 1 ? e.line - 1 + lead : -1
    const key = `${line}/${e.code}`
    const found = merged.get(key)
    if (found) found.clients = [...(found.clients ?? []), e.client]
    else merged.set(key, { severity: 'blocking', code: 'server', line, serverCode: e.code, clients: [e.client] })
  }
  return [...merged.values()].sort((a, b) => a.line - b.line)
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
export function collectIssues(doc: Doc, targets?: TargetContext | null): Issue[] {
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
    // A target the subscription does not have. Mihomo refuses a rule whose group is missing, so the server makes the group;
    // that is only what was meant when the person chose "new group", hence a warning to confirm. A line name is the older habit
    // and breaks quietly when the line is stopped, hence a note pointing at groups.
    if (targets && rule.structured && rule.target && !targets.builtins.includes(rule.target) && !targets.groups.includes(rule.target)) {
      if (targets.lines.includes(rule.target)) out.push({ severity: 'info', code: 'target_line', line, name: rule.target })
      else out.push({ severity: 'warning', code: 'target_new', line, name: rule.target, near: nearestGroup(rule.target, targets.groups) ?? undefined })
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
