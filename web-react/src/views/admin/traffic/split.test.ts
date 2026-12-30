import { describe, expect, it } from 'vitest'
import { uniqueSeriesNames } from './split'

describe('uniqueSeriesNames', () => {
  it('leaves distinct names alone', () => {
    expect(uniqueSeriesNames([{ id: 1, name: 'Tokyo', panel_name: 'a' }, { id: 2, name: 'Osaka', panel_name: 'a' }], 'Other')).toEqual(['Tokyo', 'Osaka'])
  })

  it('tells two nodes of one name apart by their server, since the legend, the tooltip and hiding a band all go by name', () => {
    expect(uniqueSeriesNames([{ id: 1, name: 'Tokyo', panel_name: 'a' }, { id: 2, name: 'Tokyo', panel_name: 'b' }], 'Other')).toEqual(['Tokyo · a', 'Tokyo · b'])
  })

  it('falls back to the id when the server does not tell them apart either, and never yields the remainder\'s name', () => {
    const names = uniqueSeriesNames([{ id: 1, name: 'Tokyo', panel_name: 'a' }, { id: 2, name: 'Tokyo', panel_name: 'a' }, { id: 3, name: 'Other' }], 'Other')
    expect(names).toEqual(['Tokyo · a #1', 'Tokyo · a #2', 'Other #3'])
    expect(new Set(names).size).toBe(3)
  })
})
