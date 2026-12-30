import { describe, expect, it } from 'vitest'
import vectors from './access.vectors.json'
import type { TagFilter } from '@/api/types'
import { impossible, judge, lineLabels, type Labels } from './rules'

// The same cases internal/service/group/access_vectors_test.go runs against the matcher.
describe('judge agrees with the server matcher', () => {
  const node: Labels = vectors.node
  for (const c of vectors.cases as unknown as { name: string; filter: Partial<TagFilter>; line?: { region: string; tags: string[] }; blocked?: boolean; gate: string }[]) {
    it(c.name, () => {
      const rule = { tag_filter: { all: false, tags: [], ...c.filter }, blocked_panel_ids: c.blocked ? [7] : [] }
      const v = judge(rule, node, c.line && { ...c.line, address: node.address }, 7)
      expect(v.gate ?? '').toBe(c.gate)
      expect(v.ok).toBe(c.gate === '')
    })
  }
})

describe('what adding tags can do', () => {
  const rule = (mode: 'any' | 'all', ...tags: string[]) => ({ tag_filter: { all: false, mode, tags }, blocked_panel_ids: [] })
  const node: Labels = { region: 'TW', tags: ['a'], address: 'n' }
  it('offers each tag when one is enough', () => expect(judge(rule('any', 'tag:x', 'y', 'region:US'), node).addable).toEqual(['x', 'y']))
  it('offers only what is missing when all are needed', () => expect(judge(rule('all', 'a', 'x', 'vendor:v'), node).addable).toEqual(['x', 'vendor:v']))
  it('offers nothing when tags alone cannot do it', () => {
    expect(judge(rule('all', 'x', 'region:US'), node).addable).toEqual([])
    expect(judge(rule('all', 'x', ' '), node).addable).toEqual([])
  })
})

it('a following line has the labels of the node as given', () => {
  const node = { region: 'US', tags: ['new'], server_address: 'n' }
  expect(lineLabels(node, { follow_node: true, region: 'TW', tags: ['old'] })).toEqual({ region: 'US', tags: ['new'], address: 'n' })
  expect(lineLabels(node, { follow_node: false, region: 'TW', tags: ['old'] })).toEqual({ region: 'TW', tags: ['old'], address: 'n' })
})

it('says when no line could ever meet a condition', () => {
  const f = (mode: 'any' | 'all', ...tags: string[]) => impossible({ all: false, mode, tags })
  expect(f('all', 'region:TW', 'region:US')).toBe('regions')
  expect(f('all', 'node:a', 'node:b', 'x')).toBe('nodes')
  expect(f('all', 'x', ' ')).toBe('blank')
  expect(f('any', ' ')).toBe('blank')
  // One of them is enough, or they are the same one.
  expect(f('any', 'region:TW', 'region:US')).toBeNull()
  expect(f('any', 'x', ' ')).toBeNull()
  expect(f('all', 'region:TW', 'region:tw', 'x')).toBeNull()
  expect(f('all')).toBeNull()
})
