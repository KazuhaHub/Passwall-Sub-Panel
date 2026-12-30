import { isOwnRulesClose, isOwnRulesMarker, type Block } from './blocks'
import { canWriteField } from './scalar'
import { isGoSpace, normalizeTarget, quoteLike } from './target'
import { listIndent, makeDoc, scanRule, targetIndex, type Doc, type Line, type Span } from './parse'

/**
 * Every edit the editor can make, as a pure function from document to document. The rule that matters (design 3.12,
 * invariant B): an edit changes only the lines it names. A line that is only moved keeps its text exactly; a line
 * that is changed keeps everything the change did not touch (spacing, the line ending); new lines are written in the
 * plain form `<indent>- TYPE,value,target[,option...]` with the indent and line ending of the lines beside them.
 */

export interface NewRule {
  type: string
  value: string
  options?: string[]
}

/** How new lines are written: the nearest rule line's indent and whether the document uses CRLF. */
export interface RuleStyle {
  indent: string
  cr: '' | '\r'
}

/**
 * How lines written at `at` look: the list's indent, and CRLF when the document uses it. The one place CRLF is not
 * written is a line that becomes the unterminated last line of a document with no final newline.
 */
export function styleNear(doc: Doc, at: number): RuleStyle {
  const terminated = doc.trailingNewline || at < doc.lines.length
  const lastBare = doc.trailingNewline ? doc.lines.length : doc.lines.length - 1
  const crlf = doc.lines.slice(0, lastBare).some(l => l.raw.endsWith('\r'))
  return { indent: listIndent(doc) ?? '', cr: crlf && terminated ? '\r' : '' }
}

export function formatRule(rule: NewRule, target: string, style: RuleStyle): string {
  const bad = canWriteField(rule.type) ?? canWriteField(rule.value) ?? canWriteField(target)
  if (bad) throw new Error(`cannot write rule field (${bad})`)
  return `${style.indent}- ${rule.type},${rule.value},${target}${(rule.options ?? []).map(o => ',' + o).join('')}${style.cr}`
}

type Raw = { raw: string; id?: number }

/** Every edit ends here: the lines are read again as a whole (the kind of a line depends on the list's indent), ids kept. */
function build(doc: Doc, lines: readonly Raw[], trailingNewline = doc.trailingNewline): Doc {
  return makeDoc(lines, trailingNewline)
}

function splice(doc: Doc, start: number, remove: number, insert: readonly Raw[]): Doc {
  const lines: Raw[] = doc.lines.slice()
  lines.splice(start, remove, ...insert)
  // A document that had no lines ends with a newline once it has some, like every list a person saves.
  return build(doc, lines, doc.lines.length === 0 && insert.length > 0 ? true : doc.trailingNewline)
}

const trimmed = (raw: string, s: Span): Span => {
  let a = s.start
  let b = s.end
  while (a < b && isGoSpace(raw[a])) a++
  while (b > a && isGoSpace(raw[b - 1])) b--
  return { start: a, end: b }
}

export interface RulePatch {
  type?: string
  value?: string
  target?: string
  /** The whole list of options after the target. */
  options?: string[]
}

/**
 * Rewrites the named fields of one line in place. A field that already has the asked value is not touched, so a patch
 * that changes nothing returns the very same text. Not a rule line: returned as is.
 */
