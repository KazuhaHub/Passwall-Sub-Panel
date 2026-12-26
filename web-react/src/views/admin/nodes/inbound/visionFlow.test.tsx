// @vitest-environment jsdom
import { useState } from 'react'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Server } from '@/api/servers'
import type { Node } from '@/api/types'
import '@/test/initI18n'
import { api, installReads } from '../testHarness'
import { InboundForm, type InboundFormProps } from './InboundForm'
import { coreProblem, supportOf } from './coreSupport'
import { EMPTY_INBOUND, type InboundFormState } from './inboundModel'
import { parseInboundForEdit } from './inboundSettings'
import { saveInbound } from './saveInbound'

const VISION = 'xtls-rprx-vision'
const psp = (engine: 'xray' | 'sing-box') => ({ id: 3, name: 'Taipei', url: 'psp://agent', panel_type: 'psp', capabilities: [], core_engine: engine, desired_core_engine: engine } as unknown as Server)
const xui = { id: 1, name: 'Tokyo', url: 'https://tokyo.example.test', panel_type: '3xui', capabilities: [] } as unknown as Server

// The API leaves an empty flow out of the node altogether.
const node = (flow?: string) => ({ id: 1, panel_id: 3, display_name: 'n', server_address: 'a.example', region: 'TW', tags: [], sort_order: 0, relays: [], cert_source: 'manual', ...(flow ? { flow } : {}) }) as unknown as Node
const inbound = (network: string) => ({
  protocol: 'vless', port: 443, enable: true, settings: '{"decryption":"none"}', sniffing: '{}',
  stream_settings: JSON.stringify({ network, security: 'reality', realitySettings: { target: 'example.com:443', serverNames: ['example.com'], privateKey: 'private', shortIds: ['abcd'], settings: { publicKey: 'public' } } }),
})

let state: InboundFormState
function Host({ initial, server }: { initial: InboundFormState; server: Server } & Partial<InboundFormProps>) {
  const [form, setForm] = useState(initial)
  state = form
  return <InboundForm form={form} setForm={setForm} json={false} onGenKeys={vi.fn()} onGenSSPassword={vi.fn()} genKeysBusy={false} server={server} />
}
async function mount(server: Server, initial: InboundFormState = { ...EMPTY_INBOUND, panel_id: server.id }) {
  installReads({ '/admin/certs': { certs: [] } })
  render(<Host initial={initial} server={server} />)
  await waitFor(() => expect(api.get).toHaveBeenCalledWith('/admin/certs', expect.anything()))
}
const pick = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } })
const network = (value: string) => pick('Transport (network)', value)

beforeEach(() => { api.put.mockReset(); api.put.mockResolvedValue({ data: {} }) })

describe.each(['tcp', 'xhttp', 'grpc'])('an existing REALITY inbound over %s', net => {
  it('opens with the flow it is stored with, none included', () => {
    expect(parseInboundForEdit(node(), inbound(net)).vless_flow).toBe('')
    expect(parseInboundForEdit(node(VISION), inbound(net)).vless_flow).toBe(VISION)
  })

  it.each([undefined, VISION])('leaves the flow %s alone when only the port is saved', async flow => {
    const support = supportOf(psp('xray'))
    await saveInbound(node(flow), { ...parseInboundForEdit(node(flow), inbound(net), support), port: 8443 }, support, false)
    expect(api.put.mock.calls.map(c => c[0])).toEqual(['/admin/nodes/1/inbound'])
    expect(api.put.mock.calls[0][1]).not.toHaveProperty('clear_flow')
  })
})

describe('a change of transport', () => {
  it.each(['xhttp', 'grpc', 'ws', 'httpupgrade'])('to %s on Xray takes Vision off, and TCP puts it back', async net => {
    await mount(psp('xray'))
    network(net)
    expect(state.vless_flow).toBe('')
    network('tcp')
    expect(state.vless_flow).toBe(VISION)
  })

  it('keeps Vision over HTTPUpgrade on sing-box, which carries it', async () => {
    await mount(psp('sing-box'))
    network('httpupgrade')
    expect(state.vless_flow).toBe(VISION)
    network('ws')
    expect(state.vless_flow).toBe('')
  })

  it('does not bring Vision to a flow the person chose', async () => {
    await mount(psp('xray'))
    network('xhttp')
    pick('VLESS Flow', VISION)
    pick('VLESS Flow', '')
    network('tcp')
    expect(state.vless_flow).toBe('')
  })

  it('gives an existing inbound without a flow none on the way back', async () => {
    await mount(psp('xray'), { ...parseInboundForEdit(node(), inbound('tcp'), supportOf(psp('xray'))), panel_id: 3 })
    network('xhttp')
    network('tcp')
    expect(state.vless_flow).toBe('')
  })

  it('does not add Vision when REALITY is picked over a transport that cannot carry it', async () => {
    await mount(psp('xray'), { ...EMPTY_INBOUND, panel_id: 3, vless_security: 'tls', vless_flow: '' })
    network('xhttp')
    pick('Transport security', 'reality')
    expect(state.vless_flow).toBe('')
    network('tcp')
    expect(state.vless_flow).toBe(VISION)
  })

  it('leaves the 3X-UI form as it was', async () => {
    await mount(xui)
    network('xhttp')
    expect(state.vless_flow).toBe(VISION)
  })
})

describe('a change of security on an existing inbound', () => {
  it.each(['', VISION])('comes back to the stored flow "%s"', async flow => {
    await mount(psp('xray'), { ...parseInboundForEdit(node(flow || undefined), inbound('tcp'), supportOf(psp('xray'))), panel_id: 3 })
    pick('Transport security', 'tls')
    pick('Transport security', 'reality')
    expect(state.vless_flow).toBe(flow)
  })
})

describe('saving a flow that is removed', () => {
  it('goes with the inbound itself, which the server would otherwise refuse over the new transport', async () => {
    const support = supportOf(psp('xray'))
    const form = { ...parseInboundForEdit(node(VISION), inbound('tcp'), support), vless_network: 'xhttp' as const, vless_flow: '' }
    await saveInbound(node(VISION), form, support, false)
    expect(api.put.mock.calls.map(c => c[0])).toEqual(['/admin/nodes/1/inbound'])
    expect(api.put.mock.calls[0][1]).toMatchObject({ clear_flow: true })
  })
})

describe('coreProblem', () => {
  const form = (over: Partial<InboundFormState>): InboundFormState => ({ ...EMPTY_INBOUND, private_key: 'k', ...over })
  it('reports Vision over a transport the core cannot carry it on', () => {
    expect(coreProblem(form({ vless_network: 'xhttp' }), supportOf(psp('xray')))).toEqual({ code: 'inbound_flow_network', params: { network: 'xhttp', core: 'Xray' } })
    expect(coreProblem(form({ vless_network: 'ws' }), supportOf(psp('sing-box')))?.code).toBe('inbound_flow_network')
  })
  it('accepts what the cores run', () => {
    expect(coreProblem(form({}), supportOf(psp('xray')))).toBeNull()
    expect(coreProblem(form({ vless_network: 'xhttp', vless_flow: '' }), supportOf(psp('xray')))).toBeNull()
    expect(coreProblem(form({ vless_network: 'xhttp', vless_encryption: 'mlkem768x25519plus.native.600s.key' }), supportOf(psp('xray')))).toBeNull()
    expect(coreProblem(form({ vless_network: 'httpupgrade' }), supportOf(psp('sing-box')))).toBeNull()
  })
})
