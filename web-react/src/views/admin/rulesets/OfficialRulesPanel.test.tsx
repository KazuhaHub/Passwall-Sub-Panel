// @vitest-environment jsdom
import { fireEvent, screen, waitFor } from '@testing-library/react'
import { QueryClientProvider } from '@tanstack/react-query'
import { render } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

import { api, installReads, toast } from './testHarness'
import ConfirmHost from '@/components/ConfirmHost'
import { makeTestQueryClient } from '@/test/queryTestUtils'
import { OfficialRulesPanel } from './OfficialRulesPanel'

const STATUS = '/admin/rules/official/status'
const status = (over: Record<string, unknown> = {}) => ({
  installed: { official: true, serial: 6, own_rules: 0 }, embedded_serial: 6,
  latest: { serial: 9, released_at: '2027-01-01T00:00:00Z', rules: 8500 },
  checked_at: '2027-01-02T03:04:05Z', update_available: true, last_error: '', mode: 'manual', auto_skipped: null, ...over,
})
const preview = (over: Record<string, unknown> = {}) => ({
  outcome: 'update', written: false, detail: '', from: 6, to: 9, added_rules: 12, removed_rules: 3,
  added_groups: ['🧪 New'], removed_groups: [], replaces_edited: false, kept_rules: 0, kept_rule_lines: [], removed_rule_lines: [], installed_sha256: 'abc123', status: status(), ...over,
})

function mount(props: Partial<Parameters<typeof OfficialRulesPanel>[0]> = {}) {
  const onApplied = vi.fn(async () => {})
  const view = render(
    <QueryClientProvider client={makeTestQueryClient()}><ConfirmHost />
      <OfficialRulesPanel dirty={false} readOnly={false} onApplied={onApplied} {...props} />
    </QueryClientProvider>)
  return { onApplied, ...view }
}

