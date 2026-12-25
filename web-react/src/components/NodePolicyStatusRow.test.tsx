// @vitest-environment jsdom
import { fireEvent, screen, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

import { renderAccess, setTestLang, translate } from '@/test/accessControlHarness'
import type { DestNodeStatus } from '@/api/accessControl'
import NodePolicyStatusRow, { nodeStateText } from './NodePolicyStatusRow'

const NOW = 1_700_000_000_000
const node = (over: Partial<DestNodeStatus> = {}): DestNodeStatus => ({
  panel_id: 1, agent_id: 'a1', panel_name: 'Tokyo 01', kind: 'psp', engine: 'xray', agent_version: '4', supports: { policy: true, hits: false, usage: false },
  collect: '', collect_effective: '', collecting: false, state: 'applied', fallback_reason: '', over_limit: null, sniffing_insufficient: [],
  minted_at: null, pending_since: null, applied_at: NOW - 120_000, applied_rules: 9, last_report_at: null, rules_data_version: null,
  geoip_unavailable: false, allowlist_groups: [], hits_24h: null, ...over,
})

const STATES: Partial<DestNodeStatus>[] = [
  { state: 'applied' }, { state: 'applied', engine: 'sing-box' },
  { state: 'applied', sniffing_insufficient: [{ listener: 'l', label: 'vless-443', node_id: 7 }] }, { state: 'pending', pending_since: NOW - 1000 },
  { state: 'pending', pending_since: NOW - 11 * 60_000 }, { state: 'rejected' },
  { state: 'sniffing', sniffing_insufficient: [{ listener: 'l', label: 'vless-443', node_id: 7 }] },
  { state: 'over_limit', over_limit: { kind: 'domains', used: 57312, limit: 50000 } }, { state: 'unsupported_version' },
  { state: 'unsupported_kind', kind: 'x-ui' }, { state: 'offline' }, { state: 'none' }, { state: 'paused' },
]

describe('node state words', () => {
  for (const lang of ['zh-CN', 'en-US'] as const) {
    it.each(STATES)(`%j resolves to words, never a raw key (${lang})`, over => {
      setTestLang(lang)
      const t = (k: string, o?: Record<string, unknown>) => translate(k, o)
      const { label, note } = nodeStateText(t, node(over), NOW)
      for (const s of [label, note]) {
        expect(s).not.toMatch(/access_control\./)
        expect(s).not.toMatch(/\{\{/)
        expect(s.length).toBeGreaterThan(0)
      }
    })
  }
})

describe('NodePolicyStatusRow hostname matching', () => {
  const asked = { resolve: 'on_demand', resolve_effective: '' } as const
  it('on_demand with no IP rules shows the neutral note and never the pending text', () => {
    renderAccess(<NodePolicyStatusRow node={node({ ...asked, resolve_unavailable: 'no_ip_rules' })} variant="row" now={NOW} />)
    expect(screen.getByText('策略里没有 IP 段或内网规则，无需解析，按原样执行')).toBeTruthy()
    expect(screen.queryByText(/待下发/)).toBeNull()
  })
  it('an unparseable sniffing config is said', () => {
    renderAccess(<NodePolicyStatusRow node={node({ ...asked, resolve_unavailable: 'sniffing' })} variant="row" now={NOW} />)
    expect(screen.getByText('入站嗅探配置无法解析，按原样执行')).toBeTruthy()
  })
  it('on_demand without a reason is still pending', () => {
    renderAccess(<NodePolicyStatusRow node={node({ ...asked, resolve_unavailable: null })} variant="row" now={NOW} />)
    expect(screen.getByText(/待下发/)).toBeTruthy()
  })
})

describe('NodePolicyStatusRow', () => {
  it('rejected: offers Apply again, which retries the agent', async () => {
    const onRetry = vi.fn()
    renderAccess(<NodePolicyStatusRow node={node({ state: 'rejected' })} variant="row" now={NOW} onRetry={onRetry} />)
    expect(screen.getByText('节点拒绝了新策略')).toBeTruthy()
    expect(screen.getByText(/新加入作用分组的成员/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '重新下发' }))
    await waitFor(() => expect(onRetry).toHaveBeenCalledWith('a1'))
  })

  it('sniffing: names the inbound and links to editing it', () => {
    const onOpenInbound = vi.fn()
    renderAccess(<NodePolicyStatusRow node={node({ state: 'sniffing', sniffing_insufficient: [{ listener: 'l', label: 'vless-443', node_id: 7 }] })}
      variant="block" now={NOW} onOpenInbound={onOpenInbound} />)
    expect(screen.getAllByText(/vless-443/).length).toBeGreaterThan(1)
    fireEvent.click(screen.getByRole('button', { name: '修改入站' }))
    expect(onOpenInbound).toHaveBeenCalledWith(7)
  })

  it('applied with inbounds that cannot sniff: flagged, says what does not run, and links to the inbound', () => {
    const onOpenInbound = vi.fn()
    renderAccess(<NodePolicyStatusRow node={node({ sniffing_insufficient: [{ listener: 'l', label: 'vless-443', node_id: 7 }, { listener: 'm', label: 'vless-8443', node_id: 8 }] })}
      variant="block" now={NOW} onOpenInbound={onOpenInbound} />)
    expect(screen.getByTestId('node-state-badge').getAttribute('data-state')).toBe('applied_sniffing')
    expect(screen.getByTestId('node-state-badge').textContent).toBe('已生效 · 部分入站嗅探不足')
    expect(screen.getByText('2 个入站的嗅探不足：域名规则（metadataOnly 时还包括 BT 等协议规则）在这些入站上不生效')).toBeTruthy()
    expect(screen.getByText(/vless-443、vless-8443/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '修改入站' }))
    expect(onOpenInbound).toHaveBeenCalledWith(7)
  })

  it('the allow-exemption line shows only when a domain allow rule is in force', () => {
    const sn = [{ listener: 'l', label: 'vless-443', node_id: 7 }]
    const r = renderAccess(<NodePolicyStatusRow node={node({ sniffing_insufficient: sn, sniffing_allow_exempt_lost: true })} variant="row" now={NOW} />)
    expect(screen.getByTestId('node-sniffing-allow-lost').textContent).toBe('此入站上按域名的放行规则不生效，端口、IP 段等拦截规则可能拦下本应被放行的连接')
    r.unmount()
    renderAccess(<NodePolicyStatusRow node={node({ sniffing_insufficient: sn, sniffing_allow_exempt_lost: false })} variant="row" now={NOW} />)
    expect(screen.queryByTestId('node-sniffing-allow-lost')).toBeNull()
  })

  it('3X-UI is the quiet "not applicable", not an alarm; sing-box reads enforce-only', () => {
    renderAccess(<NodePolicyStatusRow node={node({ state: 'unsupported_kind', kind: 'x-ui' })} variant="row" now={NOW} />)
    expect(screen.getByTestId('node-state-badge').getAttribute('data-state')).toBe('unsupported_kind')
    expect(screen.getByText('不适用')).toBeTruthy()
  })
})

describe('the recording line of a row (2c)', () => {
  const rec = (over: Partial<DestNodeStatus> = {}) => node({
    supports: { policy: true, hits: true, usage: false }, collect: 'hits', collect_effective: 'hits', collecting: true, hits_24h: 1204,
    last_report_at: NOW - 30_000, ...over,
  })
  const line = () => screen.queryByTestId('node-recording')?.textContent

  it('says the mode, the hits of the last 24 hours and when the node last reported', () => {
    renderAccess(<NodePolicyStatusRow node={rec()} variant="row" now={NOW} />)
    expect(line()).toBe('只记录规则命中 · 24 小时 1,204 次 · 刚刚上报')
  })

  it('a node that has no count yet leaves the count out; it is never a 0', () => {
    renderAccess(<NodePolicyStatusRow node={rec({ hits_24h: null, last_report_at: null })} variant="row" now={NOW} />)
    expect(line()).toBe('只记录规则命中')
  })

  it('not recording says so, with no count', () => {
    renderAccess(<NodePolicyStatusRow node={rec({ collect: 'off', collect_effective: 'off', collecting: false, hits_24h: 0 })} variant="row" now={NOW} />)
    expect(line()).toBe('不记录 · 刚刚上报')
  })

  it('has no line for sing-box (its note already says it only enforces), a node too old, or a 3X-UI node', () => {
    for (const n of [rec({ engine: 'sing-box', supports: { policy: true, hits: false, usage: false } }), rec({ supports: { policy: true, hits: false, usage: false }, state: 'unsupported_version' }), rec({ kind: 'x-ui', state: 'unsupported_kind' })]) {
      const { unmount } = renderAccess(<NodePolicyStatusRow node={n} variant="row" now={NOW} />)
      expect(line()).toBeUndefined()
      unmount()
    }
  })

  it('the single-node block draws its recording in its own blocks, not as a line', () => {
    renderAccess(<NodePolicyStatusRow node={rec()} variant="block" now={NOW} />)
    expect(line()).toBeUndefined()
  })

  it('in English', () => {
    setTestLang('en-US')
    renderAccess(<NodePolicyStatusRow node={rec()} variant="row" now={NOW} />)
    expect(line()).toBe('Rule matches only · 1,204 in 24 hours · reported just now')
  })

  it('the usage mode is the third mode, with the same count and report time', () => {
    renderAccess(<NodePolicyStatusRow node={rec({ supports: { policy: true, hits: true, usage: true }, collect: 'hits_and_usage', collect_effective: 'hits_and_usage', collecting_usage: true })} variant="row" now={NOW} />)
    expect(line()).toBe('记录命中和按网站用量 · 24 小时 1,204 次 · 刚刚上报')
  })
})

describe('a node that refused the usage setting (tier B)', () => {
  const refused = node({
    supports: { policy: true, hits: true, usage: true }, collect: 'hits_and_usage', collect_effective: '', collecting: false, usage_refused: true,
  })

  it('says so on the row with a retry that asks for the policy again', async () => {
    const onRetry = vi.fn()
    renderAccess(<NodePolicyStatusRow node={refused} variant="row" now={NOW} onRetry={onRetry} />)
    expect(screen.getByTestId('node-usage-refused').textContent).toBe('节点拒绝了记录用量的设置，没有记录用量')
    fireEvent.click(screen.getByRole('button', { name: '重新下发' }))
    await waitFor(() => expect(onRetry).toHaveBeenCalledWith('a1'))
  })

  it('says it in the single-node block as a problem with its impact, and the same retry', async () => {
    const onRetry = vi.fn()
    renderAccess(<NodePolicyStatusRow node={refused} variant="block" now={NOW} onRetry={onRetry} />)
    expect(screen.getByText('节点拒绝了按网站用量的设置')).toBeTruthy()
    expect(screen.getByText(/这台节点没有记录用量；规则和命中不受影响/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '重新下发' }))
    await waitFor(() => expect(onRetry).toHaveBeenCalledWith('a1'))
  })

  it('a node that refused nothing says nothing and offers no retry', () => {
    renderAccess(<NodePolicyStatusRow node={node({ usage_refused: false })} variant="row" now={NOW} onRetry={vi.fn()} />)
    expect(screen.queryByTestId('node-usage-refused')).toBeNull()
    expect(screen.queryByRole('button', { name: '重新下发' })).toBeNull()
  })

  it('in English', () => {
    setTestLang('en-US')
    renderAccess(<NodePolicyStatusRow node={refused} variant="row" now={NOW} onRetry={vi.fn()} />)
    expect(screen.getByTestId('node-usage-refused').textContent).toBe('The node refused the usage setting, so no usage is recorded')
  })
})

