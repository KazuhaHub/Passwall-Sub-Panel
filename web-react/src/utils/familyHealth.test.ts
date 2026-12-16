import { describe, expect, it } from 'vitest'
import { FAMILY_ORDER, familyLabel, familyStateKey, familyTone, sortFamilies } from './familyHealth'

describe('familyTone', () => {
  it('maps the probe verdicts to tones', () => {
    expect(familyTone('ok')).toBe('success')
    expect(familyTone('unreachable')).toBe('danger')
    expect(familyTone('down')).toBe('danger')
    expect(familyTone('inconclusive')).toBe('warning')
  })
  it('never paints a probe that did not run, or an unknown state, as a failure', () => {
    for (const s of ['not_probed', 'unknown', '', 'something-new']) {
      expect(familyTone(s)).toBe('neutral')
    }
  })
})

describe('familyStateKey', () => {
  it('folds anything unrecognised into unknown so a label always exists', () => {
    expect(familyStateKey('not_probed')).toBe('not_probed')
    expect(familyStateKey('panel_unreachable')).toBe('unreachable')
    expect(familyStateKey('down')).toBe('unreachable')
    expect(familyStateKey('')).toBe('unknown')
    expect(familyStateKey('weird')).toBe('unknown')
  })
})

describe('familyLabel / sortFamilies', () => {
  it('uses the language-neutral names', () => {
    expect(familyLabel('v4')).toBe('IPv4')
    expect(familyLabel('v6')).toBe('IPv6')
  })
  it('lists v4 before v6 whatever the server order was, without mutating the input', () => {
    const input = [{ family: 'v6' }, { family: 'v4' }]
    expect(sortFamilies(input).map(f => f.family)).toEqual(['v4', 'v6'])
    expect(input[0].family).toBe('v6')
    expect(FAMILY_ORDER).toEqual(['v4', 'v6'])
  })
})