export function rewriteRule(raw: string, patch: RulePatch): string {
  const scan = scanRule(raw)
  if (!scan) return raw
  const { fields, spans } = scan
  let out = raw
  // Offsets stay valid if the edits run from the right end to the left.
  if (patch.options !== undefined && fields.length >= 3) {
    const current = fields.slice(3).filter(f => f !== '')
    if (current.join('\u0000') !== patch.options.join('\u0000')) {
      if (patch.options.some(o => canWriteField(o))) throw new Error('cannot write rule option')
      const end = trimmed(raw, spans[2]).end
      out = raw.slice(0, end) + patch.options.map(o => ',' + o).join('') + raw.slice(scan.bodyEnd)
    }
  }
  const replace = (index: number, value: string | undefined, asTarget = false) => {
    if (value === undefined || index < 0 || index >= fields.length) return
    if (asTarget ? normalizeTarget(fields[index]) === value : fields[index] === value) return
    // Only what is being written is checked: a field the edit leaves alone may be something the model would not write
    // (the seeded `AND,((NETWORK,UDP),(DST-PORT,443))` has commas in its value) and stays as it is.
    if (canWriteField(value)) throw new Error('cannot write rule field')
    const s = trimmed(raw, spans[index])
    out = out.slice(0, s.start) + (asTarget ? quoteLike(fields[index], value) : value) + out.slice(s.end)
  }
  // The target is whichever field the backend reads it from (targetIndex), not always the third; a quoted one stays quoted.
  replace(targetIndex(fields), patch.target, true)
  replace(1, patch.value)
  replace(0, patch.type)
  return out
}

/** Rewrites the target of a rule line in the field the backend reads it from (targetIndex). A line with no target field is left alone. */
function retargetRaw(raw: string, target: string): string {
  if (canWriteField(target)) throw new Error('cannot aim a rule at an empty or unwritable target')
  const scan = scanRule(raw)
  if (!scan) return raw
  const index = targetIndex(scan.fields)
  if (index < 0 || normalizeTarget(scan.fields[index]) === target) return raw
  const s = trimmed(raw, scan.spans[index])
  // The new name goes inside the quotes the field already had.
  return raw.slice(0, s.start) + quoteLike(scan.fields[index], target) + raw.slice(s.end)
}

function replaceLine(doc: Doc, i: number, raw: string): Doc {
  if (doc.lines[i].raw === raw) return doc
  const lines: Raw[] = doc.lines.slice()
  lines[i] = { raw, id: doc.lines[i].id }
  return build(doc, lines)
}

export function editRule(doc: Doc, line: number, patch: RulePatch): Doc {
  return replaceLine(doc, line, rewriteRule(doc.lines[line].raw, patch))
}

export function retargetLines(doc: Doc, lines: readonly number[], target: string): Doc {
  const out: Raw[] = doc.lines.slice()
  let changed = false
  for (const i of lines) {
    const next = retargetRaw(out[i].raw, target)
    if (next !== out[i].raw) { out[i] = { raw: next, id: out[i].id }; changed = true }
  }
  return changed ? build(doc, out) : doc
}

export function renameTarget(doc: Doc, from: string, to: string): { doc: Doc; changed: number } {
  const hits = doc.lines.flatMap((l, i) => (l.kind === 'rule' && l.rule!.target === from ? [i] : []))
  return { doc: retargetLines(doc, hits, to), changed: hits.length }
}

export function insertRules(doc: Doc, at: number, rules: readonly NewRule[], target: string): Doc {
  if (rules.length === 0) return doc
  const style = styleNear(doc, at)
  return splice(doc, at, 0, rules.map(r => ({ raw: formatRule(r, target, style) })))
}

/**
 * When the document has no final newline, its last line is the one with no terminator. A line that moves into that place
 * must not keep a `\r`, and the line that leaves it needs one if the document is CRLF, or the two lines would swap their
 * endings along with their text. Nothing else about a line is touched.
 */
function settleTail(doc: Doc, lines: Raw[]): Raw[] {
  if (doc.trailingNewline || doc.lines.length === 0 || lines.length === 0) return lines
  const crlf = doc.lines.slice(0, -1).some(l => l.raw.endsWith('\r'))
  if (!crlf) return lines
  const oldLast = doc.lines[doc.lines.length - 1].id
  return lines.map((l, i) => {
    if (i === lines.length - 1) return l.raw.endsWith('\r') ? { raw: l.raw.slice(0, -1), id: l.id } : l
    return l.id === oldLast && !l.raw.endsWith('\r') ? { raw: l.raw + '\r', id: l.id } : l
  })
}

