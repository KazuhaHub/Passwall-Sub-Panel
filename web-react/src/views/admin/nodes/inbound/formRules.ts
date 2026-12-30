import type { PanelType, Server } from '@/api/servers'
import { type CoreSupport, VISION, adaptForm, carriesVision, supportOf } from './coreSupport'
import { ALPN_HY2, ALPN_TLS, type CreateProtocol, type InboundFormState, SUI_ONLY_PROTOCOLS, type VlessNetwork, type VlessSecurity, defaultAlpn, serverHost } from './inboundModel'
import { buildSniffing, buildStreamSettings, settingsBuilderFor } from './inboundSettings'

/** The panel type the form is for; a server not known yet is the original, a 3X-UI one. */
export const panelTypeOf = (server?: Server): PanelType => server?.panel_type ?? '3xui'

/** JSON mode is a 3X-UI escape hatch only: the other adapters take the structured canonical subset, and raw JSON would be lossy there. */
export function canUseJson(server?: Server): boolean {
  return panelTypeOf(server) === '3xui'
}

/** The Xray core version behind a server, which decides the REALITY fingerprint rule; undefined where there is no Xray to ask. */
export function xrayVersionOf(server?: Server): string | undefined {
  const type = panelTypeOf(server)
  if (type === '3xui') return server?.xray_version
  if (type === 'psp' && server?.core_engine === 'xray') return server.core_version ?? server.xray_version
  return undefined
}

/**
 * What turning JSON mode on does: the structured form's current values become the raw text, unless the
 * person already has some. Turning it off again does NOT parse the text back into the fields: the raw
 * JSON may hold transports or options the form does not model, and silently dropping them would surprise
 * the admin, so leaving is lossy on purpose and the caller confirms it.
 */
export function snapshotRaw(prev: InboundFormState): InboundFormState {
  return {
    ...prev,
    raw_settings: prev.raw_settings || JSON.stringify(settingsBuilderFor(prev.protocol)(prev), null, 2),
    raw_stream_settings: prev.raw_stream_settings || JSON.stringify(buildStreamSettings(prev), null, 2),
    raw_sniffing: prev.raw_sniffing || JSON.stringify(buildSniffing(prev), null, 2),
  }
}

/**
 * A protocol change. Security is normalised so the per-protocol sections render correctly: the default,
 * REALITY, is VLESS-only, and without this Trojan (must be TLS) or VMess (no REALITY) would keep
 * 'reality' and hide BOTH the TLS and the REALITY fields, leaving the inbound with no security at all.
 * The ALPN default is retargeted for the new protocol (Hysteria 2 and TUIC: h3; TCP TLS: h2,http/1.1),
 * but only while the field still holds a default, so an ALPN the admin typed is kept.
 */
export function applyProtocolChange(prev: InboundFormState, p: CreateProtocol): InboundFormState {
  let security: VlessSecurity = prev.vless_security
  if (p === 'trojan' || SUI_ONLY_PROTOCOLS.has(p)) security = 'tls'
  else if (p === 'vmess' && security === 'reality') security = 'tls'
  let alpn = prev.tls_alpn_text
  if (alpn === '' || alpn === ALPN_HY2 || alpn === ALPN_TLS) alpn = defaultAlpn(p)
  return { ...prev, protocol: p, vless_security: security, tls_alpn_text: alpn }
}

/**
 * Takes Vision off a transport that cannot carry it, and puts back a flow the form took off once the transport
 * carries it under the security it was on.
 */
export function settleFlow(f: InboundFormState, support: CoreSupport): InboundFormState {
  const carries = carriesVision(support, f)
  if (!carries && f.vless_flow === VISION) return { ...f, vless_flow: '', vless_flow_held: { flow: VISION, security: f.vless_security } }
  const held = f.vless_flow_held
  if (carries && !f.vless_flow && held?.security === f.vless_security) return { ...f, vless_flow: held.flow, vless_flow_held: undefined }
  return f
}

export function applyNetworkChange(prev: InboundFormState, next: VlessNetwork, support: CoreSupport): InboundFormState {
  return settleFlow({ ...prev, vless_network: next }, support)
}

/**
 * A security change moves the flow with it: a new REALITY inbound wants Vision, and leaving REALITY drops it. An
 * existing inbound is given no default, only back what this change took from it.
 */
export function applySecurityChange(prev: InboundFormState, next: VlessSecurity, support: CoreSupport): InboundFormState {
  let { vless_flow: flow, vless_flow_held: held } = prev
  if (next === 'reality' && !flow && !prev.stored) flow = VISION
  else if (next !== 'reality' && flow === VISION) {
    if (prev.stored) held = { flow, security: prev.vless_security }
    flow = ''
  }
  return settleFlow({ ...prev, vless_security: next, vless_flow: flow, ...(held ? { vless_flow_held: held } : {}) }, support)
}

/**
 * Picking another server on create. The name, region and address defaults follow it, but only while the
 * field is still untouched (empty, or equal to what the previous server gave): a manual edit wins. The
 * options the new server does not take are reset, so nothing is carried over that it would not apply.
 */
export function applyServerChange(prev: InboundFormState, servers: Server[], next: Server): InboundFormState {
  const previous = servers.find(s => s.id === prev.panel_id)
  const previousHost = serverHost(previous)
  const support = supportOf(next)
  const out: InboundFormState = { ...adaptForm(prev, supportOf(previous), support), panel_id: next.id }
  if (!support.protocols.includes(out.protocol)) {
    out.protocol = 'vless'
    out.vless_security = 'reality'
    out.tls_alpn_text = defaultAlpn('vless')
    if (support.core) out.vless_flow = VISION
  }
  if (!prev.display_name || prev.display_name === previous?.name) out.display_name = next.name
  if (!prev.region || prev.region === previous?.region) out.region = next.region ?? ''
  if (!prev.server_address || prev.server_address === previousHost) out.server_address = serverHost(next)
  return settleFlow(out, support)
}

/** The panel types that accept a server picked on create without leaving JSON mode. */
export const leavesJson = (next: Server) => next.panel_type !== '3xui'
