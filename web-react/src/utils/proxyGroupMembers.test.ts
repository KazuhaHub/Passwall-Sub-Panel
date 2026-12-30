import { describe, expect, it } from 'vitest'

import type { ProxyGroupInspectGroup, ProxyGroupMember, RuleSet } from '@/api/rules'
import { DEFAULT_PROXY_GROUP_ORDER, appendUniqueProxyGroupMember, applyProxyGroupOrder, defaultProxyGroupOptions, pruneRuleSetProxyGroupMetadata, proxyGroupMemberIdentity, proxyGroupMemberListsEqual, proxyGroupOptionsEqual, proxyGroupOrderEqual, reorderProxyGroupMembers, reorderProxyGroupNames } from './proxyGroupMembers'

describe('proxy group member editor helpers', () => {
  it('lists the AI group right after the main selector when a rule set declares no order', () => {
    expect(DEFAULT_PROXY_GROUP_ORDER.slice(0, 3)).toEqual(['🚀 节点选择', '💬 Ai平台', '🎮 UDP控制'])
    expect(DEFAULT_PROXY_GROUP_ORDER.filter(n => n === '💬 Ai平台')).toHaveLength(1)
  })

  const node: ProxyGroupMember = { kind: 'node', node_id: 42 }
  const direct: ProxyGroupMember = { kind: 'builtin', value: 'DIRECT' }
  const remaining: ProxyGroupMember = { kind: 'node_set', value: 'remaining' }

  it('moves a concrete node before DIRECT without mutating the source', () => {
    const source = [direct, node, remaining]
    expect(reorderProxyGroupMembers(source, 1, 0)).toEqual([node, direct, remaining])
    expect(source).toEqual([direct, node, remaining])
  })

  it('does not append a duplicate typed reference', () => {
    const source = [node]
    expect(appendUniqueProxyGroupMember(source, { kind: 'node', node_id: 42 })).toBe(source)
  })

  it('keeps node IDs and selector values distinct in identities', () => {
    expect(proxyGroupMemberIdentity(node)).toBe('node::42')
    expect(proxyGroupMemberIdentity(remaining)).toBe('node_set:remaining:0')
  })

  it('keeps individual lines distinct from their parent node and each other', () => {
    const first: ProxyGroupMember = { kind: 'line', node_id: 42, line_id: 'relay-1' }
    const second: ProxyGroupMember = { kind: 'line', node_id: 42, line_id: 'direct' }
    expect(proxyGroupMemberIdentity(first)).toBe('line:42:relay-1')
    expect(appendUniqueProxyGroupMember([node, first], second)).toEqual([node, first, second])
    const source = [node, first]
    expect(appendUniqueProxyGroupMember(source, { ...first })).toBe(source)
    expect(proxyGroupMemberListsEqual([first], [second])).toBe(false)
  })

  it('detects unsaved member changes including order and restoring defaults', () => {
    expect(proxyGroupMemberListsEqual([direct, node], [{ ...direct }, { ...node }])).toBe(true)
    expect(proxyGroupMemberListsEqual([node, direct], [direct, node])).toBe(false)
    expect(proxyGroupMemberListsEqual(undefined, undefined)).toBe(true)
    expect(proxyGroupMemberListsEqual(undefined, [])).toBe(false)
  })

  it('creates type-specific defaults and detects unsaved option changes', () => {
    expect(defaultProxyGroupOptions('select')).toEqual({ type: 'select' })
    expect(defaultProxyGroupOptions('url-test')).toMatchObject({ type: 'url-test', interval: 300, lazy: true, timeout: 5000, tolerance: 50 })
    expect(defaultProxyGroupOptions('load-balance')).toMatchObject({ type: 'load-balance', strategy: 'consistent-hashing' })
    const baseline = defaultProxyGroupOptions('fallback')
    expect(proxyGroupOptionsEqual(baseline, { ...baseline })).toBe(true)
    expect(proxyGroupOptionsEqual(baseline, { ...baseline, timeout: 3000 })).toBe(false)
    expect(proxyGroupOptionsEqual(undefined, baseline)).toBe(false)
  })

  it('applies partial group order and supports drag-style reordering', () => {
    const groups = [{ name: 'A' }, { name: 'B' }, { name: 'C' }]
    expect(applyProxyGroupOrder(groups, ['C', 'missing']).map(group => group.name)).toEqual(['C', 'A', 'B'])
    expect(reorderProxyGroupNames(['C', 'A', 'B'], 2, 0)).toEqual(['B', 'C', 'A'])
    expect(proxyGroupOrderEqual(['A', 'B'], ['A', 'B'])).toBe(true)
    expect(proxyGroupOrderEqual(['A', 'B'], ['B', 'A'])).toBe(false)
  })

  it('uses the project default order and appends groups not in that order', () => {
    const groups = [
      { name: '🐟 漏网之鱼' },
      { name: '🏠 自定义代理组' },
      { name: '🍎 苹果服务' },
      { name: '🚀 节点选择' },
      { name: '🇨🇳 中国大陆' },
      { name: '⚡ QUIC控制' },
      { name: '🎮 UDP控制' },
    ]
    expect(applyProxyGroupOrder(groups, []).map(group => group.name)).toEqual([
      '🚀 节点选择',
      '🎮 UDP控制',
      '⚡ QUIC控制',
      '🇨🇳 中国大陆',
      '🍎 苹果服务',
      '🐟 漏网之鱼',
      '🏠 自定义代理组',
    ])
  })

  it('prunes orphaned members, options, and order without mutating the rule set', () => {
    const ruleSet: RuleSet = {
      slug: 'custom', name: 'Custom', sort: 1, enabled: true, direct_subscription_domain: false,
      content: '- MATCH,Keep', proxy_group_order: ['Removed', 'Keep'],
      proxy_group_members: { Removed: [direct], Keep: [remaining] },
      proxy_group_options: { Removed: { type: 'fallback' } },
    }
    const groups = [{ name: 'Keep' }] as ProxyGroupInspectGroup[]
    const result = pruneRuleSetProxyGroupMetadata(ruleSet, groups)

    expect(result.removedGroups).toEqual(['Removed'])
    expect(result.ruleSet.proxy_group_order).toEqual(['Keep'])
    expect(result.ruleSet.proxy_group_members).toEqual({ Keep: [remaining] })
    expect(result.ruleSet.proxy_group_options).toEqual({})
    expect(ruleSet.proxy_group_order).toEqual(['Removed', 'Keep'])
    expect(ruleSet.proxy_group_members).toHaveProperty('Removed')
  })
})
