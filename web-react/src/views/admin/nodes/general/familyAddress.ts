import type { Server } from '@/api/servers'
import { serverAddresses } from '../../servers/addresses'

/** The two IP families a node can carry a literal address for (ADR 0045). */
export type AddressFamily = 'v4' | 'v6'

export interface FamilyAddresses {
  address_v4: string
  address_v6: string
}

const V4 = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/

function isV6Literal(s: string): boolean {
  // Letters, digits, colons and the dotted tail of a mapped form; no brackets, no zone.
  if (!s.includes(':') || !/^[0-9a-fA-F:.]+$/.test(s)) return false
  try { return new URL(`http://[${s}]/`).hostname !== '' } catch { return false }
}

/**
 * The loose, client-side half of the check: blank is fine (unset), otherwise an IP literal of the stated family.
 * Whether the address is public is the server's call, and its message is shown on the field when it refuses.
 * Returns a key of the admin namespace, or '' when fine.
 */
export function familyAddressProblem(value: string, family: AddressFamily): string {
  const v = value.trim()
  if (v === '') return ''
  const ok = family === 'v4'
    ? (() => { const m = V4.exec(v); return m !== null && m.slice(1).every(p => Number(p) <= 255) })()
    : isV6Literal(v)
  return ok ? '' : `nodes.validate.address_${family}`
}

/**
 * The addresses a Passwall Node server reported for its own interfaces, of one family: what the node editor offers to
 * fill the field with. Empty for any other kind of server and for a node that reported none: nothing is guessed.
 */
export function familyCandidates(s: Pick<Server, 'panel_type' | 'address' | 'interface_addresses'> | undefined, family: AddressFamily): string[] {
  if (!s || s.panel_type !== 'psp') return []
  const a = serverAddresses(s)
  return a.reported ? (family === 'v4' ? a.v4 : a.v6) : []
}

/**
 * What a metadata save says about the two addresses: only a field that changed, because an omitted one is kept by
 * the server (an unrelated save can never clear it) and "" clears it.
 */
export function familyAddressPatch(draft: FamilyAddresses, base: FamilyAddresses): Partial<FamilyAddresses> {
  const out: Partial<FamilyAddresses> = {}
  if (draft.address_v4.trim() !== base.address_v4.trim()) out.address_v4 = draft.address_v4.trim()
  if (draft.address_v6.trim() !== base.address_v6.trim()) out.address_v6 = draft.address_v6.trim()
  return out
}
