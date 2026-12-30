// @vitest-environment jsdom
import { fireEvent, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import * as api from '@/api/accessControl'
import { confirmMock, renderAccess } from '@/test/accessControlHarness'
import SourceRulesSection, { isCidr, parseCidrLines } from './SourceRulesSection'

vi.mock('@/api/accessControl', async importOriginal => {
  const real = await importOriginal<typeof import('@/api/accessControl')>()
  const fns = Object.fromEntries(Object.keys(real).filter(k => typeof (real as Record<string, unknown>)[k] === 'function').map(k => [k, vi.fn()]))
  return { ...real, ...fns, destErrorOf: real.destErrorOf, isDestUnavailable: real.isDestUnavailable }
})

const rule = (over: Partial<api.DestSourceRule> = {}): api.DestSourceRule => ({ node_id: 4, mode: 'deny', countries: [], cidrs: [], state: 'off', updated_at: null, ...over })

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(api.getDestSourceRule).mockResolvedValue({ rule: rule(), native: true, geoip_available: true })
  vi.mocked(api.getDestSourceRules).mockResolvedValue({ items: [], geoip_available: true })
  vi.mocked(api.getDestPolicies).mockResolvedValue({ allow: [], block: [], observe: [], exemptions: { count: 0 }, allowlist_groups: [], hit_window_days: 7, budget: {} as api.DestBudget })
  vi.mocked(api.getDestStatus).mockResolvedValue({ nodes: [], policy_notes: {}, totals: {}, apply_eta_ms: 120_000 } as unknown as api.DestStatus)
})

describe('CIDR lines', () => {
  it('accepts IPv4 and IPv6 prefixes and reports the numbers of the bad lines', () => {
    expect(isCidr('203.0.113.0/24')).toBe(true)
    expect(isCidr('2001:db8::/32')).toBe(true)
    expect(isCidr('203.0.113.0/33')).toBe(false)
    expect(isCidr('300.0.0.0/8')).toBe(false)
    expect(isCidr('example.com')).toBe(false)
    expect(parseCidrLines('10.0.0.0/8\n\nnope\n 192.168.0.0/16 ')).toEqual({ cidrs: ['10.0.0.0/8', '192.168.0.0/16'], bad: [3] })
  })
})

