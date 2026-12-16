// @vitest-environment jsdom
import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { FamilyHealthEntry } from '@/api/types'
import { flatten, type Nested } from '@/i18n/options'
import enAdmin from '@/locales/en-US/admin.json'
import i18n from '@/test/initI18n'
import { FamilyHealthList } from './FamilyHealthList'

// The real '@/i18n' module boots asynchronously, so a render right after importing it could
// read raw keys. Register the admin strings synchronously, as the other admin view tests do.
i18n.addResourceBundle('en-US', 'admin', flatten(enAdmin as Nested), true, true)

const entries: FamilyHealthEntry[] = [
  { family: 'v6', address: '2001:db8::5', port: 443, state: 'not_probed', detail: 'PSP host has no IPv6 egress; this address was not probed' },
  { family: 'v4', address: '203.0.113.5', port: 443, state: 'unreachable', detail: 'tcp 203.0.113.5:443: refused' },
]

describe('FamilyHealthList', () => {
  it('lists v4 first, shows the failure detail, and keeps not_probed neutral with its reason', () => {
    render(<FamilyHealthList entries={entries} />)
    const items = screen.getAllByRole('listitem')
    expect(items.map(i => i.getAttribute('data-family'))).toEqual(['v4', 'v6'])
    expect(items[0].querySelector('[data-tone="danger"]')).not.toBeNull()
    expect(items[0].textContent).toContain('refused')
    expect(items[1].getAttribute('data-state')).toBe('not_probed')
    expect(items[1].querySelector('[data-tone="neutral"]')).not.toBeNull()
    expect(items[1].querySelector('[data-tone="danger"]')).toBeNull()
    expect(items[1].textContent).toContain('no IPv6 egress')
  })
})
