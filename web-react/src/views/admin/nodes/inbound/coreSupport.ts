import type { PanelType, Server } from '@/api/servers'
import { type CreateProtocol, type InboundFormState, PROTOCOL_OPTIONS, SS2022_METHODS, SUI_ONLY_PROTOCOLS, type SS2022Method, VLESS_FLOWS, VLESS_NETWORKS, type VlessNetwork, splitList, usesVlessStream } from './inboundModel'

export type SockoptField = 'mark' | 'tproxy' | 'keepAliveInterval' | 'keepAliveIdle' | 'userTimeout' | 'proxyProtocol' | 'fastOpen'

/**
 * What the software behind a server takes from an inbound. The form, the documents it writes and what it refuses
 * to save all go by this rather than by the panel's name: a Passwall Node server runs Xray or sing-box, and the
 * two take different options.
 */
export interface CoreSupport {
  panelType: PanelType
  /** The core of a Passwall Node server, whose name goes into messages; absent for a panel that has its own rules. */
  core?: 'Xray' | 'sing-box'
  protocols: readonly CreateProtocol[]
  networks: readonly VlessNetwork[]
  flows: readonly string[]
  ssMethods: readonly SS2022Method[]
  /** The inbound's enabled state is part of the form. */
  enableSwitch: boolean
  tcpHeader: boolean
  /** acceptProxyProtocol of the TCP, WebSocket and HTTPUpgrade transports. */
  proxyProtocol: boolean
  /** gRPC authority and multiMode. */
  grpcExtras: boolean
  cipherSuites: boolean
  rejectUnknownSni: boolean
  allowInsecure: boolean
  /** REALITY minClientVer and maxClientVer. */
  realityVersions: boolean
  spiderX: boolean
  ivCheck: boolean
  sniffing: boolean
  /** Whether a new inbound starts with sniffing on. */
  sniffingDefault: boolean
  sockopt: ReadonlySet<SockoptField>
  /** Shadowsocks inbounds carry the socket options too. */
  ssSockopt: boolean
  /** HTTPUpgrade repeats the host as a Host header. */
  hostHeader: boolean
}

const all = <T,>(options: readonly { value: T }[]) => options.map(o => o.value)
const networksWithout = (gone: VlessNetwork) => all(VLESS_NETWORKS).filter(n => n !== gone)
const ALL_SOCKOPT: ReadonlySet<SockoptField> = new Set(['mark', 'tproxy', 'keepAliveInterval', 'keepAliveIdle', 'userTimeout', 'proxyProtocol', 'fastOpen'])

const XUI: CoreSupport = {
  panelType: '3xui',
  protocols: all(PROTOCOL_OPTIONS).filter(p => !SUI_ONLY_PROTOCOLS.has(p)), networks: networksWithout('http'), flows: VLESS_FLOWS, ssMethods: all(SS2022_METHODS),
  enableSwitch: true, tcpHeader: true, proxyProtocol: true, grpcExtras: true, cipherSuites: true, rejectUnknownSni: true, allowInsecure: true,
  realityVersions: true, spiderX: true, ivCheck: true, sniffing: true, sniffingDefault: true, sockopt: ALL_SOCKOPT, ssSockopt: false, hostHeader: true,
}

const SUI: CoreSupport = {
  panelType: 'sui',
  protocols: all(PROTOCOL_OPTIONS), networks: networksWithout('xhttp'), flows: VLESS_FLOWS, ssMethods: all(SS2022_METHODS),
  enableSwitch: false, tcpHeader: false, proxyProtocol: false, grpcExtras: false, cipherSuites: false, rejectUnknownSni: false, allowInsecure: true,
  realityVersions: false, spiderX: false, ivCheck: false, sniffing: false, sniffingDefault: true, sockopt: new Set(), ssSockopt: false, hostHeader: true,
}

// What both compilers of Passwall Node have in common. An inbound there always has per-user credentials, which neither
// core supports for ChaCha20, and the panel provisions no other flow than Vision. Whether the inbound runs has its own
// endpoint. Sniffing starts off: the node turns it on itself where a destination rule needs it.
const NODE = {
  panelType: 'psp',
  protocols: ['vless', 'vmess', 'trojan', 'ss2022'], flows: ['', 'xtls-rprx-vision'], ssMethods: ['2022-blake3-aes-128-gcm', '2022-blake3-aes-256-gcm'],
  enableSwitch: false, spiderX: true, ivCheck: false, sniffingDefault: false, ssSockopt: true,
} as const

const NODE_XRAY: CoreSupport = {
  ...NODE, core: 'Xray', networks: networksWithout('http'),
  // Xray 26 fails to load a TLS inbound with allowInsecure, and an HTTPUpgrade one with a Host among its headers.
  allowInsecure: false, hostHeader: false,
  tcpHeader: true, proxyProtocol: true, grpcExtras: true, cipherSuites: true, rejectUnknownSni: true, realityVersions: true, sniffing: true, sockopt: ALL_SOCKOPT,
}

