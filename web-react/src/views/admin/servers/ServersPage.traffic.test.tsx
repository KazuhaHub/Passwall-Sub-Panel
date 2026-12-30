// @vitest-environment jsdom
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { api, installReads, list, mount, server } from './testHarness'
import ServersPage from './ServersPage'

vi.mock('@/components/TrafficChart', () => ({ default: ({ items }: { items: unknown[] }) => <p>{`chart:${items.length}`}</p> }))

const day = (date: string, total: number) => ({ date, up_bytes: 0, down_bytes: total, total_bytes: total })
const breakdown = {
  by: 'server', period: 'day', since: '2026-01-01', until: '2026-01-07',
  series: [{ id: 1, name: 'server', total_bytes: 3 * 1024 ** 3, items: [day('2026-01-01', 1024 ** 3), day('2026-01-02', 2 * 1024 ** 3)] }],
  other: { total_bytes: 0, items: [day('2026-01-01', 0), day('2026-01-02', 0)] },
}

describe('traffic on the servers page', () => {
  it('draws each server\'s last seven days in the list from ONE read, an idle server as zero', async () => {
    installReads({
      '/admin/servers': list([server, { ...server, id: 2, name: 'idle' }]),
      '/admin/traffic/breakdown': breakdown,
    })
    mount(<ServersPage />)

    const busy = (await screen.findByText('server')).closest('tr')!
    expect(await within(busy).findByRole('img', { name: 'admin:servers.traffic.spark_label' })).toBeTruthy()
    expect(within(busy).getByText('3.00 GB')).toBeTruthy()
    // In no series means it moved nothing, and the read answered: a zero, not a dash.
    const idle = screen.getByText('idle').closest('tr')!
    expect(within(idle).getByText('0')).toBeTruthy()

    const reads = api.get.mock.calls.filter(([u]) => u === '/admin/traffic/breakdown')
    expect(new Set(reads.map(([, cfg]) => JSON.stringify(cfg.params))).size).toBe(1)
    expect(reads[0][1].params).toMatchObject({ by: 'server', period: 'day' })
  })

  it('shows a dash, not a zero, when the traffic read fails', async () => {
    installReads({ '/admin/traffic/breakdown': new Error('offline') })
    mount(<ServersPage />)
    const row = (await screen.findByText('server')).closest('tr')!
    // After the read has failed, not while it is still pending (which also shows a dash).
    await waitFor(() => expect(api.get.mock.calls.some(([u]) => u === '/admin/traffic/breakdown')).toBe(true))
    await new Promise(r => setTimeout(r, 0))
    expect(within(row).queryByRole('img', { name: 'admin:servers.traffic.spark_label' })).toBeNull()
    expect(within(row).queryByText('0')).toBeNull()
    // The traffic cell itself: other cells of the row (an unknown version) show a dash of their own.
    expect(within(row).getByTestId('server-traffic').textContent).toBe('—')
  })

  it('shows the server\'s figures and trend on its overview', async () => {
    installReads({
      '/admin/traffic/servers/top': { items: [{ panel_id: 1, name: 'server', nodes_count: 1, lines_count: 0, permanent_total_bytes: 5 * 1024 ** 3, period_used_bytes: 2 * 1024 ** 3, today_used_bytes: 1024 ** 3 }] },
      '/admin/traffic/servers/history': { scope: 'server', period: 'day', since: '', until: '', items: [day('2026-01-01', 1), day('2026-01-02', 2)] },
    })
    mount(<ServersPage />, '/admin/servers/1')

    expect(await screen.findByText('chart:2')).toBeTruthy()
    expect(screen.getByText('2.00 GB')).toBeTruthy()
    expect(api.get.mock.calls.find(([u]) => u === '/admin/traffic/servers/history')![1].params).toMatchObject({ panel_id: 1, period: 'day' })
    // A button drawn as a link: it is found by its text, and what matters is where it leads.
    expect(screen.getByText('admin:servers.traffic.open').closest('a')!.getAttribute('href')).toContain('scope=server&server=1')
  })
})
