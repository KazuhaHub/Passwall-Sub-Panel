// @vitest-environment jsdom
import { fireEvent, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useState } from 'react'
import type { Node } from '@/api/types'
import { api, mountPage } from '../testHarness'
import { forward, landing, metadataPuts, serve } from '../lines/editorHarness'
import { GeneralTab } from './GeneralTab'

const toast = vi.hoisted(() => vi.fn())
vi.mock('@/components/feedback/toasts', () => ({ pushToast: toast, pushSnack: toast }))

function open(over: Parameters<typeof landing>[1] = {}, onDirtyChange = vi.fn()) {
  const node = landing([forward], { hide_direct: true, ...over })
  serve(node)
  // The harness answers for a line editor with one extra draft line; this tab sends exactly the node's own lines.
  api.post.mockResolvedValue({ data: { groups: [{ id: 1, name: 'VIP' }, { id: 2, name: 'Staff' }], node_groups: [1], saved_node_groups: [1, 2], relays: node.relays?.map(() => [1]) } })
  mountPage(<GeneralTab node={node} onDirtyChange={onDirtyChange} />)
  return { node, onDirtyChange }
}

beforeEach(() => toast.mockReset())

/** The region is a country picker: type part of the name, then choose the country. */
async function pickRegion(name: string) {
  const input = screen.getByLabelText(/Region/)
  fireEvent.change(input, { target: { value: name } })
  fireEvent.keyDown(input, { key: 'ArrowDown' })
  fireEvent.click(await screen.findByRole('option', { name: new RegExp(name) }))
}

describe('General tab', () => {
  it('saves the four fields and the current flow, and nothing that belongs to a line, the exit or the order', async () => {
    open()
    fireEvent.change(await screen.findByLabelText(/Display name/), { target: { value: 'Taipei 01' } })
    await pickRegion('Taiwan')
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(metadataPuts()).toHaveLength(1))
    // `relays` absent keeps every line and the direct line's switch; `flow` must be sent or the server clears it.
    expect(metadataPuts()[0][1]).toEqual({ display_name: 'Taipei 01', server_address: 'land.example', region: 'TW', tags: ['premium'], flow: 'xtls-rprx-vision' })
    expect(api.put).toHaveBeenCalledTimes(1)
  })

  it('reports unsaved edits to the page and clears them when the edit is undone', async () => {
    const { onDirtyChange } = open()
    const name = await screen.findByLabelText(/Display name/)
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)
    fireEvent.change(name, { target: { value: 'x' } })
    await waitFor(() => expect(onDirtyChange).toHaveBeenLastCalledWith(true))
    fireEvent.change(name, { target: { value: 'Landing' } })
    await waitFor(() => expect(onDirtyChange).toHaveBeenLastCalledWith(false))
  })

  it('refuses a blank name before any request and says which field', async () => {
    open()
    fireEvent.change(await screen.findByLabelText(/Display name/), { target: { value: ' ' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findAllByText('Required')).not.toHaveLength(0)
    expect(api.put).not.toHaveBeenCalled()
  })

  it('previews the groups that would see the node, and the one it would leave', async () => {
    open()
    await waitFor(() => expect(screen.getByTestId('node-groups').textContent).toContain('VIP'))
    expect(screen.getByTestId('node-groups-removed').textContent).toContain('Staff')
    await pickRegion('Japan')
    await waitFor(() => expect(api.post.mock.calls.at(-1)![1]).toMatchObject({ region: 'JP', relays: [{ id: 'F1', region: 'CN', tags: ['cmcc'] }] }))
  })

  it('reminds that its region and tags do not reach existing lines, only when there are lines', async () => {
    open()
    expect(await screen.findByText(/does not change lines that already exist|existing lines/i)).toBeTruthy()
  })
})

