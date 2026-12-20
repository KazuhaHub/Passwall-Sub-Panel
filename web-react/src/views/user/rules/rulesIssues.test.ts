import { describe, expect, it } from 'vitest'
import { parseDoc } from '@/utils/ruleset/parse'
import { collectIssues, trimRules } from './rulesIssues'

const issues = (s: string) => collectIssues(parseDoc(s))

describe('the checks run when the person saves', () => {
  it('finds nothing wrong with a plain list', () => {
    expect(issues('# mine\n- DOMAIN-SUFFIX,openai.com,Proxy\n- IP-CIDR,10.0.0.0/8,DIRECT,no-resolve\n')).toEqual([])
  })

  it('blocks a value the editor knows is wrong, naming the line', () => {
    expect(issues('- DOMAIN,ok.example,DIRECT\n- IP-CIDR,10.0.0.0/99,DIRECT\n')).toEqual([
      { severity: 'blocking', code: 'value', line: 1, problem: 'value_cidr' },
    ])
  })

  it('warns about MATCH, because the site rules after it never apply', () => {
    expect(issues('- DOMAIN,a.example,DIRECT\n- MATCH,Proxy\n').map(i => [i.severity, i.code, i.line])).toContainEqual(['warning', 'match', 1])
  })

  it('says a rule that an earlier one already covers never matches (information only)', () => {
    const found = issues('- DOMAIN-SUFFIX,example.com,DIRECT\n- DOMAIN,a.example.com,REJECT\n')
    expect(found).toHaveLength(1)
    expect(found[0]).toMatchObject({ severity: 'info', code: 'shadowed', line: 1, by: 0 })
  })

  it('notes a type sing-box does not keep', () => {
    expect(issues('- DOMAIN-REGEX,^a\\.example$,DIRECT\n').map(i => [i.severity, i.code, i.line, i.type])).toEqual([['info', 'singbox', 0, 'DOMAIN-REGEX']])
  })

  it('sorts blocking before warning before information, then by line', () => {
    const found = issues('- DOMAIN-REGEX,^a$,DIRECT\n- MATCH,Proxy\n- IP-CIDR,bad,DIRECT\n')
    expect(found.map(i => i.severity)).toEqual(['blocking', 'warning', 'info'])
  })

  it('does not read a comment or a blank line as a rule', () => {
    expect(issues('# MATCH,x\n\n')).toEqual([])
  })

  it('notes a line the list cannot read, as information that does not stop the save', () => {
    expect(issues("- DOMAIN,a.example,DIRECT\n- 'DOMAIN,q.example,DIRECT'\n")).toEqual([{ severity: 'info', code: 'unparsed', line: 1 }])
  })
})

// The same table is in internal/service/user/personal_rules_test.go (trimPersonalRulesCases): the page and the server must agree on
// what the stored text is, and on what counts as whitespace (Go's unicode.IsSpace set; U+FEFF is not in it).
const TRIM_CASES: [string, string, string][] = [
  ['tab indent is stripped', '\t- x', '- x'],
  ['full-width space is stripped', '\u3000- x\n- y', '- x\n- y'],
  ['spaces then a tab are stripped', '  \t- x', '- x'],
  ['a plain space indent is kept', '  - x\n  - y', '  - x\n  - y'],
  ['next-line trailing is stripped', '- x\u0085', '- x'],
  ['a byte order mark is not whitespace', '- x\ufeff', '- x\ufeff'],
  ['crlf and blank edges', '\r\n  - a\r\n  - b \r\n\r\n', '  - a\r\n  - b'],
  ['all blank', '  \n\t\n\u3000', ''],
  ['only spaces', '   ', ''],
  ['no-break space first', '\u00a0 - x', '- x'],
  ['space then full-width space', ' \u3000- x', '- x'],
  ['a stray first-line space is stripped', ' - a\n- b', '- a\n- b'],
  ['a first-line indent the next line lacks is stripped', '  - a\n- b', '- a\n- b'],
  ['a consistent indent is kept', '  - a\n  - b', '  - a\n  - b'],
  ['a comment line may sit anywhere', '  - a\n# c\n  - b', '  - a\n# c\n  - b'],
  ['a single line has no indent to keep', '  - a', '- a'],
  ['deeper continuation lines count as starting with the indent', '  - a\n    cont\n  - b', '  - a\n    cont\n  - b'],
  ['a later line with less indent than the first', '  - a\n - b', '- a\n - b'],
]

describe('trimRules', () => {
  it.each(TRIM_CASES)('%s', (_name, input, want) => {
    expect(trimRules(input)).toBe(want)
  })
})