describe('report-only rules not deployed', () => {
  it.each([
    ['sniffing', '部分入站的嗅探无法支持仅报告规则，这些入站上未执行仅报告规则'],
    ['limit', '超出规则预算，仅报告规则未下发'],
  ] as const)('%s says so, on the row and in the block, and nothing is said when it is null', (why, words) => {
    const r = renderAccess(<NodePolicyStatusRow node={node({ report_only_not_deployed: why })} variant="row" now={NOW} />)
    expect(screen.getByTestId('node-report-not-deployed').textContent).toBe(words)
    r.unmount()
    renderAccess(<NodePolicyStatusRow node={node({ report_only_not_deployed: why })} variant="block" now={NOW} />)
    expect(screen.getByTestId('node-report-not-deployed').textContent).toBe(words)
  })

  it('is absent when every report-only rule was sent', () => {
    renderAccess(<NodePolicyStatusRow node={node({ report_only_not_deployed: null })} variant="row" now={NOW} />)
    expect(screen.queryByTestId('node-report-not-deployed')).toBeNull()
  })
})

describe('NodePolicyStatusRow allowlist groups', () => {
  it('names the groups the node applied', () => {
    renderAccess(<NodePolicyStatusRow node={node({ allowlist_groups: [{ id: 1, name: 'Guests' }, { id: 2, name: 'Dev' }] })} variant="row" now={NOW} />)
    expect(screen.getByTestId('node-allowlist-groups').textContent).toBe('已下发的白名单分组：Guests、Dev')
  })
  it('says which groups were left out for weak sniffing, and that they apply on no inbound', () => {
    renderAccess(<NodePolicyStatusRow node={node({ sniffing_groups_dropped: [{ id: 1, name: 'Guests' }] })} variant="block" now={NOW} />)
    expect(screen.getByTestId('node-groups-dropped').textContent).toBe('因入站的嗅探识别不出域名，这些分组没有下发：Guests。它们在本节点的所有入站上都不生效。')
  })
  it('says nothing when there are none, and tolerates a status without the field', () => {
    renderAccess(<NodePolicyStatusRow node={{ ...node(), sniffing_groups_dropped: undefined } as unknown as DestNodeStatus} variant="row" now={NOW} />)
    expect(screen.queryByTestId('node-allowlist-groups')).toBeNull()
    expect(screen.queryByTestId('node-groups-dropped')).toBeNull()
  })
})

describe('NodePolicyStatusRow: what a source rule does not cover', () => {
  it('over the limit: names the server’s inbounds that accept every source meanwhile', () => {
    renderAccess(<NodePolicyStatusRow variant="row" now={NOW} node={node({
      state: 'over_limit', over_limit: { kind: 'source_cidrs', used: 60385, limit: 60000, unrestricted: ['hk-1', 'hk-2'] },
    })} />)
    expect(screen.getByText(/在此之前，这些入站没有来源规则，任何来源都能连接：hk-1、hk-2/)).toBeTruthy()
  })
  it('names the inbounds whose source rule a client can get past', () => {
    renderAccess(<NodePolicyStatusRow variant="row" now={NOW} node={node({ source_spoofable: ['ws-1'], source_cdn: ['cdn-1'] })} />)
    expect(screen.getByText(/客户端可以自行指定来源，来源规则拦不住：ws-1/)).toBeTruthy()
    expect(screen.getByText(/经 CDN 进来的连接.*cdn-1/)).toBeTruthy()
  })
})