describe('SourceRulesSection: Off / Report only / On', () => {
  it('offers the three states, with what each does, and Off is the quiet default of a new rule', async () => {
    renderAccess(<SourceRulesSection nodeId={4} />)
    const group = await screen.findByRole('radiogroup', { name: '状态' })
    expect(Array.from(group.querySelectorAll('[role="radio"]')).map(b => b.textContent)).toEqual(['关闭', '仅报告', '开启'])
    expect(group.querySelector('[aria-checked="true"]')?.textContent).toBe('关闭')
    expect(screen.getByText('不下发这条来源规则。')).toBeTruthy()
    fireEvent.click(screen.getByRole('radio', { name: '仅报告' }))
    expect(screen.getByText(/只记录它本应拒绝的连接/)).toBeTruthy()
    fireEvent.click(screen.getByRole('radio', { name: '开启' }))
    expect(screen.getByText(/它排在最前/)).toBeTruthy()
  })

  it('saves Report only as state report, and a first deployed rule asks first even so', async () => {
    vi.mocked(api.getDestSourceRule).mockResolvedValue({ rule: rule({ updated_at: 9, countries: ['CN'] }), native: true, geoip_available: true })
    vi.mocked(api.putDestSourceRule).mockResolvedValue({ rule: rule(), geoip_available: true })
    renderAccess(<SourceRulesSection nodeId={4} />)
    fireEvent.click(await screen.findByRole('radio', { name: '仅报告' }))
    fireEvent.click(screen.getByRole('button', { name: '保存来源规则' }))
    await waitFor(() => expect(confirmMock).toHaveBeenCalledWith(expect.objectContaining({ title: '启用第一条访问策略？' })))
    await waitFor(() => expect(api.putDestSourceRule).toHaveBeenCalledWith(4, { mode: 'deny', countries: ['CN'], cidrs: [], state: 'report', updated_at: 9 }))
  })

  it('a report-only rule elsewhere already counts as deployed: no first-publish confirmation', async () => {
    vi.mocked(api.getDestSourceRules).mockResolvedValue({ items: [rule({ node_id: 8, state: 'report', countries: ['RU'] })], geoip_available: true })
    vi.mocked(api.getDestSourceRule).mockResolvedValue({ rule: rule({ updated_at: 9, countries: ['CN'] }), native: true, geoip_available: true })
    vi.mocked(api.putDestSourceRule).mockResolvedValue({ rule: rule(), geoip_available: true })
    renderAccess(<SourceRulesSection nodeId={4} />)
    fireEvent.click(await screen.findByRole('radio', { name: '开启' }))
    fireEvent.click(screen.getByRole('button', { name: '保存来源规则' }))
    await waitFor(() => expect(api.putDestSourceRule).toHaveBeenCalled())
    expect(confirmMock).not.toHaveBeenCalled()
  })

  it('a stored report-only rule is shown as Report only, and moving it to Off is a change', async () => {
    const guard = { current: null as import('./SourceRulesSection').SourceDraftHandle | null }
    vi.mocked(api.getDestSourceRule).mockResolvedValue({ rule: rule({ updated_at: 3, state: 'report', countries: ['CN'] }), native: true, geoip_available: true })
    renderAccess(<SourceRulesSection nodeId={4} dirtyRef={guard} />)
    const group = await screen.findByRole('radiogroup', { name: '状态' })
    await waitFor(() => expect(group.querySelector('[aria-checked="true"]')?.textContent).toBe('仅报告'))
    expect(guard.current?.dirty()).toBe(false)
    fireEvent.click(screen.getByRole('radio', { name: '关闭' }))
    expect(guard.current?.dirty()).toBe(true)
  })
})