/** Moves line `from` so that it sits at index `to` of the result, text unchanged (a flat list has no groups to move between). */
export function moveLine(doc: Doc, from: number, to: number): Doc {
  if (from === to || from < 0 || from >= doc.lines.length || to < 0 || to >= doc.lines.length) return doc
  const lines: Raw[] = doc.lines.slice()
  const [moved] = lines.splice(from, 1)
  lines.splice(to, 0, moved)
  return build(doc, settleTail(doc, lines))
}

/**
 * Adds a rule as the last line, for a flat list (the personal rules). Unlike `insertRules` (the admin editor's, whose tests pin
 * that an edit leaves the old last line's bytes alone) it settles the line endings at the tail, so a CRLF list with no final
 * newline does not end up with one line ending of each kind.
 */
export function appendRule(doc: Doc, rule: NewRule, target: string): Doc {
  const lines: Raw[] = [...doc.lines, { raw: formatRule(rule, target, styleNear(doc, doc.lines.length)) }]
  return build(doc, settleTail(doc, lines), doc.lines.length === 0 ? true : doc.trailingNewline)
}

/** Removes line `i`, settling the tail the same way (deleting the unterminated last line must not leave a `\r` on the new one). */
export function removeLine(doc: Doc, i: number): Doc {
  if (i < 0 || i >= doc.lines.length) return doc
  return build(doc, settleTail(doc, doc.lines.filter((_, k) => k !== i)))
}

/** Writes line `i` again right after itself; the copy is a line of its own (a new id). */
export function duplicateLine(doc: Doc, i: number): Doc {
  if (i < 0 || i >= doc.lines.length) return doc
  const lines: Raw[] = doc.lines.slice()
  lines.splice(i + 1, 0, { raw: doc.lines[i].raw })
  return build(doc, settleTail(doc, lines))
}

export function deleteLines(doc: Doc, lines: readonly number[]): Doc {
  if (lines.length === 0) return doc
  const drop = new Set(lines)
  return build(doc, doc.lines.filter((_, i) => !drop.has(i)))
}

/** Removes `lines` and inserts the given lines at `at` (an index in the document BEFORE the removal). */
function relocate(doc: Doc, lines: readonly number[], at: number, make: (moved: Line[]) => Line[]): Doc {
  const sorted = [...new Set(lines)].sort((a, b) => a - b)
  const moved = sorted.map(i => doc.lines[i])
  const drop = new Set(sorted)
  const before = sorted.filter(i => i < at).length
  const rest = doc.lines.filter((_, i) => !drop.has(i))
  const lines2 = rest.slice()
  lines2.splice(at - before, 0, ...make(moved))
  return build(doc, lines2)
}

const span = (from: number, to: number) => Array.from({ length: to - from }, (_, i) => from + i)

/** Where a block inserted "before group k" lands: before that group (its note first), or after the last one. */
function slot(doc: Doc, blocks: readonly Block[], before: number): number {
  if (before < blocks.length) {
    // Before the first official group is the end of the own-rules block: above the line that closes it, so the
    // official rules below stay as published.
    const at = blocks[before].start
    return at > 0 && isOwnRulesClose(doc.lines[at - 1].raw) ? at - 1 : at
  }
  return blocks.length > 0 ? blocks[blocks.length - 1].end : doc.lines.length
}

/** Moves group `from` (note and rules, texts unchanged) to just before group `before`; `before === blocks.length` is the end. */
export function moveBlock(doc: Doc, blocks: readonly Block[], from: number, before: number): Doc {
  if (before === from || before === from + 1) return doc
  const b = blocks[from]
  return relocate(doc, span(b.start, b.end), slot(doc, blocks, before), m => m)
}

/** Moves rule lines into group `to`, after its last rule, and points them at its target. */
export function moveLinesToBlock(doc: Doc, blocks: readonly Block[], lines: readonly number[], to: number): Doc {
  const dest = blocks[to]
  const moved = relocate(doc, lines, dest.end, m => m)
  // Re-aim the moved lines at the target: they now sit just before where `dest` ends, shifted by those removed above it.
  const above = lines.filter(i => i < dest.end).length
  const first = dest.end - above
  return retargetLines(moved, span(first, first + lines.length), dest.target)
}

