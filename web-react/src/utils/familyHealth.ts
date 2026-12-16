import type { Tone } from '@/components/common/tones'

/**
 * Per-address-family health (ADR 0045 section 5) is display-only: it never affects the node's own verdict.
 * The states come from two vocabularies, the admin's raw probe state and the portal's coarse bucket, so the
 * helpers accept both. `not_probed` means the probe did not run (the panel host has no IPv6 egress): a fact
 * about the observer, so it is neutral and is never drawn as a failure.
 */
export const FAMILY_ORDER = ['v4', 'v6'] as const

export type FamilyStateKey = 'ok' | 'unreachable' | 'inconclusive' | 'not_probed' | 'unknown'

export function familyStateKey(state: string): FamilyStateKey {
  switch (state) {
    case 'ok': return 'ok'
    case 'unreachable': case 'down': case 'panel_unreachable': case 'inbound_missing': return 'unreachable'
    case 'inconclusive': return 'inconclusive'
    case 'not_probed': return 'not_probed'
    default: return 'unknown'
  }
}

const TONE: Record<FamilyStateKey, Tone> = { ok: 'success', unreachable: 'danger', inconclusive: 'warning', not_probed: 'neutral', unknown: 'neutral' }

export const familyTone = (state: string): Tone => TONE[familyStateKey(state)]

/** "IPv4" / "IPv6" are protocol names, the same in every language. */
export const familyLabel = (family: string): string => (family === 'v6' ? 'IPv6' : 'IPv4')

export function sortFamilies<T extends { family: string }>(items: readonly T[]): T[] {
  const rank = (f: string) => { const i = (FAMILY_ORDER as readonly string[]).indexOf(f); return i < 0 ? FAMILY_ORDER.length : i }
  return [...items].sort((a, b) => rank(a.family) - rank(b.family))
}