const NODE_SING_BOX: CoreSupport = {
  ...NODE, core: 'sing-box', networks: networksWithout('xhttp'),
  // The node ignores allowInsecure here; the subscriptions read it.
  allowInsecure: true, hostHeader: true,
  tcpHeader: false, proxyProtocol: false, grpcExtras: false, cipherSuites: false, rejectUnknownSni: false, realityVersions: false, sniffing: false,
  sockopt: new Set(['mark', 'keepAliveInterval', 'keepAliveIdle', 'fastOpen']),
}

/** What a server takes; one not known yet is the original, a 3X-UI one. The answers are constants, safe as a hook dependency. */
export function supportOf(server?: Partial<Pick<Server, 'panel_type' | 'core_engine' | 'desired_core_engine'>>): CoreSupport {
  if (server?.panel_type === 'sui') return SUI
  if (server?.panel_type !== 'psp') return XUI
  // The configuration is compiled for the core the panel is delivering, which may not be the one still running.
  return (server.desired_core_engine || server.core_engine) === 'sing-box' ? NODE_SING_BOX : NODE_XRAY
}

/**
 * Whether to show an option: the core takes it, or, on a Passwall Node server, it is set although the core refuses
 * it. Hiding that one would leave an inbound that cannot run and nothing in the form to put it right with.
 */
export const shows = (support: CoreSupport, taken: boolean, set: boolean) => taken || (!!support.core && set)

/** The choices the core takes, and the stored one when it is not among them. */
export function offered<T extends string>(options: readonly { value: T; label: string }[], taken: readonly T[], current: T): { value: T; label: string }[] {
  const out = options.filter(o => taken.includes(o.value) || o.value === current)
  return out.some(o => o.value === current) ? out : [...out, { value: current, label: current }]
}

export const versionGated = (f: InboundFormState) => f.reality_max_client !== '' || !['', '1.0.0'].includes(f.reality_min_client)

// Other names a core has for a network it takes, and the ones Xray runs although the form has no fields for them.
const OTHER_NETWORKS = { Xray: ['', 'raw', 'splithttp', 'websocket', 'kcp', 'mkcp', 'hysteria'], 'sing-box': ['', 'raw', 'h2'] }

export const takesNetwork = ({ core, networks }: CoreSupport, network: string) => (networks as readonly string[]).includes(network) || (!!core && OTHER_NETWORKS[core].includes(network))

// What Xray takes in destOverride; it fails to load on anything else, even with sniffing off.
const SNIFFERS = ['http', 'tls', 'https', 'ssl', 'quic', 'fakedns', 'fakedns+others']
const REALITY_NETWORKS = ['', 'tcp', 'raw', 'xhttp', 'splithttp', 'grpc']

export const VISION = 'xtls-rprx-vision'

/**
 * Whether the transport gives Vision the TLS connection it needs. Only a Passwall Node server is judged; a panel
 * with its own rules is left to them. VLESS Encryption carries it over any transport on Xray, and sing-box passes
 * HTTPUpgrade's connection on as it is.
 */
export function carriesVision({ core }: CoreSupport, f: Pick<InboundFormState, 'vless_network' | 'vless_encryption'>): boolean {
  const network: string = f.vless_network
  if (!core || ['', 'tcp', 'raw'].includes(network)) return true
  return core === 'Xray' ? !['', 'none'].includes(f.vless_encryption) : network === 'httpupgrade'
}

/**
 * Why a Passwall Node server could not run this inbound, as a code of `common:errors.codes`, or null. The server refuses
 * the same things with the same codes; one inbound its core refuses would stop every inbound on it from updating.
 */