/** Moves rule lines into a group of their own with `target`, placed before group `before` (`blocks.length` = the end). */
export function moveLinesToNewBlock(doc: Doc, blocks: readonly Block[], lines: readonly number[], target: string, before: number): Doc {
  const at = slot(doc, blocks, before)
  const moved = relocate(doc, lines, at, m => m)
  const above = lines.filter(i => i < at).length
  const first = at - above
  return retargetLines(moved, span(first, first + lines.length), target)
}

/** Writes `text` as comment lines, one per line, in the style of the document. */
function noteLines(text: string, style: RuleStyle): Raw[] {
  if (text.trim() === '') return []
  return text.replace(/\r\n?/g, '\n').split('\n').map(l => ({ raw: `${style.indent}# ${l}`.trimEnd() + style.cr }))
}

export function setNote(doc: Doc, block: Block, text: string): Doc {
  const current = doc.lines.slice(block.start, block.ruleStart).map(l => l.raw.replace(/\r$/, '').trimStart().replace(/^#\s?/, '')).join('\n')
  if (current === text) return doc
  return splice(doc, block.start, block.ruleStart - block.start, noteLines(text, styleNear(doc, block.ruleStart)))
}

export function deleteBlock(doc: Doc, block: Block): Doc {
  return splice(doc, block.start, block.end - block.start, [])
}

/** A new group with `rules` and an optional note, placed before group `before` (`blocks.length` = the end). */
export function newBlock(doc: Doc, blocks: readonly Block[], before: number, target: string, rules: readonly NewRule[], note = ''): Doc {
  const at = slot(doc, blocks, before)
  const style = styleNear(doc, at)
  const lines = [...noteLines(note, style), ...rules.map(r => ({ raw: formatRule(r, target, style) }))]
  return splice(doc, at, 0, lines)
}

/** What merging group `i` with the next would remove: only comments and blank lines may lie between them. */
export function mergePreview(doc: Doc, blocks: readonly Block[], i: number): { ok: boolean; lines: string[] } {
  const a = blocks[i]
  const b = blocks[i + 1]
  if (!a || !b || a.kind !== 'rules' || b.kind !== 'rules' || a.target !== b.target) return { ok: false, lines: [] }
  const between = doc.lines.slice(a.end, b.ruleStart)
  // The lines around the own-rules block are never merged away: own and official groups stay apart.
  if (between.some(l => (l.kind !== 'comment' && l.kind !== 'blank') || isOwnRulesMarker(l.raw))) return { ok: false, lines: [] }
  return { ok: true, lines: between.map(l => l.raw.replace(/\r$/, '')).filter(l => l.trim() !== '') }
}

export function mergeBlocks(doc: Doc, blocks: readonly Block[], i: number): Doc {
  if (!mergePreview(doc, blocks, i).ok) return doc
  return splice(doc, blocks[i].end, blocks[i + 1].ruleStart - blocks[i].end, [])
}

/**
 * Replaces the lines [start, end) with `text`, read again (the "edit as text" of a few lines). List items in it are
 * brought to the list's indent (a snippet copied from a Clash config is indented two spaces), and take the document's
 * line ending. Whole-document edits in the text view are not normalised here: CodeMirror hands over its own text, and a
 * line it leaves at another indent is flagged and blocks the save instead.
 */
export function replaceRange(doc: Doc, start: number, end: number, text: string): Doc {
  const raws = text === '' ? [] : text.replace(/\r$/, '').split('\n').map(l => l.replace(/\r$/, ''))
  const rest = { lines: [...doc.lines.slice(0, start), ...doc.lines.slice(end)] }
  const indent = listIndent(rest) ?? listIndent({ lines: raws.map(raw => ({ raw })) as Line[] }) ?? ''
  const style = styleNear(doc, end)
  const fresh = raws.map(raw => {
    const m = /^( *)(-(?: .*)?)$/.exec(raw)
    return { raw: (m && m[1] !== indent ? indent + m[2] : raw) + style.cr }
  })
  return splice(doc, start, end - start, fresh)
}