describe('SourceRulesSection', () => {
  it('renders nothing for an inbound that is not on a native node', async () => {
    vi.mocked(api.getDestSourceRule).mockResolvedValue({ rule: rule(), native: false, geoip_available: true })
    renderAccess(<SourceRulesSection nodeId={4} />)
    await waitFor(() => expect(api.getDestSourceRule).toHaveBeenCalled())
    expect(screen.queryByTestId('source-rules-section')).toBeNull()
  })

  it('says a country rule is not enforced when there is no GeoIP database', async () => {
    vi.mocked(api.getDestSourceRule).mockResolvedValue({ rule: rule(), native: true, geoip_available: false })
    renderAccess(<SourceRulesSection nodeId={4} />)
    expect(await screen.findByText('没有 GeoIP 库：国家规则不会执行')).toBeTruthy()
  })

  it('saves countries, cidrs and state with updated_at, after the first-publish confirmation, with a restart sentence beside it', async () => {
    vi.mocked(api.getDestSourceRule).mockResolvedValue({ rule: rule({ updated_at: 1234 }), native: true, geoip_available: true })
    vi.mocked(api.putDestSourceRule).mockResolvedValue({ rule: rule(), geoip_available: true })
    renderAccess(<SourceRulesSection nodeId={4} />)
    expect(await screen.findByText('保存后约 2 分钟内生效；这条规则若改变节点要执行的内容，节点会重启代理程序一次。')).toBeTruthy()
    const input = screen.getByRole('combobox', { name: '拒绝的国家或地区' })
    fireEvent.keyDown(input, { key: 'ArrowDown' })
    fireEvent.change(input, { target: { value: 'CN' } })
    fireEvent.click(await screen.findByRole('option', { name: /\(CN\)/ }))
    fireEvent.click(screen.getByRole('radio', { name: '开启' }))
    fireEvent.click(screen.getByRole('button', { name: '保存来源规则' }))
    await waitFor(() => expect(confirmMock).toHaveBeenCalledWith(expect.objectContaining({ title: '启用第一条访问策略？' })))
    await waitFor(() => expect(api.putDestSourceRule).toHaveBeenCalledWith(4, { mode: 'deny', countries: ['CN'], cidrs: [], state: 'on', updated_at: 1234 }))
  })

  it('refuses a bad CIDR line before sending it, by line number', async () => {
    renderAccess(<SourceRulesSection nodeId={4} />)
    const box = await screen.findByLabelText('拒绝的来源 IP 段（可选，每行一个）')
    fireEvent.change(box, { target: { value: '10.0.0.0/8\nnope' } })
    expect(screen.getByText('第 2 行不是有效的 IP 段')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '保存来源规则' }))
    expect(api.putDestSourceRule).not.toHaveBeenCalled()
  })

  it('explains a stale rule and reloads it', async () => {
    vi.mocked(api.putDestSourceRule).mockRejectedValue(Object.assign(new Error('x'), { isAxiosError: true, response: { status: 409, data: { code: 'dest_source_rule_stale' } } }))
    renderAccess(<SourceRulesSection nodeId={4} />)
    fireEvent.click(await screen.findByRole('radio', { name: '开启' }))
    fireEvent.click(screen.getByRole('button', { name: '保存来源规则' }))
    expect(await screen.findByText(/刚被其他人修改过，已重新载入/)).toBeTruthy()
    await waitFor(() => expect(vi.mocked(api.getDestSourceRule).mock.calls.length).toBeGreaterThan(1))
  })

  it('registers a dirty check that the node dialog asks before it closes', async () => {
    const guard = { current: null as import('./SourceRulesSection').SourceDraftHandle | null }
    vi.mocked(api.getDestSourceRule).mockResolvedValue({ rule: rule({ updated_at: 1 }), native: true, geoip_available: true })
    renderAccess(<SourceRulesSection nodeId={4} dirtyRef={guard} />)
    await screen.findByTestId('source-rules-section')
    expect(guard.current?.dirty()).toBe(false)
    fireEvent.click(screen.getByRole('radio', { name: '开启' }))
    expect(guard.current?.dirty()).toBe(true)
  })

  it('tells the host as the draft becomes unsaved and clean again', async () => {
    const seen: boolean[] = []
    vi.mocked(api.getDestSourceRule).mockResolvedValue({ rule: rule({ updated_at: 1 }), native: true, geoip_available: true })
    renderAccess(<SourceRulesSection nodeId={4} onDirtyChange={d => seen.push(d)} />)
    await screen.findByTestId('source-rules-section')
    fireEvent.click(screen.getByRole('radio', { name: '开启' }))
    fireEvent.click(screen.getByRole('radio', { name: '关闭' }))
    await waitFor(() => expect(seen.at(-1)).toBe(false))
    expect(seen).toContain(true)
  })
})