describe('the official rules panel', () => {
  it('opening it checks passively, and shows the release installed and the one available', async () => {
    installReads({ [STATUS]: status() })
    mount()
    expect(await screen.findByText('Release 6, as published')).toBeTruthy()
    expect(screen.getByText(/Release 9 is available/)).toBeTruthy()
    expect(api.get.mock.calls[0][0]).toBe(STATUS)
    expect(api.get.mock.calls[0][1]).toMatchObject({ params: { check: 1 } })
  })

  it('updating previews first, asks with what will change, then applies and reloads the page', async () => {
    installReads({ [STATUS]: status(), '/admin/rules/official/preview': preview() })
    api.post.mockResolvedValue({ data: preview({ written: true, status: status({ installed: { official: true, serial: 9 }, update_available: false }) }) })
    const { onApplied } = mount()
    fireEvent.click(await screen.findByRole('button', { name: 'Update to release 9' }))
    expect(await screen.findByText(/12 rules added, 3 removed/)).toBeTruthy()
    expect(screen.getByText(/New groups: 🧪 New/)).toBeTruthy()
    expect(api.post).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Update' }))
    await waitFor(() => expect(api.post).toHaveBeenCalledWith('/admin/rules/official/update'))
    await waitFor(() => expect(onApplied).toHaveBeenCalled())
    expect(toast).toHaveBeenCalledWith(expect.objectContaining({ severity: 'success' }))
  })

  it('a preview that would not update says why and asks nothing', async () => {
    installReads({ [STATUS]: status(), '/admin/rules/official/preview': preview({ outcome: 'blocked', detail: 'it keeps members for "X"' }) })
    const { onApplied } = mount()
    fireEvent.click(await screen.findByRole('button', { name: 'Update to release 9' }))
    await waitFor(() => expect(toast).toHaveBeenCalledWith(expect.objectContaining({ severity: 'warning' })))
    expect(String(toast.mock.calls[0][0].message)).toContain('it keeps members for "X"')
    expect(api.post).not.toHaveBeenCalled()
    expect(onApplied).not.toHaveBeenCalled()
  })

  it('edited rules are said to be outside official updates, with no way to update', async () => {
    installReads({ [STATUS]: status({ installed: { official: false, serial: 0 }, update_available: false }) })
    mount()
    expect(await screen.findByText(/were edited/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Update to release/ })).toBeNull()
    expect(screen.getByRole('button', { name: 'Check for updates' })).toBeTruthy()
  })

  it('unsaved changes hold the update back', async () => {
    installReads({ [STATUS]: status() })
    mount({ dirty: true })
    const button = await screen.findByRole('button', { name: 'Update to release 9' })
    expect((button as HTMLButtonElement).disabled).toBe(true)
    expect(screen.getByText(/Save or discard your changes/)).toBeTruthy()
  })

  it('someone who cannot change rule sets sees the state and no buttons', async () => {
    installReads({ [STATUS]: status() })
    mount({ readOnly: true })
    expect(await screen.findByText('Release 6, as published')).toBeTruthy()
    expect(screen.queryByRole('button')).toBeNull()
  })

  it('a draft started while the update was being confirmed holds it back: nothing is written over it', async () => {
    installReads({ [STATUS]: status(), '/admin/rules/official/preview': preview() })
    const onApplied = vi.fn(async () => {})
    const client = makeTestQueryClient()
    const tree = (dirty: boolean) => (
      <QueryClientProvider client={client}><ConfirmHost /><OfficialRulesPanel dirty={dirty} readOnly={false} onApplied={onApplied} /></QueryClientProvider>)
    const view = render(tree(false))
    fireEvent.click(await screen.findByRole('button', { name: 'Update to release 9' }))
    await screen.findByText(/12 rules added, 3 removed/)
    view.rerender(tree(true))
    fireEvent.click(screen.getByRole('button', { name: 'Update' }))
    await waitFor(() => expect(toast).toHaveBeenCalledWith(expect.objectContaining({ severity: 'warning' })))
    expect(api.post).not.toHaveBeenCalled()
    expect(onApplied).not.toHaveBeenCalled()
  })

  it('a draft started while the server was updating is kept: the page is not reloaded under it', async () => {
    installReads({ [STATUS]: status(), '/admin/rules/official/preview': preview() })
    const onApplied = vi.fn(async () => {})
    const client = makeTestQueryClient()
    const tree = (dirty: boolean) => (
      <QueryClientProvider client={client}><ConfirmHost /><OfficialRulesPanel dirty={dirty} readOnly={false} onApplied={onApplied} /></QueryClientProvider>)
    const view = render(tree(false))
    api.post.mockImplementation(async () => {
      view.rerender(tree(true))
      return { data: preview({ written: true }) }
    })
    fireEvent.click(await screen.findByRole('button', { name: 'Update to release 9' }))
    await screen.findByText(/12 rules added, 3 removed/)
    fireEvent.click(screen.getByRole('button', { name: 'Update' }))
    await waitFor(() => expect(toast).toHaveBeenCalledWith(expect.objectContaining({ severity: 'warning' })))
    expect(String(toast.mock.calls[0][0].message)).toContain('unsaved changes')
    expect(onApplied).not.toHaveBeenCalled()
  })

  it('checking on request asks the index, and a check that fails shows why', async () => {
    const reads: Record<string, unknown> = { [STATUS]: status({ update_available: false, latest: { serial: 6, released_at: '', rules: 8424 } }) }
    installReads(reads)
    // The server answers a failed check with 502; the reason is then on the status.
    api.post.mockImplementation(async () => {
      reads[STATUS] = status({ last_error: 'fetch: timeout', update_available: false })
      throw Object.assign(new Error('Bad gateway'), { response: { status: 502 } })
    })
    mount()
    expect(await screen.findByText('This is the latest release.')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Check for updates' }))
    await waitFor(() => expect(api.post).toHaveBeenCalledWith('/admin/rules/official/check'))
    expect(await screen.findByText(/The last check failed: fetch: timeout/)).toBeTruthy()
  })

  it('coming back to the window does not ask again by itself', async () => {
    installReads({ [STATUS]: status() })
    mount()
    await screen.findByText('Release 6, as published')
    const before = api.get.mock.calls.length
    window.dispatchEvent(new Event('focus'))
    document.dispatchEvent(new Event('visibilitychange'))
    await new Promise(r => setTimeout(r, 20))
    expect(api.get.mock.calls.length).toBe(before)
  })

  it('the switch turns automatic updates on and off', async () => {
    installReads({ [STATUS]: status() })
    api.put.mockResolvedValue({ data: status({ mode: 'auto' }) })
    mount()
    const sw = await screen.findByRole('switch', { name: 'Update automatically' })
    expect(sw.getAttribute('aria-checked')).toBe('false')
    fireEvent.click(sw)
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/admin/rules/official/mode', { mode: 'auto' }))
    await waitFor(() => expect(screen.getByRole('switch', { name: 'Update automatically' }).getAttribute('aria-checked')).toBe('true'))
    api.put.mockResolvedValue({ data: status({ mode: 'manual' }) })
    fireEvent.click(screen.getByRole('switch', { name: 'Update automatically' }))
    await waitFor(() => expect(api.put).toHaveBeenLastCalledWith('/admin/rules/official/mode', { mode: 'manual' }))
  })

  it('says why the automatic update left a release alone, and still offers it', async () => {
    installReads({ [STATUS]: status({ mode: 'auto', auto_skipped: { serial: 9, reason: 'it would drop the members of 🗑 Gone' } }) })
    mount()
    expect(await screen.findByText(/was not applied automatically: it would drop the members of 🗑 Gone/)).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Update to release 9' })).toBeTruthy()
  })

  it('a reader sees the mode but cannot change it', async () => {
    installReads({ [STATUS]: status({ mode: 'auto' }) })
    mount({ readOnly: true })
    expect(await screen.findByText('Newer releases are applied automatically.')).toBeTruthy()
    expect(screen.queryByRole('switch')).toBeNull()
  })

  it('edited rules can be put back: the lines that are kept are shown first, then it replaces and reloads', async () => {
    const edited = status({ installed: { official: false, serial: 0, own_rules: 0 }, update_available: false })
    const lines = Array.from({ length: 14 }, (_, i) => `- DOMAIN,mine${i}.example,DIRECT`)
    installReads({
      [STATUS]: edited,
      '/admin/rules/official/replace-preview': preview({
        from: 0, to: 6, added_rules: 3, removed_rules: 0, added_groups: [], removed_groups: [], replaces_edited: true, kept_rules: 14, kept_rule_lines: lines, status: edited,
      }),
    })
    api.post.mockResolvedValue({ data: preview({ written: true, replaces_edited: true, to: 6, status: status({ installed: { official: true, serial: 6, own_rules: 14 }, update_available: false }) }) })
    const { onApplied } = mount()
    fireEvent.click(await screen.findByRole('button', { name: 'Put back the official rules' }))
    expect(await screen.findByText(/14 rule lines of your own are kept/)).toBeTruthy()
    expect(screen.getByText(/mine0\.example/)).toBeTruthy()
    expect(screen.getByText(/and 4 more/)).toBeTruthy()
    expect(screen.queryByText(/mine13\.example/)).toBeNull()
    expect(api.post).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Replace' }))
    await waitFor(() => expect(api.post).toHaveBeenCalledWith('/admin/rules/official/replace', { expect: 'abc123' }))
    await waitFor(() => expect(onApplied).toHaveBeenCalled())
  })

  it('the confirmation also names what cannot be kept, and the old official lines that go', async () => {
    const edited = status({ installed: { official: false, serial: 0, own_rules: 0 }, update_available: false })
    installReads({
      [STATUS]: edited,
      '/admin/rules/official/replace-preview': preview({
        from: 0, to: 6, added_rules: 3, removed_rules: 41, replaces_edited: true, kept_rules: 0, kept_rule_lines: [],
        removed_rule_lines: ["- 'MATCH,DIRECT'"], status: edited,
      }),
    })
    mount()
    fireEvent.click(await screen.findByRole('button', { name: 'Put back the official rules' }))
    expect(await screen.findByText(/1 line cannot be kept/)).toBeTruthy()
    expect(screen.getByText(/MATCH,DIRECT/)).toBeTruthy()
    expect(screen.getByText(/40 lines that official releases have or had/)).toBeTruthy()
    expect(screen.queryByText(/No rule line of your own/)).toBeNull()
  })

  it('official rules with lines of your own above them say so', async () => {
    installReads({ [STATUS]: status({ installed: { official: true, serial: 6, own_rules: 3 } }) })
    mount()
    expect(await screen.findByText('Release 6, as published')).toBeTruthy()
    expect(screen.getByText(/3 rule lines of your own are kept above the official rules/)).toBeTruthy()
  })

  it('putting the rules back says why when it cannot, and writes nothing', async () => {
    const edited = status({ installed: { official: false, serial: 0 }, update_available: false })
    installReads({
      [STATUS]: edited,
      '/admin/rules/official/replace-preview': preview({ outcome: 'blocked', detail: 'it keeps members for 🧩 Mine', status: edited }),
    })
    mount()
    fireEvent.click(await screen.findByRole('button', { name: 'Put back the official rules' }))
    await waitFor(() => expect(toast).toHaveBeenCalledWith(expect.objectContaining({ severity: 'warning' })))
    expect(String(toast.mock.calls[0][0].message)).toContain('it keeps members for 🧩 Mine')
    expect(api.post).not.toHaveBeenCalled()
  })

  it('official rules offer no way to replace them, and a reader none for edited ones', async () => {
    installReads({ [STATUS]: status() })
    const first = mount()
    await screen.findByText('Release 6, as published')
    expect(screen.queryByRole('button', { name: 'Put back the official rules' })).toBeNull()
    first.unmount()
    installReads({ [STATUS]: status({ installed: { official: false, serial: 0 }, update_available: false }) })
    mount({ readOnly: true })
    await screen.findByText(/were edited/)
    expect(screen.queryByRole('button', { name: 'Put back the official rules' })).toBeNull()
  })

  it('shows nothing when the status cannot be read', async () => {
    installReads({ [STATUS]: new Error('boom') })
    const { container } = mount()
    await waitFor(() => expect(api.get).toHaveBeenCalled())
    expect(container.textContent).toBe('')
  })
})
