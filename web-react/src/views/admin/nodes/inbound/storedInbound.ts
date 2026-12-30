import type { CoreSupport } from './coreSupport'
import { parseJSONSafe } from './inboundModel'

type Obj = Record<string, unknown>
const isObj = (v: unknown): v is Obj => !!v && typeof v === 'object' && !Array.isArray(v)
const lower = (v: unknown) => (typeof v === 'string' ? v.trim().toLowerCase() : '')

const NETWORK_NAMES: Record<string, string> = { raw: 'tcp', splithttp: 'xhttp', websocket: 'ws', h2: 'http' }

/** sing-box refuses an inbound whose document asks for sniffing, even a switched-off one that lists protocols. */
export const asksToSniff = (s: Obj) => s.enabled === true || s.metadataOnly === true || s.routeOnly === true || (Array.isArray(s.destOverride) && s.destOverride.length > 0)

interface Documents { protocol: string; stream_settings: string; sniffing: string; allocate?: string }

/**
 * A Passwall Node inbound in the spelling the form reads. The core takes several names for some fields, and an edit
 * under one name beside a stored other name would not be what runs.
 *
 * `corrected` says that something was left out or moved which the core refuses and the form has no field for: the
 * inbound cannot run until it is saved. A document that needed nothing is returned as the same text.
 */
export function readableStored<T extends Documents>(ib: T, core: NonNullable<CoreSupport['core']>): { inbound: T; corrected: boolean } {
  const xray = core === 'Xray'
  const stream = parseJSONSafe(ib.stream_settings)
  let changed = false
  let corrected = false
  const set = (target: Obj, key: string, value: unknown, refused = false) => {
    if (value === undefined) delete target[key]
    else target[key] = value
    changed = true
    corrected ||= refused
  }

  for (const key of ['network', 'security']) if (typeof stream[key] === 'string' && stream[key] !== lower(stream[key])) set(stream, key, lower(stream[key]))
  const network = lower(stream.network)
  // Xray reads rawSettings whenever they are there; sing-box only for the network of that name.
  if (isObj(stream.rawSettings) && (xray || network === 'raw')) {
    set(stream, 'tcpSettings', stream.rawSettings)
    set(stream, 'rawSettings', undefined)
  }
  if (xray && isObj(stream.splithttpSettings)) {
    if (!isObj(stream.xhttpSettings)) set(stream, 'xhttpSettings', stream.splithttpSettings)
    set(stream, 'splithttpSettings', undefined)
  }
  if (NETWORK_NAMES[network] && (network !== 'h2' || !xray)) set(stream, 'network', NETWORK_NAMES[network], !xray && network === 'websocket')
  // The form locks Trojan to TLS unless it says there is none.
  if (ib.protocol === 'trojan' && stream.security === '') set(stream, 'security', 'none')

  const list = (target: unknown, key: string) => { if (isObj(target) && typeof target[key] === 'string') set(target, key, target[key].split(',').map(s => s.trim()).filter(Boolean)) }
  list(stream.tlsSettings, 'alpn')
  list(stream.realitySettings, 'serverNames')
  const reality = stream.realitySettings
  if (isObj(reality)) for (const key of ['target', 'dest']) if (typeof reality[key] === 'number') set(reality, key, String(reality[key]))
  const sockopt = stream.sockopt
  if (isObj(sockopt) && typeof sockopt.tproxy === 'string' && sockopt.tproxy !== lower(sockopt.tproxy)) set(sockopt, 'tproxy', lower(sockopt.tproxy), !xray && lower(sockopt.tproxy) === 'off')

  const tls = stream.tlsSettings
  if (isObj(tls) && Array.isArray(tls.certificates)) {
    const blank = (c: unknown) => isObj(c) && ['certificateFile', 'keyFile', 'certificate', 'key'].every(k => !c[k] || (Array.isArray(c[k]) && !c[k].some(Boolean)))
    if (tls.certificates.some(blank)) set(tls, 'certificates', tls.certificates.filter(c => !blank(c)), lower(stream.security) === 'tls')
  }

  if (xray) {
    // The host belongs in `host`: Xray fails to load these settings with one among the headers. An XHTTP `extra` stands in for the headers beside it.
    for (const key of ['httpupgradeSettings', 'xhttpSettings']) {
      const settings = stream[key]
      if (!isObj(settings)) continue
      const holder = key === 'xhttpSettings' && isObj(settings.extra) ? settings.extra : settings
      const headers = isObj(holder.headers) ? holder.headers : {}
      const name = Object.keys(headers).find(h => h.toLowerCase() === 'host')
      if (!name) continue
      if (!settings.host) set(settings, 'host', headers[name])
      set(headers, name, undefined, true)
    }
  } else {
    if (isObj(reality) && lower(stream.security) === 'reality' && reality.xver) set(reality, 'xver', 0, true)
    if (ib.protocol === 'shadowsocks') {
      if (!['', 'tcp'].includes(lower(stream.network))) set(stream, 'network', 'tcp', true)
      if (!['', 'none'].includes(lower(stream.security))) set(stream, 'security', 'none', true)
    }
  }

  const sniffing = parseJSONSafe(ib.sniffing)
  const sniffers = sniffing.destOverride
  list(sniffing, 'destOverride')
  const dropSniffing = !xray && asksToSniff(sniffing)
  const dropAllocate = !xray && Object.keys(parseJSONSafe(ib.allocate)).length > 0
  return {
    inbound: {
      ...ib,
      stream_settings: changed && Object.keys(stream).length > 0 ? JSON.stringify(stream) : ib.stream_settings,
      sniffing: dropSniffing ? '{}' : sniffers !== sniffing.destOverride ? JSON.stringify(sniffing) : ib.sniffing,
      allocate: xray ? ib.allocate : '',
    },
    corrected: corrected || dropSniffing || dropAllocate,
  }
}
