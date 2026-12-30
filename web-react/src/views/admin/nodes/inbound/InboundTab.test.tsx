// @vitest-environment jsdom
import { useState } from 'react'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Node } from '@/api/types'
import { api, installReads, list, mountPage } from '../testHarness'
import { useNodeDetail } from '../lines/useNodeDetail'
import { InboundTab } from './InboundTab'

const toast = vi.hoisted(() => vi.fn())
vi.mock('@/components/feedback/toasts', () => ({ pushToast: toast, pushSnack: toast }))

const server = { id: 1, name: 'server', url: 'https://panel.example.test', panel_type: '3xui', capabilities: ['inbound.read', 'inbound.update', 'inbound.create', 'inbound.enable'], enabled: true }
const node = { id: 1, panel_id: 1, inbound_id: 1, panel_name: 'server', display_name: 'old-name', server_address: 'proxy.example.test', region: 'US', tags: [], sort_order: 30, enabled: true, protocol: 'vless', flow: '', relays: [], cert_source: 'manual', cert_id: 0 } as unknown as Node
const inbound = { id: 1, protocol: 'vless', remark: 'old-name', enable: true, port: 443, listen: '', settings: '{"decryption":"none"}', stream_settings: '{"network":"tcp","security":"tls","tlsSettings":{"serverName":"example.test"}}', sniffing: '{}', allocate: '' }
const plain = { ...inbound, stream_settings: '{"network":"tcp","security":"none"}' }
const reality = {
  ...inbound,
  stream_settings: JSON.stringify({ network: 'tcp', security: 'reality', realitySettings: { target: 'example.com:443', serverNames: ['example.com'], privateKey: 'private', shortIds: ['abcd'], settings: { publicKey: 'public', fingerprint: 'firefox', spiderX: '/' } } }),
}

// The page hands the tab the node it reads; the tab's own refetch after a save updates it.
function Live({ onDirtyChange }: { onDirtyChange: (d: boolean) => void }) {
  const q = useNodeDetail(1)
  return <InboundTab node={q.data?.node ?? node} onDirtyChange={onDirtyChange} />
}
function open(detail: unknown, over: { servers?: unknown[]; list?: unknown } = {}) {
  installReads({ '/admin/servers': list(over.servers ?? [server]), '/admin/nodes': list([node]), '/admin/nodes/1': detail, '/admin/certs': { certs: [] } })
  const onDirtyChange = vi.fn()
  mountPage(<Live onDirtyChange={onDirtyChange} />)
  return { onDirtyChange }
}
const form = () => screen.findByRole('button', { name: 'Save' }).catch(() => null)
const inboundPuts = () => api.put.mock.calls.filter(c => c[0] === '/admin/nodes/1/inbound')
const metadataPuts = () => api.put.mock.calls.filter(c => c[0] === '/admin/nodes/1/metadata')
const changePort = async (port: string) => { fireEvent.change(await screen.findByLabelText(/^Port/), { target: { value: port } }) }

beforeEach(() => { toast.mockReset(); api.put.mockResolvedValue({ data: {} }) })
void form

