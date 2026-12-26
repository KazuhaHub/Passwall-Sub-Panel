// @vitest-environment jsdom
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

vi.mock('../../shared/useNodesT', () => ({ useNodesT: () => (k: string) => k }))
vi.mock('@/components/common/HelpTip', () => ({ InfoTip: () => null }))

import { RouteBudget } from './RouteBudget'

afterEach(cleanup)

const budget = { entries: 950, rules: 4, bytes: 900, max_entries: 1000, max_rules: 50, max_bytes: 65536, engine: 'xray' }

it('marks a figure near its limit in weight as well as colour, and keeps the accent out of the ok bar', () => {
  render(<RouteBudget budget={budget as never} />)
  const near = screen.getByTestId('routes-budget-entries')
  const ok = screen.getByTestId('routes-budget-rules')
  expect(near.querySelector('span')!.className).toContain('font-semibold')
  expect(near.innerHTML).toContain('bg-warning-ink')
  expect(ok.querySelector('span')!.className).not.toContain('font-semibold')
  // The accent can be the orange preset, which is nearly the warning colour.
  expect(ok.innerHTML).not.toMatch(/bg-(primary|brand)/)
})
