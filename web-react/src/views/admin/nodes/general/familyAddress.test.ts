import type { Server } from '@/api/servers'
import { describe, expect, it } from 'vitest'
import { familyAddressProblem, familyCandidates, familyAddressPatch } from './familyAddress'

describe('familyAddressProblem', () => {
  it('accepts blank (unset) and an IP literal of the right family', () => {
    expect(familyAddressProblem('', 'v4')).toBe('')
    expect(familyAddressProblem('  ', 'v6')).toBe('')
    expect(familyAddressProblem('8.8.8.8', 'v4')).toBe('')
    expect(familyAddressProblem(' 2001:4860:4860::8888 ', 'v6')).toBe('')
  })

  it('refuses a hostname, the other family, a bracketed or zoned literal', () => {
    expect(familyAddressProblem('v4.example.com', 'v4')).toBe('nodes.validate.address_v4')
    expect(familyAddressProblem('2001:4860:4860::8888', 'v4')).toBe('nodes.validate.address_v4')
    expect(familyAddressProblem('8.8.8.8', 'v6')).toBe('nodes.validate.address_v6')
    expect(familyAddressProblem('[2001:4860:4860::8888]', 'v6')).toBe('nodes.validate.address_v6')
    expect(familyAddressProblem('fe80::1%eth0', 'v6')).toBe('nodes.validate.address_v6')
    expect(familyAddressProblem('999.1.1.1', 'v4')).toBe('nodes.validate.address_v4')
    expect(familyAddressProblem('1.2.3', 'v4')).toBe('nodes.validate.address_v4')
  })
})

describe('familyCandidates', () => {
  const psp: Pick<Server, 'panel_type' | 'address' | 'interface_addresses'> = { panel_type: 'psp', address: '198.51.100.9', interface_addresses: ['198.51.100.9', '2001:db8::1', '203.0.113.5', '2001:db8::2'] }
  it('lists the reported addresses of one family, the observed one first', () => {
    expect(familyCandidates(psp, 'v4')).toEqual(['198.51.100.9', '203.0.113.5'])
    expect(familyCandidates(psp, 'v6')).toEqual(['2001:db8::1', '2001:db8::2'])
  })
  it('offers nothing for a server that is not a Passwall Node or reported none', () => {
    expect(familyCandidates({ ...psp, panel_type: '3xui' }, 'v4')).toEqual([])
    expect(familyCandidates({ panel_type: 'psp', address: '198.51.100.9' }, 'v4')).toEqual([])
    expect(familyCandidates(undefined, 'v6')).toEqual([])
  })
})

describe('familyAddressPatch', () => {
  it('sends nothing for a field that was not changed, so the server keeps it', () => {
    const base = { address_v4: '8.8.8.8', address_v6: '' }
    expect(familyAddressPatch(base, base)).toEqual({})
  })
  it('sends only the changed field, trimmed, and "" to clear', () => {
    const base = { address_v4: '8.8.8.8', address_v6: '' }
    expect(familyAddressPatch({ ...base, address_v6: ' 2001:4860:4860::8888 ' }, base)).toEqual({ address_v6: '2001:4860:4860::8888' })
    expect(familyAddressPatch({ ...base, address_v4: '' }, base)).toEqual({ address_v4: '' })
  })
})
