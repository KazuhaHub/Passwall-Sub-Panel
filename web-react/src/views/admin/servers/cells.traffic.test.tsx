// @vitest-environment jsdom
import '@/test/initI18n'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { TrafficCell } from './cells'

afterEach(cleanup)

// In the table the cell is right-aligned and the chart has a fixed width, so the chart's left edge moves with the
// length of the total ("0" against "72.65 GB"). A minimum, right-aligned slot for the total lines both up down the
// column. A card has no column, so there the total stays next to the chart.
describe('servers list: traffic cell', () => {
  const zero = { values: [0, 0], total: 0 }
  const busy = { values: [1, 2], total: 72.65 * 1024 ** 3 }

  it('gives the total a right-aligned minimum slot when it is one of a column', () => {
    render(<><TrafficCell traffic={zero} aligned /><TrafficCell traffic={busy} aligned /></>)
    const totals = screen.getAllByTestId('server-traffic-total')
    expect(totals).toHaveLength(2)
    for (const total of totals) {
      expect(total.className).toContain('min-w-[9ch]')
      expect(total.className).toContain('text-right')
      expect(total.className).toContain('tabular-nums')
    }
  })

  it('keeps the total next to the chart where there is no column to line up with', () => {
    render(<TrafficCell traffic={zero} />)
    const total = screen.getByTestId('server-traffic-total')
    expect(total.className).not.toContain('min-w-')
    expect(total.className).toContain('tabular-nums')
  })
})
