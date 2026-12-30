import type { Node } from '@/api/types'
import type { CoreSupport } from './coreSupport'
import { type InboundFormState, parseJSONSafe } from './inboundModel'
import { buildSniffing, buildStreamSettings, canonicalProtocolName, parseInboundForEdit, settingsBuilderFor } from './inboundSettings'
import { keepUnseen } from './keepUnseen'

type Obj = Record<string, unknown>
const objOf = (v: unknown): Obj => (v && typeof v === 'object' && !Array.isArray(v) ? v as Obj : {})

/** The three JSON documents of an inbound: the raw editors in JSON mode, else what the structured form builds. */
export function inboundDocuments(f: InboundFormState, support: CoreSupport, json: boolean) {
  return {
    settings: json ? (f.raw_settings || '{}') : JSON.stringify(settingsBuilderFor(f.protocol)(f)),
    stream_settings: json ? (f.raw_stream_settings || '{}') : JSON.stringify(buildStreamSettings(f, support)),
    // Where sniffing is not an option (S-UI, sing-box) the inbound carries an empty document.
    sniffing: json ? (f.raw_sniffing || '{}') : support.sniffing ? JSON.stringify(buildSniffing(f)) : '{}',
  }
}

/**
 * The documents of an existing Passwall Node inbound after an edit. The node runs them as they are, so what the form
 * does not show must survive a save: they are the stored ones with the edited fields changed, and the very same text
 * when nothing in them was edited.
 */
export function editedDocuments(node: Node, f: InboundFormState, support: CoreSupport) {
  const raw = { settings: f.raw_settings ?? '', stream_settings: f.raw_stream_settings ?? '', sniffing: f.raw_sniffing ?? '' }
  const read = parseInboundForEdit(node, { protocol: canonicalProtocolName(f.protocol), enable: true, ...raw }, support)
  const edit = (text: string, before: unknown, after: unknown, merge = keepUnseen) => {
    const stored = parseJSONSafe(text)
    const next = merge(stored, objOf(before), objOf(after))
    return next === stored ? text || '{}' : JSON.stringify(next)
  }
  return {
    settings: edit(raw.settings, settingsBuilderFor(read.protocol)(read), settingsBuilderFor(f.protocol)(f)),
    stream_settings: edit(raw.stream_settings, buildStreamSettings(read, support), buildStreamSettings(f, support), (stored, before, after) => editStream(stored, before, after, read, f)),
    sniffing: support.sniffing ? edit(raw.sniffing, buildSniffing(read), buildSniffing(f)) : raw.sniffing || '{}',
  }
}

function editStream(stored: Obj, before: Obj, after: Obj, read: InboundFormState, f: InboundFormState): Obj {
  const { sockopt: soBefore, ...streamBefore } = before
  const { sockopt: soAfter, ...streamAfter } = after
  let out = keepUnseen(stored, streamBefore, streamAfter, false)
  const set = (key: string, value: unknown) => { out = { ...out, [key]: value } }

  // The form writes no socket options both when the switch is off and when none of its own are set.
  if (read.sockopt_enabled && !f.sockopt_enabled) {
    out = { ...out }
    delete out.sockopt
  } else {
    const kept = objOf(stored.sockopt)
    const sockopt = keepUnseen(kept, objOf(soBefore), objOf(soAfter))
    if (sockopt !== kept) set('sockopt', sockopt)
  }

  // A managed certificate is not in the form's documents, only its deployed copy is in the stored one.
  if (read.tls_cert_mode === 'psp_managed' && f.tls_cert_mode !== 'psp_managed' && 'certificates' in objOf(out.tlsSettings)) {
    set('tlsSettings', { ...objOf(out.tlsSettings), certificates: objOf(after.tlsSettings).certificates })
  }

  // The older names of fields the form writes under their current ones.
  if (out.realitySettings !== stored.realitySettings) {
    const reality = { ...objOf(out.realitySettings) }
    for (const [now, old] of [['target', 'dest'], ['minClientVer', 'minClient'], ['maxClientVer', 'maxClient']]) if (now in reality) delete reality[old]
    if (out.realitySettings) set('realitySettings', reality)
  }
  return out
}
