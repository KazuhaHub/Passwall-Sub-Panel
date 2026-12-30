import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

/**
 * The `content` of a default rule set as the panel shipped it, read from the Go source tree: a real ~8k-rule
 * document for the editor to handle. It is a frozen copy (the last rule set maintained in this repository), not the
 * embedded file, which is a release of the rules repository and changes with every release taken: these tests
 * count groups and rules, and are about the editor, not about which domains are listed this week. The YAML block
 * scalar is un-indented by hand, which is all this file needs (a `|` block with the default clip chomping: every
 * line, one trailing newline).
 */
export function defaultRulesContent(): string {
  // Tests run from web-react/ (npm test); the file is two levels up in the Go tree. Not import.meta.url: under jsdom that is an http address.
  const path = resolve(process.cwd(), '../internal/seed/testdata/default-rules-serial-0.yaml')
  const lines = readFileSync(path, 'utf8').split('\n')
  const start = lines.findIndex(l => l === 'content: |')
  if (start < 0) throw new Error('seed rule set has no content block')
  const body = lines.slice(start + 1)
  while (body.length > 0 && body[body.length - 1] === '') body.pop()
  return body.map(l => (l.startsWith('  ') ? l.slice(2) : l)).join('\n') + '\n'
}