describe('Inbound tab: reading', () => {
  it('forces and locks the REALITY fingerprint for Xray 26.9.8 or newer, and opening is not an edit', async () => {
    const { onDirtyChange } = open({ node, inbound: reality, clients: [] }, { servers: [{ ...server, xray_version: '26.9.9' }] })
    const fingerprint = await screen.findByLabelText('Fingerprint')
    await waitFor(() => expect((fingerprint as HTMLSelectElement).disabled).toBe(true))
    expect((fingerprint as HTMLSelectElement).value).toBe('chrome')
    expect(screen.getByText(/fixed to Chrome/)).toBeTruthy()
    expect(onDirtyChange).not.toHaveBeenCalledWith(true)
  })

  it('uses the fresh detail node: its flow and its managed certificate', async () => {
    open({ node: { ...node, flow: 'xtls-rprx-vision', cert_source: 'psp_managed', cert_id: 7 }, inbound, clients: [] })
    expect(((await screen.findByLabelText('VLESS Flow')) as HTMLSelectElement).value).toBe('xtls-rprx-vision')
    expect((screen.getByLabelText('Certificate source') as HTMLSelectElement).value).toBe('psp_managed')
  })

  it.each([
    ['missing configuration', { node, clients: [] }],
    ['an upstream read error', { node, clients: [], inbound_error: 'agent is unavailable' }],
    ['malformed saved JSON', { node, clients: [], inbound: { ...inbound, settings: '{' } }],
    ['a non-object saved JSON', { node, clients: [], inbound: { ...inbound, stream_settings: '[]' } }],
    ['a missing protocol', { node, clients: [], inbound: { ...inbound, protocol: undefined } }],
    ['a blank protocol', { node, clients: [], inbound: { ...inbound, protocol: '' } }],
    ['a whitespace-only protocol', { node, clients: [], inbound: { ...inbound, protocol: '   ' } }],
    ['a missing port', { node, clients: [], inbound: { ...inbound, port: undefined } }],
    ['a zero port', { node, clients: [], inbound: { ...inbound, port: 0 } }],
    ['an out-of-range port', { node, clients: [], inbound: { ...inbound, port: 65536 } }],
    ['a non-number port', { node, clients: [], inbound: { ...inbound, port: '443' } }],
    ['a fractional port', { node, clients: [], inbound: { ...inbound, port: 443.5 } }],
  ])('shows a retryable read failure rather than "unsupported" for %s, with no fields to save over it', async (_, detail) => {
    open(detail)
    const alert = await screen.findByRole('alert')
    expect(within(alert).getByText(/Check this node's saved configuration/)).toBeTruthy()
    expect(screen.queryByText(/This protocol is not supported/i)).toBeNull()
    expect(screen.queryByLabelText(/^Port/)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Save' })).toBeNull()
    installReads({ '/admin/servers': list([server]), '/admin/nodes': list([node]), '/admin/nodes/1': { node, inbound: plain, clients: [] }, '/admin/certs': { certs: [] } })
    fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }))
    expect(((await screen.findByLabelText(/^Port/)) as HTMLInputElement).value).toBe('443')
    expect(screen.queryByRole('alert')).toBeNull()
    expect(api.put).not.toHaveBeenCalled()
  })

  it('keeps a transport failure open for retry without exposing defaults', async () => {
    open(new Error('network unavailable'))
    // The read fails: nothing to edit, and the way back is a retry.
    expect(await screen.findByText(/network unavailable/)).toBeTruthy()
    expect(screen.queryByLabelText(/^Port/)).toBeNull()
    installReads({ '/admin/servers': list([server]), '/admin/nodes': list([node]), '/admin/nodes/1': { node, inbound: plain, clients: [] }, '/admin/certs': { certs: [] } })
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(((await screen.findByLabelText(/^Port/)) as HTMLInputElement).value).toBe('443')
  })

  it('accepts empty JSON strings as empty objects', async () => {
    open({ node, inbound: { ...plain, settings: '', stream_settings: '', sniffing: '' }, clients: [] })
    expect(((await screen.findByLabelText(/^Port/)) as HTMLInputElement).value).toBe('443')
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('rejects an unknown protocol as unsupported, with no retry and no save', async () => {
    open({ node, inbound: { ...inbound, protocol: 'future-protocol' }, clients: [] })
    expect(await screen.findByText(/not supported/i)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Save' })).toBeNull()
  })

  it.each(['aes-256-gcm', '2022-future-unsupported'])('does not convert the unsupported Shadowsocks method %s to VLESS', async method => {
    open({ node, inbound: { ...plain, protocol: 'shadowsocks', settings: JSON.stringify({ method, password: 'original-secret' }) }, clients: [] })
    expect(await screen.findByText(/Shadowsocks method/i)).toBeTruthy()
    expect(screen.queryByLabelText(/^Port/)).toBeNull()
  })

  it('says a pending sync is not proof of health, and still lets the saved target be edited', async () => {
    open({ node: { ...node, config_sync_state: 'pending', flow: 'xtls-rprx-vision' }, inbound: plain, inbound_error: 'agent unavailable; saved target returned', clients: [] })
    expect(await screen.findByText(/synchronization has not been confirmed/)).toBeTruthy()
    expect(screen.queryByRole('alert')).toBeNull()
  })
})

describe('Inbound tab: saving', () => {
  it('sends the inbound, and nothing else when nothing but the port changed', async () => {
    const { onDirtyChange } = open({ node, inbound: plain, clients: [] })
    await changePort('8443')
    await waitFor(() => expect(onDirtyChange).toHaveBeenLastCalledWith(true))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(inboundPuts()).toHaveLength(1))
    expect(inboundPuts()[0][1]).toMatchObject({ protocol: 'vless', port: 8443, remark: 'old-name' })
    expect(api.put).toHaveBeenCalledTimes(1)
    expect(api.post).not.toHaveBeenCalled()
    await waitFor(() => expect(toast).toHaveBeenCalledWith(expect.objectContaining({ severity: 'success' })))
  })

  it.each(['2022-blake3-aes-128-gcm', '2022-blake3-aes-256-gcm', '2022-blake3-chacha20-poly1305'])('keeps the Shadowsocks method %s and its password when saving', async method => {
    open({ node, inbound: { ...plain, protocol: 'shadowsocks', settings: JSON.stringify({ method, password: 'original-secret' }) }, clients: [] })
    await changePort('8444')
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(inboundPuts()).toHaveLength(1))
    const saved = inboundPuts()[0][1] as { protocol: string; settings: string }
    expect(saved.protocol).toBe('shadowsocks')
    expect(JSON.parse(saved.settings)).toEqual(expect.objectContaining({ method, password: 'original-secret' }))
  })

  it('persists a changed VLESS flow through the metadata endpoint with the flow only, never sort_order', async () => {
    open({ node: { ...node, sort_order: 30 }, inbound: plain, clients: [] })
    fireEvent.change(await screen.findByLabelText('VLESS Flow'), { target: { value: 'xtls-rprx-vision' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(metadataPuts()).toHaveLength(1))
    expect(metadataPuts()[0][1]).toEqual({ flow: 'xtls-rprx-vision' })
    // Same order as the legacy dialog: the inbound first.
    expect(api.put.mock.calls.map(c => c[0])).toEqual(['/admin/nodes/1/inbound', '/admin/nodes/1/metadata'])
  })

  it('says the inbound is saved and which part is not when the flow write fails', async () => {
    open({ node, inbound: plain, clients: [] })
    fireEvent.change(await screen.findByLabelText('VLESS Flow'), { target: { value: 'xtls-rprx-vision' } })
    api.put.mockImplementation(async (url: string) => {
      if (url === '/admin/nodes/1/metadata') throw Object.assign(new Error('x'), { response: { data: { error: 'flow refused' } } })
      return { data: {} }
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText(/The inbound was saved, but its VLESS flow was not: flow refused/)).toBeTruthy()
    expect(toast).not.toHaveBeenCalledWith(expect.objectContaining({ severity: 'success' }))
  })

  it('binds and unbinds the managed certificate after the inbound, and names it when that fails', async () => {
    open({ node: { ...node, cert_source: 'psp_managed', cert_id: 7 }, inbound, clients: [] })
    await screen.findByLabelText('Certificate source')
    fireEvent.change(screen.getByLabelText('Certificate source'), { target: { value: '' } })
    api.put.mockImplementation(async (url: string) => {
      if (url === '/admin/nodes/1/cert-source') throw Object.assign(new Error('x'), { response: { data: { error: 'cert refused' } } })
      return { data: {} }
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText(/certificate source was not: cert refused/)).toBeTruthy()
    expect(api.put.mock.calls.map(c => c[0])).toEqual(['/admin/nodes/1/inbound', '/admin/nodes/1/cert-source'])
    expect(api.put.mock.calls[1][1]).toEqual({ source: 'manual', cert_id: 0 })
  })

  it('refuses incomplete REALITY keys before any request and shows why in the bar', async () => {
    open({ node, inbound: reality, clients: [] })
    fireEvent.change(await screen.findByLabelText(/Private Key/), { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText(/Generate or fill in Reality privateKey/)).toBeTruthy()
    expect(api.put).not.toHaveBeenCalled()
  })
})

describe('Inbound tab: JSON mode', () => {
  it('switches to the raw documents, sends them as written, and refuses invalid JSON', async () => {
    const { onDirtyChange } = open({ node, inbound: plain, clients: [] })
    fireEvent.click(await screen.findByRole('radio', { name: 'JSON' }))
    // Turning it on snapshots the form into the editors; that is not an edit.
    const settings = await screen.findByLabelText('settings')
    expect((settings as HTMLTextAreaElement).value).toContain('decryption')
    expect(onDirtyChange).not.toHaveBeenCalledWith(true)
    fireEvent.change(settings, { target: { value: '{' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText(/settings is not valid JSON/)).toBeTruthy()
    expect(api.put).not.toHaveBeenCalled()
    fireEvent.change(settings, { target: { value: '{"decryption":"none","x":1}' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(inboundPuts()).toHaveLength(1))
    expect(inboundPuts()[0][1]).toMatchObject({ settings: '{"decryption":"none","x":1}' })
  })

  it('offers no JSON mode for a server that is not 3X-UI', async () => {
    open({ node, inbound: plain, clients: [] }, { servers: [{ ...server, panel_type: 'sui' }] })
    await screen.findByLabelText(/^Port/)
    expect(screen.queryByRole('radio', { name: 'JSON' })).toBeNull()
  })
})

describe('Inbound tab: a retry after a partial save', () => {
  const failOn = (target: string) => api.put.mockImplementation(async (url: string) => {
    if (url === target) throw Object.assign(new Error('x'), { response: { data: { error: 'refused' } } })
    return { data: {} }
  })
  const urls = () => api.put.mock.calls.map(c => c[0])

  it('sends only the metadata again when the inbound went through and the flow did not', async () => {
    open({ node, inbound: plain, clients: [] })
    fireEvent.change(await screen.findByLabelText('VLESS Flow'), { target: { value: 'xtls-rprx-vision' } })
    failOn('/admin/nodes/1/metadata')
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await screen.findByText(/VLESS flow was not/)
    api.put.mockClear(); api.put.mockResolvedValue({ data: {} })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(urls()).toContain('/admin/nodes/1/metadata'))
    expect(urls()).not.toContain('/admin/nodes/1/inbound')
  })

  it('sends only the certificate source again when that was the part that failed', async () => {
    open({ node: { ...node, cert_source: 'psp_managed', cert_id: 7 }, inbound, clients: [] })
    fireEvent.change(await screen.findByLabelText('Certificate source'), { target: { value: '' } })
    failOn('/admin/nodes/1/cert-source')
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await screen.findByText(/certificate source was not/)
    api.put.mockClear(); api.put.mockResolvedValue({ data: {} })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(urls()).toContain('/admin/nodes/1/cert-source'))
    expect(urls()).toEqual(['/admin/nodes/1/cert-source'])
  })

  it('sends the inbound again once the form was edited after the partial failure', async () => {
    open({ node, inbound: plain, clients: [] })
    fireEvent.change(await screen.findByLabelText('VLESS Flow'), { target: { value: 'xtls-rprx-vision' } })
    failOn('/admin/nodes/1/metadata')
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await screen.findByText(/VLESS flow was not/)
    api.put.mockClear(); api.put.mockResolvedValue({ data: {} })
    await changePort('9443')
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(inboundPuts()).toHaveLength(1))
    expect(inboundPuts()[0][1]).toMatchObject({ port: 9443 })
  })
})

describe('Inbound tab: fields that belong to the node', () => {
  it('sends the node\'s current name, not the one the form was read with, and a rename is not an edit', async () => {
    const onDirtyChange = vi.fn()
    installReads({ '/admin/servers': list([server]), '/admin/nodes': list([node]), '/admin/nodes/1': { node, inbound: plain, clients: [] }, '/admin/certs': { certs: [] } })
    function Renamed() {
      const [name, setName] = useState('old-name')
      return <><button onClick={() => setName('Renamed')}>rename</button><InboundTab node={{ ...node, display_name: name }} onDirtyChange={onDirtyChange} /></>
    }
    mountPage(<Renamed />)
    await screen.findByLabelText(/^Port/)
    fireEvent.click(screen.getByRole('button', { name: 'rename' }))
    expect(onDirtyChange).not.toHaveBeenCalledWith(true)
    await changePort('8443')
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(inboundPuts()).toHaveLength(1))
    expect(inboundPuts()[0][1]).toMatchObject({ remark: 'Renamed', port: 8443 })
  })
})

describe('Inbound tab: a Passwall Node server', () => {
  const xrayServer = { ...server, panel_type: 'psp', url: 'psp://agent', core_engine: 'xray', desired_core_engine: 'xray' }
  const singServer = { ...xrayServer, core_engine: 'sing-box', desired_core_engine: 'sing-box' }
  // Written by the API or another version of the panel: every document has fields the form does not show.
  const settings = { decryption: 'none', fallbacks: [{ dest: 8080 }], unseen: 1 }
  const stream = {
    network: 'ws', security: 'tls', finalmask: { tcp: [] },
    wsSettings: { path: '/ws', host: 'h.example', headers: { 'X-Keep': 'yes' }, heartbeatPeriod: 15 },
    tlsSettings: { serverName: 'a.example', curvePreferences: ['X25519'], certificates: [{ certificateFile: '/a.pem', keyFile: '/a.key', ocspStapling: 60 }, { certificateFile: '/b.pem', keyFile: '/b.key' }] },
    sockopt: { mark: 7, domainStrategy: 'UseIP' },
  }
  const sniffing = { enabled: true, destOverride: ['http', 'tls'], domainsExcluded: ['x.example'] }
  const rich = { ...inbound, settings: JSON.stringify(settings), stream_settings: JSON.stringify(stream), sniffing: JSON.stringify(sniffing), allocate: '{"strategy":"always"}', expiry_time: 1900000000000 }
  const save = async () => {
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(inboundPuts()).toHaveLength(1))
    return inboundPuts()[0][1] as Record<'settings' | 'stream_settings' | 'sniffing' | 'allocate', string> & { expiry_time?: number }
  }

  it('sends the stored documents back untouched when only the port changed', async () => {
    open({ node, inbound: rich, clients: [] }, { servers: [xrayServer] })
    await changePort('8443')
    expect(await save()).toMatchObject({ port: 8443, settings: rich.settings, stream_settings: rich.stream_settings, sniffing: rich.sniffing, allocate: rich.allocate, expiry_time: rich.expiry_time })
  })

  it('changes only what was edited, and keeps what the form does not show', async () => {
    open({ node, inbound: rich, clients: [] }, { servers: [xrayServer] })
    fireEvent.change(await screen.findByLabelText('WebSocket Path'), { target: { value: '/new' } })
    fireEvent.change(screen.getByLabelText('Certificate file path'), { target: { value: '/c.pem' } })
    fireEvent.change(screen.getByLabelText('SO_MARK'), { target: { value: '9' } })
    fireEvent.click(screen.getByRole('switch', { name: 'Route only', hidden: true }))
    const saved = await save()
    const s = JSON.parse(saved.stream_settings)
    expect(s.wsSettings).toMatchObject({ path: '/new', host: 'h.example', headers: { 'X-Keep': 'yes' }, heartbeatPeriod: 15 })
    expect(s.tlsSettings).toMatchObject({ serverName: 'a.example', curvePreferences: ['X25519'] })
    expect(s.tlsSettings.certificates).toMatchObject([{ certificateFile: '/c.pem', keyFile: '/a.key', ocspStapling: 60 }, { certificateFile: '/b.pem', keyFile: '/b.key' }])
    expect(s.sockopt).toEqual({ mark: 9, domainStrategy: 'UseIP' })
    expect(s.finalmask).toEqual({ tcp: [] })
    expect(saved.settings).toBe(rich.settings)
    expect(JSON.parse(saved.sniffing)).toEqual({ enabled: true, destOverride: ['http', 'tls'], domainsExcluded: ['x.example'], metadataOnly: false, routeOnly: true })
  })

  it('drops the settings of a network that was left, and the socket options that were turned off', async () => {
    open({ node, inbound: rich, clients: [] }, { servers: [xrayServer] })
    fireEvent.change(await screen.findByLabelText('Transport (network)'), { target: { value: 'xhttp' } })
    fireEvent.click(screen.getByRole('switch', { name: 'Enable sockopt', hidden: true }))
    const s = JSON.parse((await save()).stream_settings)
    expect(s.network).toBe('xhttp')
    expect(s.xhttpSettings).toMatchObject({ path: '/' })
    expect('wsSettings' in s).toBe(false)
    expect('sockopt' in s).toBe(false)
  })

  it('shows sniffing off where none is stored, and turning it on saves the list shown', async () => {
    open({ node, inbound: plain, clients: [] }, { servers: [xrayServer] })
    const sniff = await screen.findByRole('switch', { name: 'Enable sniffing', hidden: true })
    expect(sniff.getAttribute('aria-checked')).toBe('false')
    fireEvent.click(sniff)
    expect(JSON.parse((await save()).sniffing)).toEqual({ enabled: true, destOverride: ['http', 'tls', 'quic', 'fakedns'], metadataOnly: false, routeOnly: false })
  })

  it('moves a Host header of HTTPUpgrade into its own field, since Xray refuses it as a header', async () => {
    const stored = { ...plain, stream_settings: JSON.stringify({ network: 'httpupgrade', security: 'none', httpupgradeSettings: { path: '/u', headers: { Host: 'h.example', 'X-Keep': 'yes' } } }) }
    open({ node, inbound: stored, clients: [] }, { servers: [xrayServer] })
    await changePort('8443')
    expect(JSON.parse((await save()).stream_settings).httpupgradeSettings).toEqual({ path: '/u', host: 'h.example', headers: { 'X-Keep': 'yes' } })
  })

  it('replaces the old name of a REALITY field with the new one when it is edited', async () => {
    const stored = { ...inbound, stream_settings: JSON.stringify({ network: 'tcp', security: 'reality', realitySettings: { dest: 'old.example:443', serverNames: ['old.example'], privateKey: 'k', shortIds: ['ab'], mldsa65Seed: 'seed', settings: { publicKey: 'p' } } }) }
    open({ node, inbound: stored, clients: [] }, { servers: [xrayServer] })
    fireEvent.change(await screen.findByLabelText(/^Reality dest/), { target: { value: 'new.example:443' } })
    const r = JSON.parse((await save()).stream_settings).realitySettings
    expect(r).toMatchObject({ target: 'new.example:443', mldsa65Seed: 'seed', privateKey: 'k' })
    expect('dest' in r).toBe(false)
  })

  it('removes the deployed copy of a managed certificate when it is unbound', async () => {
    const stored = { ...inbound, stream_settings: JSON.stringify({ network: 'tcp', security: 'tls', tlsSettings: { serverName: 'a', certificates: [{ certificate: ['PEM'], key: ['KEY'] }] } }) }
    open({ node: { ...node, cert_source: 'psp_managed', cert_id: 7 }, inbound: stored, clients: [] }, { servers: [xrayServer] })
    fireEvent.change(await screen.findByLabelText('Certificate source'), { target: { value: '' } })
    expect(JSON.parse((await save()).stream_settings).tlsSettings.certificates).toEqual([])
  })

  it('keeps the socket options of a Shadowsocks inbound', async () => {
    const stored = { ...inbound, protocol: 'shadowsocks', settings: JSON.stringify({ method: '2022-blake3-aes-256-gcm', password: 'secret' }), stream_settings: '{"network":"tcp","security":"none"}' }
    open({ node, inbound: stored, clients: [] }, { servers: [xrayServer] })
    fireEvent.click(await screen.findByRole('switch', { name: 'Enable sockopt', hidden: true }))
    fireEvent.click(screen.getByRole('switch', { name: 'TCP Fast Open', hidden: true }))
    expect(JSON.parse((await save()).stream_settings).sockopt).toEqual({ tcpFastOpen: true })
  })

  it('shows a Trojan inbound without TLS as it is, and lets TLS be turned on', async () => {
    open({ node, inbound: { ...plain, protocol: 'trojan' }, clients: [] }, { servers: [xrayServer] })
    const security = await screen.findByLabelText('Transport security') as HTMLSelectElement
    expect(security.value).toBe('none')
    fireEvent.change(security, { target: { value: 'tls' } })
    fireEvent.change(screen.getByLabelText('TLS serverName'), { target: { value: 'a.example' } })
    const s = JSON.parse((await save()).stream_settings)
    expect(s).toMatchObject({ security: 'tls', tlsSettings: { serverName: 'a.example' } })
  })

  it('lets TLS be turned on for a Trojan inbound stored with an empty security', async () => {
    open({ node, inbound: { ...plain, protocol: 'trojan', stream_settings: '{"network":"tcp","security":""}' }, clients: [] }, { servers: [xrayServer] })
    expect((await screen.findByLabelText('Transport security') as HTMLSelectElement).value).toBe('none')
  })

  it.each([
    ['a certificate file with its key in the document', '{"certificateFile":"/a.pem","key":["K"]}'],
    ['a certificate in the document with its key in a file', '{"certificate":["C"],"keyFile":"/a.key"}'],
    ['a certificate that only verifies clients', '{"certificateFile":"/ca.pem","usage":"verify"}'],
  ])('saves %s, which Xray takes', async (_, cert) => {
    open({ node, inbound: { ...plain, stream_settings: `{"network":"tcp","security":"tls","tlsSettings":{"certificates":[${cert}]}}` }, clients: [] }, { servers: [xrayServer] })
    await changePort('8443')
    expect(JSON.parse((await save()).stream_settings).tlsSettings.certificates).toEqual([JSON.parse(cert)])
  })

  it('offers a 3X-UI inbound no option for a stored value its list does not have', async () => {
    open({ node, inbound: { ...plain, protocol: 'vmess', stream_settings: '{"network":"tcp","security":"reality"}' }, clients: [] })
    const security = await screen.findByLabelText('Transport security') as HTMLSelectElement
    expect([...security.options].map(o => o.value)).toEqual(['none', 'tls'])
  })

  it('does not turn TLS on by saving something else', async () => {
    open({ node, inbound: { ...plain, protocol: 'trojan' }, clients: [] }, { servers: [xrayServer] })
    await changePort('8443')
    expect((await save()).stream_settings).toBe(plain.stream_settings)
  })

  it('reads the other names Xray has for a network, so that an edit is what the core runs', async () => {
    // Xray takes rawSettings over tcpSettings when both are there.
    const stored = { ...plain, stream_settings: JSON.stringify({ network: 'RAW', security: 'none', rawSettings: { acceptProxyProtocol: true, unseen: 1 } }) }
    open({ node, inbound: stored, clients: [] }, { servers: [xrayServer] })
    const proxy = (await screen.findAllByRole('switch', { name: 'Accept Proxy Protocol' }))[0]
    expect(proxy.getAttribute('aria-checked')).toBe('true')
    fireEvent.click(proxy)
    const s = JSON.parse((await save()).stream_settings)
    expect(s.tcpSettings).toMatchObject({ acceptProxyProtocol: false, unseen: 1 })
    expect('rawSettings' in s).toBe(false)
  })

  it('does not write a field next to its other spelling, nor lose a target given as a port', async () => {
    const stored = { ...inbound, stream_settings: JSON.stringify({ network: 'tcp', security: 'reality', realitySettings: { dest: 8443, serverNames: ['old.example'], privateKey: 'k', shortIds: ['ab'], maxTimeDiff: 60000, settings: { publicKey: 'p' } } }) }
    open({ node, inbound: stored, clients: [] }, { servers: [xrayServer] })
    fireEvent.change(await screen.findByLabelText(/^Reality serverNames/), { target: { value: 'new.example' } })
    const r = JSON.parse((await save()).stream_settings).realitySettings
    expect(r).toMatchObject({ target: '8443', serverNames: ['new.example'], maxTimeDiff: 60000 })
    expect('maxTimediff' in r).toBe(false)
  })

  it.each([
    ['a Host header', xrayServer, { stream_settings: JSON.stringify({ network: 'xhttp', security: 'none', splithttpSettings: { path: '/x', extra: { headers: { host: 'h.example' } } } }) }, (b: Record<string, string>) => expect(JSON.parse(b.stream_settings).xhttpSettings).toEqual({ path: '/x', host: 'h.example', extra: { headers: {} } })],
    ['sniffing on sing-box', singServer, { sniffing: rich.sniffing }, (b: Record<string, string>) => expect(b.sniffing).toBe('{}')],
    ['xver on sing-box', singServer, { stream_settings: reality.stream_settings.replace('"target"', '"xver":1,"target"') }, (b: Record<string, string>) => expect(JSON.parse(b.stream_settings).realitySettings.xver).toBe(0)],
    ['Shadowsocks over WebSocket on sing-box', singServer, { protocol: 'shadowsocks', settings: '{"method":"2022-blake3-aes-256-gcm","password":"x"}', stream_settings: '{"network":"ws","security":"tls"}' }, (b: Record<string, string>) => expect(JSON.parse(b.stream_settings)).toMatchObject({ network: 'tcp', security: 'none' })],
    ['a network name sing-box does not have', singServer, { stream_settings: '{"network":"websocket","security":"none"}' }, (b: Record<string, string>) => expect(JSON.parse(b.stream_settings).network).toBe('ws')],
    ['a spelling of tproxy sing-box does not read', singServer, { stream_settings: '{"network":"tcp","security":"none","sockopt":{"tproxy":"OFF"}}' }, (b: Record<string, string>) => expect(JSON.parse(b.stream_settings).sockopt.tproxy).toBe('off')],
    ['an empty certificate', xrayServer, { stream_settings: '{"network":"tcp","security":"tls","tlsSettings":{"certificates":[{"certificateFile":"","keyFile":""}]}}' }, (b: Record<string, string>) => expect(JSON.parse(b.stream_settings).tlsSettings.certificates).toEqual([])],
  ])('says it left out %s, which has no field here, and can save that alone', async (_, srv, over, check) => {
    open({ node, inbound: { ...plain, ...over }, clients: [] }, { servers: [srv] })
    expect(await screen.findByText(/Save to apply/)).toBeTruthy()
    check(await save() as unknown as Record<string, string>)
  })

  it('does not send sing-box a sniffing document or an allocate it would refuse', async () => {
    open({ node, inbound: { ...rich, stream_settings: plain.stream_settings }, clients: [] }, { servers: [singServer] })
    await changePort('8443')
    expect(await save()).toMatchObject({ sniffing: '{}', allocate: '', settings: rich.settings })
  })

  it.each([
    ['the removed HTTP transport', xrayServer, { stream_settings: '{"network":"http","security":"none"}' }, /HTTP|http/],
    ['allowInsecure', xrayServer, { stream_settings: '{"network":"tcp","security":"tls","tlsSettings":{"allowInsecure":true}}' }, /allowInsecure/],
    ['security no core has', xrayServer, { stream_settings: '{"network":"tcp","security":"xtls"}' }, /security xtls/],
    ['VMess over REALITY on sing-box', singServer, { protocol: 'vmess', stream_settings: '{"network":"tcp","security":"reality"}' }, /security reality/],
    ['a sniffer Xray does not know', xrayServer, { sniffing: '{"enabled":false,"destOverride":["http","dns"]}' }, /destOverride dns/],
    ['half a certificate', xrayServer, { stream_settings: '{"network":"tcp","security":"tls","tlsSettings":{"certificates":[{"keyFile":"/a.key"}]}}' }, /certificate/],
    ['REALITY over WebSocket', xrayServer, { stream_settings: reality.stream_settings.replace('"tcp"', '"ws"') }, /REALITY/],
    ['Hysteria 2', xrayServer, { protocol: 'hysteria2' }, /hysteria2/],
    ['ChaCha20', xrayServer, { protocol: 'shadowsocks', settings: '{"method":"2022-blake3-chacha20-poly1305","password":"x"}' }, /chacha20/],
    ['XHTTP on sing-box', singServer, { stream_settings: '{"network":"xhttp","security":"none"}' }, /xhttp/],
    ['TLS without a certificate on sing-box', singServer, { stream_settings: '{"network":"tcp","security":"tls"}' }, /certificate/],
  ])('refuses to save %s, and says why', async (_, srv, over, words) => {
    open({ node, inbound: { ...inbound, ...over }, clients: [] }, { servers: [srv] })
    await changePort('8443')
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect((await screen.findAllByText(words)).length).toBeGreaterThan(0)
    expect(inboundPuts()).toHaveLength(0)
  })
})