describe('SourceRulesSection: allow only', () => {
  const allow = (over: Partial<api.DestSourceRule> = {}) => rule({ mode: 'allow', state: 'on', countries: ['CN'], updated_at: 5, ...over })
  const show = (r: api.DestSourceRule, geoip = true) => {
    vi.mocked(api.getDestSourceRule).mockResolvedValue({ rule: r, native: true, geoip_available: geoip })
    vi.mocked(api.putDestSourceRule).mockResolvedValue({ rule: r, geoip_available: geoip })
    renderAccess(<SourceRulesSection nodeId={4} />)
  }

  it('turns a deny rule into an allow-only one: the labels follow the mode, and the mode is saved', async () => {
    show(rule({ countries: ['CN'], state: 'on', updated_at: 5 }))
    const group = await screen.findByRole('radiogroup', { name: '规则类型' })
    await waitFor(() => expect(group.querySelector('[aria-checked="true"]')?.textContent).toBe('拒绝这些来源'))
    expect(screen.getByRole('combobox', { name: '拒绝的国家或地区' })).toBeTruthy()
    fireEvent.click(screen.getByRole('radio', { name: '仅允许这些来源' }))
    expect(screen.getByRole('combobox', { name: '允许的国家或地区' })).toBeTruthy()
    expect(screen.getByLabelText('允许的来源 IP 段（可选，每行一个）')).toBeTruthy()
    expect(screen.getByText(/其他来源一律拒绝/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '保存来源规则' }))
    await waitFor(() => expect(api.putDestSourceRule).toHaveBeenCalledWith(4, { mode: 'allow', countries: ['CN'], cidrs: [], state: 'on', updated_at: 5 }))
  })

  it('shows a stored allow-only rule as one', async () => {
    show(allow())
    await waitFor(() => expect(screen.getByRole('radio', { name: '仅允许这些来源' }).getAttribute('aria-checked')).toBe('true'))
  })

  it('does not send an allow-only rule that lets nobody in, unless it is off', async () => {
    show(allow({ countries: [], state: 'off' }))
    fireEvent.click(await screen.findByRole('radio', { name: '开启' }))
    fireEvent.click(screen.getByRole('button', { name: '保存来源规则' }))
    expect(await screen.findByText('至少选择一个国家或地区，或填写一个 IP 段；否则没有人能连接')).toBeTruthy()
    expect(api.putDestSourceRule).not.toHaveBeenCalled()
  })

  it('says so when the rule would pass a limit of the whole policy, which belongs to no field of the card', async () => {
    vi.mocked(api.putDestSourceRule).mockRejectedValue(Object.assign(new Error('x'), { isAxiosError: true, response: { status: 400, data: { code: 'dest_policy_over_limit', field: 'source_cidrs', kind: 'source_cidrs', used: 80841, limit: 60000 } } }))
    vi.mocked(api.getDestSourceRule).mockResolvedValue({ rule: rule({ updated_at: 9, countries: ['CN'] }), native: true, geoip_available: true })
    renderAccess(<SourceRulesSection nodeId={4} />)
    fireEvent.click(await screen.findByRole('radio', { name: '仅报告' }))
    fireEvent.click(screen.getByRole('button', { name: '保存来源规则' }))
    expect((await screen.findByRole('alert')).textContent).toMatch(/\S/)
  })

  it('says why it cannot be turned on without a GeoIP database', async () => {
    show(allow({ state: 'off' }), false)
    vi.mocked(api.putDestSourceRule).mockRejectedValue(Object.assign(new Error('x'), { isAxiosError: true, response: { status: 503, data: { code: 'dest_geoip_unavailable' } } }))
    expect(await screen.findByText('没有 GeoIP 库：按国家的「仅允许」规则不能开启')).toBeTruthy()
    fireEvent.click(screen.getByRole('radio', { name: '开启' }))
    fireEvent.click(screen.getByRole('button', { name: '保存来源规则' }))
    expect(await screen.findByRole('alert')).toBeTruthy()
  })

  it.each([
    ['geoip_unavailable', '这条规则未执行，入站现在对所有来源开放：GeoIP 库不可用'],
    ['empty', '这条规则未执行，入站现在对所有来源开放：所选内容没有任何地址'],
    ['allows_all', '这条规则允许所有地址，不会拒绝任何连接'],
  ])('says that the inbound is open when the rule is not enforced (%s)', async (note, text) => {
    show(allow({ note }))
    expect(await screen.findByText(text)).toBeTruthy()
  })

  it('warns about an inbound whose source the client chooses, and one behind a CDN, without blocking the save', async () => {
    show(allow({ spoofable: ['ws-1'], cdn: ['cdn-1'] }))
    expect(await screen.findByText(/客户端可以自行指定来源：ws-1/)).toBeTruthy()
    expect(screen.getByText(/经 CDN 进来的连接.*cdn-1/)).toBeTruthy()
    fireEvent.click(screen.getByRole('radio', { name: '仅报告' }))
    expect((screen.getByRole('button', { name: '保存来源规则' }) as HTMLButtonElement).disabled).toBe(false)
  })
})
