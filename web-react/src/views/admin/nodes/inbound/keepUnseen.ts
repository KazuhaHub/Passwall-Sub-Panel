type Obj = Record<string, unknown>
const isObj = (v: unknown): v is Obj => !!v && typeof v === 'object' && !Array.isArray(v)
const same = (a: unknown, b: unknown): boolean => {
  if (Array.isArray(a) && Array.isArray(b)) return a.length === b.length && a.every((v, i) => same(v, b[i]))
  if (isObj(a) && isObj(b)) return Object.keys(a).length === Object.keys(b).length && Object.keys(a).every(k => k in b && same(a[k], b[k]))
  return a === b
}

/** The core reads field names in any case, so a stored one may be there under another spelling. */
const spellings = (o: Obj, key: string) => Object.keys(o).filter(k => k.toLowerCase() === key.toLowerCase())
const hasOtherSpelling = (o: Obj, key: string) => spellings(o, key).length > 0

/**
 * Carries an edit over to a stored document that holds more than the form shows. `before` is what the form writes for
 * the document as it was read, `after` what it writes now: only what differs between the two is changed in `stored`.
 *
 * In an object that did change, a field the form writes and the stored one lacks is added, because the form showed
 * its default next to what was edited. `fill` says whether that goes for the outermost object too.
 */
export function keepUnseen(stored: Obj, before: Obj, after: Obj, fill = true): Obj {
  if (same(before, after)) return stored
  const out: Obj = { ...stored }
  for (const key of Object.keys(before)) if (!(key in after)) delete out[key]
  for (const [key, value] of Object.entries(after)) {
    if (!(key in before)) out[key] = value
    else if (key in stored) out[key] = mergeValue(stored[key], before[key], value)
    else if (hasOtherSpelling(stored, key)) { if (!same(before[key], value)) { for (const k of spellings(stored, key)) delete out[k]; out[key] = value } }
    else if (fill || !same(before[key], value)) out[key] = value
  }
  return out
}

function mergeValue(stored: unknown, before: unknown, after: unknown): unknown {
  if (same(before, after)) return stored
  if (isObj(stored) && isObj(before) && isObj(after)) return keepUnseen(stored, before, after)
  // The form edits the first entries of a list of objects (one certificate): the others stay.
  if (Array.isArray(stored) && Array.isArray(before) && Array.isArray(after) && before.length === after.length && stored.length >= after.length && after.every(isObj)) {
    return stored.map((v, i) => (i < after.length ? mergeValue(v, before[i], after[i]) : v))
  }
  return after
}