export function coreProblem(f: InboundFormState, support: CoreSupport): { code: string; params: Record<string, string> } | null {
  const { core } = support
  if (!core) return null
  const option = (name: string) => ({ code: 'inbound_option_unsupported', params: { option: name, core } })
  if (!support.protocols.includes(f.protocol)) return { code: 'inbound_protocol_unsupported', params: { protocol: f.protocol, core } }
  if (f.protocol === 'ss2022' && !support.ssMethods.includes(f.ss_method)) return { code: 'inbound_ss_method_unsupported', params: { method: f.ss_method } }
  if (usesVlessStream(f.protocol)) {
    const network = f.vless_network
    if (!takesNetwork(support, network)) return { code: 'inbound_network_unsupported', params: { network, core } }
    const tls = f.vless_security === 'tls'
    const reality = f.protocol === 'vless' && f.vless_security === 'reality'
    // sing-box runs REALITY for VLESS only.
    const known = ['', 'none', 'tls'].includes(f.vless_security) || (f.vless_security === 'reality' && (core === 'Xray' || reality))
    if (!known) return option(`security ${f.vless_security}`)
    if (core === 'Xray' && reality && !REALITY_NETWORKS.includes(network)) return { code: 'inbound_reality_network', params: { network } }
    if (tls && !support.allowInsecure && f.tls_allow_insecure) return { code: 'inbound_allow_insecure', params: {} }
    const keyAlone = (f.tls_cert_mode === 'file' && !f.tls_cert_file && !f.tls_cert_pem && !!f.tls_key_file) || (f.tls_cert_mode === 'inline' && !f.tls_cert_pem && !!f.tls_key_pem)
    const uncertified = core === 'Xray' ? tls && keyAlone : (tls && !hasCertificate(f)) || (f.protocol === 'trojan' && f.vless_security === 'none')
    if (uncertified) return { code: 'inbound_certificate_required', params: { core } }
    if (tls && !support.rejectUnknownSni && f.tls_reject_unknown_sni) return option('rejectUnknownSni')
    if (reality && !support.realityVersions && versionGated(f)) return option(f.reality_max_client ? 'maxClientVer' : 'minClientVer')
    const proxied = { tcp: f.tcp_accept_proxy_protocol, ws: f.ws_accept_proxy_protocol, httpupgrade: f.httpupgrade_accept_proxy_protocol }[network as string]
    if (!support.proxyProtocol && proxied) return option('acceptProxyProtocol')
    if (network === 'tcp' && !support.tcpHeader && !['', 'none'].includes(f.tcp_header_type)) return option('tcpSettings.header')
    if (network === 'grpc' && !support.grpcExtras && f.grpc_authority) return option('authority')
    if (network === 'grpc' && !support.grpcExtras && f.grpc_multi_mode) return option('multiMode')
  }
  const sniffer = support.sniffing && splitList(f.sniffing_dest_override_text).find(s => !SNIFFERS.includes(s.toLowerCase()))
  if (sniffer) return option(`sniffing.destOverride ${sniffer}`)
  if (f.sockopt_enabled) {
    if (!support.sockopt.has('proxyProtocol') && f.sockopt_accept_proxy_protocol) return option('sockopt.acceptProxyProtocol')
    if (!support.sockopt.has('userTimeout') && f.sockopt_tcp_user_timeout > 0) return option('sockopt.tcpUserTimeout')
    if (!support.sockopt.has('tproxy') && !['', 'off'].includes(f.sockopt_tproxy)) return option('sockopt.tproxy')
  }
  // Last, as on the server: everything above stops the core from loading the inbound at all.
  if (f.protocol === 'vless' && f.vless_flow === VISION && !carriesVision(support, f)) {
    return { code: 'inbound_flow_network', params: { network: f.vless_network, core } }
  }
  return null
}

/** A whole certificate and key, or a managed certificate that is chosen. */
export function hasCertificate(f: InboundFormState): boolean {
  return (f.tls_cert_mode === 'file' && !!f.tls_cert_file && !!f.tls_key_file) ||
    (f.tls_cert_mode === 'inline' && !!f.tls_cert_pem && !!f.tls_key_pem) ||
    (f.tls_cert_mode === 'psp_managed' && f.cert_id > 0)
}

/** A form moved to a server that takes `to`: what it cannot take goes back to its default, so nothing is carried over unseen. */
export function adaptForm(prev: InboundFormState, from: CoreSupport, to: CoreSupport): InboundFormState {
  const out = { ...prev }
  if (!to.networks.includes(out.vless_network)) out.vless_network = 'tcp'
  if (!to.flows.includes(out.vless_flow)) out.vless_flow = ''
  if (!to.ssMethods.includes(out.ss_method)) out.ss_method = '2022-blake3-aes-256-gcm'
  if (!to.enableSwitch) out.enable = true
  if (!to.tcpHeader) out.tcp_header_type = 'none'
  if (!to.proxyProtocol) {
    out.tcp_accept_proxy_protocol = false
    out.ws_accept_proxy_protocol = false
    out.httpupgrade_accept_proxy_protocol = false
  }
  if (!to.grpcExtras) { out.grpc_authority = ''; out.grpc_multi_mode = false }
  if (!to.rejectUnknownSni) out.tls_reject_unknown_sni = false
  // A panel that never reads cipherSuites would leave a value sitting there, advertising a restriction it does not apply.
  if (!to.cipherSuites) out.tls_cipher_suites = ''
  if (!to.allowInsecure) out.tls_allow_insecure = false
  if (!to.ivCheck) out.ss_iv_check = false
  if (to.core && !to.realityVersions && versionGated(out)) { out.reality_min_client = '1.0.0'; out.reality_max_client = '' }
  if (to.sockopt.size === 0) out.sockopt_enabled = false
  if (!to.sockopt.has('tproxy')) out.sockopt_tproxy = ''
  if (to.core && !to.sockopt.has('userTimeout')) out.sockopt_tcp_user_timeout = 0
  if (to.core && !to.sockopt.has('proxyProtocol')) out.sockopt_accept_proxy_protocol = false
  // A choice made is kept; the default follows the server.
  if (out.sniffing_enabled === from.sniffingDefault) out.sniffing_enabled = to.sniffingDefault
  return out
}
