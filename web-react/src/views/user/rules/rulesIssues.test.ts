import { describe, expect, it } from 'vitest'
import { parseDoc } from '@/utils/ruleset/parse'
import { collectIssues, leadingBlankLines, nearestGroup, serverIssues, trimRules, type TargetContext } from './rulesIssues'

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

describe('what the subscription knows about targets', () => {
  const targets: TargetContext = { groups: ['Proxy', '🎬 Media'], builtins: ['DIRECT', 'REJECT'], lines: ['Tokyo'] }
  const found = (s: string) => collectIssues(parseDoc(s), targets)

  it('says nothing about a group, a built-in, or any target while the subscription is not known', () => {
    expect(found('- DOMAIN,a.example,Proxy\n- DOMAIN,b.example,DIRECT\n')).toEqual([])
    expect(collectIssues(parseDoc('- DOMAIN,a.example,Nowhere\n'))).toEqual([])
  })

  it('warns that an unknown target creates a group, and names the nearest existing one', () => {
    expect(found('- DOMAIN,a.example,Proxxy\n')).toEqual([{ severity: 'warning', code: 'target_new', line: 0, name: 'Proxxy', near: 'Proxy' }])
    expect(found('- DOMAIN,a.example,Gaming\n')).toEqual([{ severity: 'warning', code: 'target_new', line: 0, name: 'Gaming', near: undefined }])
  })

  it('notes a target that is a line and suggests a group, without asking for confirmation', () => {
    expect(found('- DOMAIN,a.example,Tokyo\n')).toEqual([{ severity: 'info', code: 'target_line', line: 0, name: 'Tokyo' }])
  })

  it('finds the nearest group by case, containment or a few edits, and by nothing else', () => {
    expect(nearestGroup('proxy', ['Proxy'])).toBe('Proxy')
    expect(nearestGroup('Media', ['🎬 Media'])).toBe('🎬 Media')
    expect(nearestGroup('Prxy', ['Proxy', 'Other'])).toBe('Proxy')
    expect(nearestGroup('Gaming', ['Proxy'])).toBeNull()
    expect(nearestGroup('', ['Proxy'])).toBeNull()
  })
})

describe('the server\'s findings', () => {
  it('count from the trimmed text, so the blank lines cut off the top are added back', () => {
    expect(leadingBlankLines('\n \n- a')).toBe(2)
    expect(leadingBlankLines('- a')).toBe(0)
    expect(serverIssues([{ client: 'mihomo', line: 2, code: 'not_string' }], 2)).toEqual([
      { severity: 'blocking', code: 'server', line: 3, serverCode: 'not_string', clients: ['mihomo'] },
    ])
  })

  it('are one finding when both clients fail on the same line, and keep a line-less one', () => {
    const found = serverIssues([
      { client: 'mihomo', line: 1, code: 'yaml' }, { client: 'sing-box', line: 1, code: 'yaml' }, { client: 'sing-box', line: 0, code: 'rule' },
    ], 0)
    expect(found).toEqual([
      { severity: 'blocking', code: 'server', line: -1, serverCode: 'rule', clients: ['sing-box'] },
      { severity: 'blocking', code: 'server', line: 0, serverCode: 'yaml', clients: ['mihomo', 'sing-box'] },
    ])
  })
})