describe('General tab, IP addresses by version (ADR 0045)', () => {
  const reporting = [{ id: 1, name: 'Landing server', url: 'psp://agt_1', address: '198.51.100.9', panel_type: 'psp', capabilities: [], interface_addresses: ['198.51.100.9', '2001:db8::1'] }]

  it('leaves both addresses out of a save that did not touch them, so the server keeps them', async () => {
    open({ address_v4: '8.8.8.8', address_v6: '2001:4860:4860::8888' })
    fireEvent.change(await screen.findByLabelText(/Display name/), { target: { value: 'Taipei 01' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(metadataPuts()).toHaveLength(1))
    expect(metadataPuts()[0][1]).not.toHaveProperty('address_v4')
    expect(metadataPuts()[0][1]).not.toHaveProperty('address_v6')
  })

  it('sends a changed address, and "" to clear one', async () => {
    open({ address_v4: '8.8.8.8' })
    fireEvent.change(await screen.findByLabelText('IPv6 address'), { target: { value: '2001:4860:4860::8888' } })
    fireEvent.change(screen.getByLabelText('IPv4 address'), { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(metadataPuts()).toHaveLength(1))
    expect(metadataPuts()[0][1]).toMatchObject({ address_v4: '', address_v6: '2001:4860:4860::8888' })
  })

  it('refuses a hostname or the wrong family before any request', async () => {
    open()
    fireEvent.change(await screen.findByLabelText('IPv4 address'), { target: { value: 'v4.example.com' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText(/IPv4 address/, { selector: '[role="alert"], p' })).toBeTruthy()
    expect(api.put).not.toHaveBeenCalled()
  })

  it('sends only the address that was edited when the node is refetched mid-edit with another IPv4', async () => {
    const node = landing([forward], { hide_direct: true, address_v4: '8.8.8.8' })
    serve(node)
    api.post.mockResolvedValue({ data: { groups: [], node_groups: [], saved_node_groups: [], relays: [[1]] } })
    function Refetching() {
      const [n, setN] = useState<Node>(node)
      return <><button onClick={() => setN({ ...node, address_v4: '1.1.1.1' })}>refetch</button><GeneralTab node={n} onDirtyChange={vi.fn()} /></>
    }
    mountPage(<Refetching />)
    fireEvent.change(await screen.findByLabelText('IPv6 address'), { target: { value: '2001:4860:4860::8888' } })
    fireEvent.click(screen.getByRole('button', { name: 'refetch' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(metadataPuts()).toHaveLength(1))
    expect(metadataPuts()[0][1]).toMatchObject({ address_v6: '2001:4860:4860::8888' })
    expect(metadataPuts()[0][1]).not.toHaveProperty('address_v4')
  })

  it('offers the addresses the node reported as one-click candidates, never filling them on its own', async () => {
    const node = landing([forward], { hide_direct: true })
    serve(node, reporting)
    api.post.mockResolvedValue({ data: { groups: [], node_groups: [], saved_node_groups: [], relays: [[1]] } })
    mountPage(<GeneralTab node={node} onDirtyChange={vi.fn()} />)
    const v4 = await screen.findByLabelText('IPv4 address') as HTMLInputElement
    expect(v4.value).toBe('')
    fireEvent.click(await screen.findByRole('button', { name: '198.51.100.9' }))
    expect(v4.value).toBe('198.51.100.9')
    expect((screen.getByLabelText('IPv6 address') as HTMLInputElement).value).toBe('')
    expect(screen.getByRole('button', { name: '2001:db8::1' })).toBeTruthy()
  })

  it('offers no candidates when the server reported none', async () => {
    open()
    await screen.findByLabelText('IPv4 address')
    expect(screen.queryByTestId('address-candidates-v4')).toBeNull()
  })

  it('shows the server\'s refusal on the field it names', async () => {
    open()
    fireEvent.change(await screen.findByLabelText('IPv4 address'), { target: { value: '10.0.0.1' } })
    api.put.mockRejectedValueOnce({ response: { status: 400, data: { error: 'validation: address_v4 "10.0.0.1" is not a public address' } } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    const msg = await screen.findByText(/is not a public address/)
    expect(screen.getByLabelText('IPv4 address').getAttribute('aria-describedby')).toContain(msg.id)
    expect(screen.getByLabelText('IPv6 address').getAttribute('aria-describedby') ?? '').not.toContain(msg.id)
  })
})
