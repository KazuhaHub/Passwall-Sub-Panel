// @vitest-environment jsdom
import { createMemoryRouter, RouterProvider } from 'react-router'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { makeTestQueryClient, queryWrapper } from '@/test/queryTestUtils'
import TrafficView from './TrafficView'

const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), put: vi.fn(), delete: vi.fn() }))
vi.mock('@/api/client', () => ({ client: api }))
vi.mock('@/i18n', () => ({ default: { t: (k: string) => k, language: 'zh-CN' } }))
// ECharts has no layout in jsdom and throws on dispose; not what this tests.
vi.mock('@/components/TrafficChart', () => ({ default: () => null }))
vi.mock('@/components/SplitTrafficChart', () => ({ default: ({ series }: { series: { name: string }[] }) => <ul>{series.map(s => <li key={s.name}>{`series:${s.name}`}</li>)}</ul> }))
// A separate section with its own tests; not what this file tests.
vi.mock('./UserServerUsage', () => ({ UserServerUsage: () => null }))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (_k: string, o?: { defaultValue?: string }) => o?.defaultValue ?? _k,
    i18n: { language: 'zh-CN' },
  }),
}))

function mount(entry = '/') {
  const router = createMemoryRouter([{ path: '/', element: <TrafficView /> }], { initialEntries: [entry] })
  return render(<RouterProvider router={router} />, { wrapper: queryWrapper(makeTestQueryClient()) })
}

beforeEach(() => vi.clearAllMocks())
afterEach(cleanup)

describe('TrafficView', () => {
  it('reports a failed read instead of rendering an empty, all-zero chart', async () => {
    // The four loads ran inside one Promise.all with no catch, so a failure
    // produced an unhandled rejection and left the page showing zero traffic —
    // indistinguishable from "this fleet moved no data".
    api.get.mockRejectedValue(new Error('offline'))
    mount()

    await waitFor(() => expect(screen.getByText('traffic.load_failed')).toBeTruthy())
  })

  it('reads a tunnel listener\'s row as its line of the landing, and other rows by name', async () => {
    const emptyList = { items: [], total: 0, page: 1, page_size: 25 }
    const base = { panel_name: 'entry', region: 'HK', tags: [], permanent_total_bytes: 0, period_used_bytes: 0, today_used_bytes: 0 }
    api.get.mockImplementation(async (url: string) => {
      switch (url) {
        case '/admin/traffic/nodes/top':
          return { data: { items: [
            { ...base, node_id: 1, display_name: 'plain-node' },
            { ...base, node_id: 77, display_name: 'hidden-listener', tunnel_line: true, parent_node_id: 5, parent_name: 'HK-1', line_name: 'Mobile' },
          ] } }
        case '/admin/traffic/top': return { data: { items: [] } }
        case '/admin/nodes': case '/admin/users': return { data: emptyList }
        case '/admin/settings/ui': return { data: {} }
        default: return { data: { items: [], buckets: [], series: [], totals: {}, total: 0 } }
      }
    })
    mount()
    fireEvent.click(await screen.findByRole('tab', { name: 'traffic.tab_rank' }))
    fireEvent.click(await screen.findByRole('radio', { name: 'traffic.scope_node' }))
    await screen.findByText('plain-node')
    expect(screen.getByText('traffic.node_tunnel_line')).toBeTruthy()
    expect(screen.queryByText('hidden-listener')).toBeNull()
  })

  it('asks for the history the address names: the user, the range, the granularity and the zone', async () => {
    // Filter state lives in the URL, so a shared link or a refresh lands on the same view, and the
    // request carries exactly what the link says ("view usage" on a user opens ?user=N).
    const emptyList = { items: [], total: 0, page: 1, page_size: 200 }
    api.get.mockImplementation(async (url: string) => {
      if (url === '/admin/nodes' || url === '/admin/users') return { data: emptyList }
      if (url === '/admin/settings/ui') return { data: {} }
      if (url.startsWith('/admin/traffic/user/7/history')) return { data: { scope: 'user', user_id: 7, period: 'hour', since: '', until: '', items: [] } }
      return { data: { items: [] } }
    })
    mount('/?user=7&range=7&period=hour&tz=Asia/Tokyo')

    await waitFor(() => expect(api.get.mock.calls.some(([u]) => u === '/admin/traffic/user/7/history')).toBe(true))
    const call = api.get.mock.calls.find(([u]) => u === '/admin/traffic/user/7/history')!
    expect(call[1].params).toMatchObject({ period: 'hour', tz: 'Asia/Tokyo' })
    // The id has no row in the (empty) user list, and still reads as that user, not as "all users".
    expect(await screen.findByDisplayValue('#7')).toBeTruthy()
  })

  const emptyList = { items: [], total: 0, page: 1, page_size: 25 }
  const figures = { permanent_total_bytes: 0, period_used_bytes: 0, today_used_bytes: 0 }
  function serve(extra: (url: string, params: Record<string, unknown>) => unknown) {
    api.get.mockImplementation(async (url: string, cfg?: { params?: Record<string, unknown> }) => {
      const hit = extra(url, cfg?.params ?? {})
      if (hit !== undefined) return { data: hit }
      if (url === '/admin/nodes' || url === '/admin/users') return { data: emptyList }
      if (url === '/admin/settings/ui') return { data: {} }
      return { data: { items: [] } }
    })
  }

  it('ranks servers, and reads one server\'s trend from the server history', async () => {
    serve((url) => {
      if (url === '/admin/traffic/servers/top') return { items: [{ ...figures, panel_id: 3, name: 'Guangzhou', nodes_count: 2, lines_count: 1 }] }
      if (url === '/admin/traffic/servers/history') return { scope: 'server', period: 'day', since: '2026-01-01', until: '2026-01-30', items: [] }
      return undefined
    })
    mount('/?scope=server&server=3')

    await waitFor(() => expect(api.get.mock.calls.some(([u]) => u === '/admin/traffic/servers/history')).toBe(true))
    expect(api.get.mock.calls.find(([u]) => u === '/admin/traffic/servers/history')![1].params).toMatchObject({ panel_id: 3, period: 'day' })
    // The picker names the server from the server rank, which staff may read (the server list is admin-only).
    expect(await screen.findByDisplayValue('Guangzhou')).toBeTruthy()

    fireEvent.click(screen.getByRole('tab', { name: 'traffic.tab_rank' }))
    expect(await screen.findByText('Guangzhou')).toBeTruthy()
  })

  it('splits the all-nodes trend into its busiest series, and only when no single node is chosen', async () => {
    serve((url, params) => {
      if (url === '/admin/traffic/breakdown') {
        return {
          by: params.by, period: 'day', since: '2026-01-01', until: '2026-01-30',
          series: [{ id: 1, name: 'Tokyo', total_bytes: 5, items: [{ date: '2026-01-01', up_bytes: 1, down_bytes: 4, total_bytes: 5 }] }],
          other: { total_bytes: 0, items: [{ date: '2026-01-01', up_bytes: 0, down_bytes: 0, total_bytes: 0 }] },
        }
      }
      return undefined
    })
    mount('/?scope=node&view=split')

    expect(await screen.findByText('series:Tokyo')).toBeTruthy()
    expect(api.get.mock.calls.find(([u]) => u === '/admin/traffic/breakdown')![1].params).toMatchObject({ by: 'node', period: 'day' })
    cleanup()

    // One node is one series: there is nothing to split, so the split read is not made.
    vi.clearAllMocks()
    mount('/?scope=node&view=split&node=9')
    await waitFor(() => expect(api.get.mock.calls.some(([u]) => u === '/admin/traffic/nodes/history')).toBe(true))
    expect(api.get.mock.calls.some(([u]) => u === '/admin/traffic/breakdown')).toBe(false)
    expect(screen.queryByRole('radio', { name: 'traffic.trend.view_split' })).toBeNull()
  })

  it('folds a landing\'s tunnel lines under it in the node rank, with its own listener as a part', async () => {
    serve((url, params) => {
      if (url === '/admin/traffic/nodes/top' && params.group === 'landing') {
        return { items: [{
          ...figures, node_id: 1, display_name: 'Tokyo', panel_name: 'tk', region: 'JP', tags: [], period_used_bytes: 300,
          own: { ...figures, period_used_bytes: 100 },
          lines: [{ ...figures, node_id: 11, display_name: 'hidden', panel_name: 'gz', region: 'JP', tags: [], tunnel_line: true, parent_node_id: 1, parent_name: 'Tokyo', line_name: 'Guangzhou', period_used_bytes: 200 }],
        }] }
      }
      return undefined
    })
    mount('/?tab=rank&scope=node')

    expect(await screen.findByText('Tokyo')).toBeTruthy()
    // Collapsed by default: the parts appear when the landing is expanded.
    expect(screen.queryByText('traffic.node_own')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: /expand_row/ }))
    expect(await screen.findByText('traffic.node_own')).toBeTruthy()
    expect(screen.getByText('traffic.node_line')).toBeTruthy()
    expect(screen.queryByText('hidden')).toBeNull()
  })

  it('shows a measured forward line as a part of the landing\'s own listener, beside what is left', async () => {
    serve((url, params) => {
      if (url === '/admin/traffic/nodes/top' && params.group === 'landing') {
        return { items: [{
          ...figures, node_id: 1, display_name: 'Tokyo', panel_name: 'tk', region: 'JP', tags: [], period_used_bytes: 100,
          own: { ...figures, period_used_bytes: 100 },
          direct: { ...figures, period_used_bytes: 70 },
          forwards: [{ ...figures, line_id: 'a', line_name: 'via GZ', entry_panel_id: 20, entry_panel_name: 'gz-entry', period_used_bytes: 30 }],
        }] }
      }
      return undefined
    })
    mount('/?tab=rank&scope=node')

    fireEvent.click(await screen.findByRole('button', { name: /expand_row/ }))
    // The listener is split: what is left carries the "direct" wording, not the unsplit one.
    expect(await screen.findByText('traffic.node_direct')).toBeTruthy()
    expect(screen.queryByText('traffic.node_own')).toBeNull()
    const forward = screen.getByText('traffic.node_forward').closest('tr')!
    // Measured on the entry server, which is the server the row names.
    expect(forward.textContent).toContain('gz-entry')
  })

  it('shows what a server forwards beside its own traffic', async () => {
    serve(url => {
      if (url === '/admin/traffic/servers/top') {
        return { items: [
          { ...figures, panel_id: 20, name: 'gz-entry', nodes_count: 0, lines_count: 0, forwards_count: 2, forwarded: { period_used_bytes: 3 * 1024 ** 3, today_used_bytes: 0 } },
          { ...figures, panel_id: 10, name: 'tk', nodes_count: 1, lines_count: 0, forwards_count: 0, forwarded: { period_used_bytes: 0, today_used_bytes: 0 } },
        ] }
      }
      return undefined
    })
    mount('/?tab=rank&scope=server')

    const entry = (await screen.findByText('gz-entry')).closest('tr')!
    expect(entry.textContent).toContain('3.00 GB')
    // A server that forwards nothing shows no figure there, not a zero that reads as "measured, idle".
    expect(screen.getByText('tk').closest('tr')!.textContent).toContain('—')
  })

  it('sends the day window of the zone the history is read in, not the browser\'s', async () => {
    // These two zones are 25 hours apart, so they are never on the same calendar day: a window built from the
    // browser's date would send the same day for both.
    const until = async (tz: string) => {
      api.get.mockClear()
      serve(() => undefined)
      const view = mount(`/?scope=node&tz=${tz}`)
      await waitFor(() => expect(api.get.mock.calls.some(([u]) => u === '/admin/traffic/nodes/history')).toBe(true))
      const sent = api.get.mock.calls.find(([u]) => u === '/admin/traffic/nodes/history')![1].params.until as string
      view.unmount()
      return sent
    }
    expect(await until('Pacific/Kiritimati')).not.toBe(await until('Pacific/Pago_Pago'))
  })
})
