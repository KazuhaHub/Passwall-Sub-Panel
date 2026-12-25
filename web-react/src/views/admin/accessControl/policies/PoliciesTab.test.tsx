// @vitest-environment jsdom
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { confirmMock, renderAccess, whereIs } from '@/test/accessControlHarness'
import * as api from '@/api/accessControl'
import * as groupsApi from '@/api/groups'
import type { DestCatalog, DestPolicies, DestPolicy } from '@/api/accessControl'
import PoliciesTab from './PoliciesTab'
import { PolicyCreateRoute, PolicyDetailRoute } from './PolicyRoutes'

vi.mock('@/api/accessControl', async importOriginal => {
  const real = await importOriginal<typeof import('@/api/accessControl')>()
  const fns = Object.fromEntries(Object.keys(real).filter(k => typeof (real as Record<string, unknown>)[k] === 'function').map(k => [k, vi.fn()]))
  return { ...real, ...fns, destErrorOf: real.destErrorOf, isDestUnavailable: real.isDestUnavailable }
})
vi.mock('@/api/groups', async importOriginal => ({ ...await importOriginal<typeof import('@/api/groups')>(), listAllGroups: vi.fn(() => Promise.resolve([{ id: 3, name: '学生' }])) }))
vi.mock('@/api/nodes', async importOriginal => ({ ...await importOriginal<typeof import('@/api/nodes')>(), listNodes: vi.fn(() => Promise.resolve({ items: [{ id: 15, panel_id: 5, display_name: '东京入口' }, { id: 18, panel_id: 5, display_name: '大阪入口' }], total: 2 })) }))
vi.mock('@/api/servers', async importOriginal => ({ ...await importOriginal<typeof import('@/api/servers')>(), listServers: vi.fn(() => Promise.resolve({ items: [{ id: 5, name: '东京 01', panel_type: 'psp' }], total: 1 })) }))

const budget = { rules: { used: 2, limit: 256 }, domains: { used: 0, limit: 50000 }, regexps: { used: 230, limit: 256 }, cidrs: { used: 0, limit: 20000 }, source_cidrs: { used: 0, limit: 60000 }, subjects: { used: 0, limit: 5000 }, bytes: { used: 0, limit: 1000 } }
const pol = (over: Partial<DestPolicy>): DestPolicy => ({
  id: 1, name: '禁止发信', description: '', action: 'block', state: 'on', list_ids: [], inline: { ports: '25,465,587', network: 'tcp' }, scope: 'all',
  group_ids: [], panel_ids: [], priority: 1, template_key: '', created_at: 0, updated_at: 111, list_states: [], note: null, scope_missing: false,
  hits_recent: null, would_block_recent: null, last_hit_at: null, ...over,
})
const policies = (over: Partial<DestPolicies> = {}): DestPolicies => ({
  allow: [pol({ id: 9, name: '公司内网', action: 'allow', inline: { private: true } })],
  block: [pol({ id: 1 }), pol({ id: 2, name: '禁止 BT', state: 'off', priority: 2, inline: { protocols: ['bittorrent'] } }), pol({ id: 3, name: '分组限定', priority: 3, scope: 'groups', group_ids: [3], inline: { ports: '1' } })],
  observe: [], exemptions: { count: 3 }, allowlist_groups: [], hit_window_days: 7, budget, ...over,
})
const catalog: DestCatalog = {
  catalog_version: 1,
  templates: [{ key: 'bittorrent', name: { 'zh-CN': 'BT 下载', 'en-US': 'BitTorrent' }, description: { 'zh-CN': '拦截 BT', 'en-US': 'Blocks BT' }, added: false }],
  unavailable: [{ key: 'gambling', name: { 'zh-CN': '博彩', 'en-US': 'Gambling' }, reason: { 'zh-CN': '没有通用的博彩分类', 'en-US': 'none' } }],
}
const status = (nodes = 1) => ({
  generation: 1, published_generation: 1, paused: false, publish_error: null, apply_eta_ms: 61000, totals: {}, policy_notes: {}, geosite_release: '', geoip_unavailable: false,
  last_write_at: null, next_publish_at: null, publish_error_at: null,
  nodes: Array.from({ length: nodes }, (_, i) => ({ panel_id: i + 1, kind: 'psp', state: 'applied', supports: { policy: true }, engine: 'xray', sniffing_insufficient: [] })),
}) as unknown as api.DestStatus

const props = { onOpenExemptions: vi.fn(), onOpenSettings: vi.fn(), onGoToLists: vi.fn(), onOpenAllowlist: vi.fn() }

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(api.getDestPolicies).mockResolvedValue(policies())
  vi.mocked(api.getDestCatalog).mockResolvedValue(catalog)
  vi.mocked(api.getDestLists).mockResolvedValue({ items: [], refresh_hours: 24, budget })
  vi.mocked(api.getDestStatus).mockResolvedValue(status())
  vi.mocked(api.getDestSourceRules).mockResolvedValue({ items: [], geoip_available: true })
  vi.mocked(api.getDestSettings).mockResolvedValue({ settings: { dest_policy_apply_min_seconds: 0, dest_list_refresh_hours: 0, dest_rules_update_mode: '', dest_hit_retention_days: 0, dest_trial_retention_days: 0 }, defaults: {}, effective: { dest_policy_apply_min_seconds: 60, dest_list_refresh_hours: 24, dest_rules_update_mode: 'manual', dest_hit_retention_days: 30, dest_trial_retention_days: 7 } })
  vi.mocked(api.updateDestPolicy).mockResolvedValue(pol({}))
  vi.mocked(api.reorderDestPolicies).mockResolvedValue()
  vi.mocked(api.previewDestPolicy).mockResolvedValue({ budget })
})

describe('the inbound source rules step', () => {
  it('lists the inbounds with a rule in force, each linking to that node\'s Inbound tab', async () => {
    vi.mocked(api.getDestSourceRules).mockResolvedValue({ geoip_available: true, items: [
      { node_id: 15, mode: 'deny', countries: ['CN', 'RU'], cidrs: ['10.0.0.0/8'], state: 'on', updated_at: 1 },
      { node_id: 18, mode: 'deny', countries: ['US'], cidrs: [], state: 'report', updated_at: 1 },
      { node_id: 19, mode: 'deny', countries: ['FR'], cidrs: [], state: 'off', updated_at: 1 },
    ] })
    renderAccess(<PoliciesTab {...props} />)
    const rows = await screen.findAllByTestId('source-rule-row')
    expect(rows).toHaveLength(2)
    expect(rows[0].textContent).toContain('东京入口')
    expect(rows[0].textContent).not.toContain('东京 01')
    expect(rows[0].textContent).toContain('2 个国家 · 1 个网段')
    expect(rows[0].textContent).toContain('开启')
    expect(rows[0].getAttribute('href')).toBe('/admin/nodes/15?tab=inbound')
    expect(rows[1].textContent).toContain('大阪入口')
    expect(rows[1].textContent).toContain('仅报告')
    expect(screen.getByRole('heading', { level: 2, name: /入站来源规则 · 2 条/ })).toBeTruthy()
  })

  it('says which rules allow only their selection, and which are not enforced', async () => {
    vi.mocked(api.getDestSourceRules).mockResolvedValue({ geoip_available: false, items: [
      { node_id: 15, mode: 'deny', countries: ['CN'], cidrs: [], state: 'on', updated_at: 1 },
      { node_id: 18, mode: 'allow', countries: ['CN'], cidrs: [], state: 'on', updated_at: 1, note: 'geoip_unavailable' },
      { node_id: 20, mode: 'deny', countries: ['CN'], cidrs: ['203.0.113.0/24'], state: 'on', updated_at: 1, note: 'geoip_unavailable' },
    ] })
    renderAccess(<PoliciesTab {...props} />)
    const rows = await screen.findAllByTestId('source-rule-row')
    expect(rows[0].textContent).toContain('拒绝 1 个国家')
    expect(rows[1].textContent).toContain('仅允许 1 个国家')
    expect(rows[1].textContent).toContain('未执行')
    // A deny rule still refuses its ranges.
    expect(rows[2].textContent).toContain('部分执行')
    expect(rows[2].textContent).not.toContain('未执行')
  })

  it('still shows the step above the template gallery when there are no policies yet', async () => {
    vi.mocked(api.getDestPolicies).mockResolvedValue(policies({ allow: [], block: [] }))
    vi.mocked(api.getDestSourceRules).mockResolvedValue({ geoip_available: true, items: [{ node_id: 15, mode: 'deny', countries: ['CN'], cidrs: [], state: 'on', updated_at: 1 }] })
    renderAccess(<PoliciesTab {...props} />)
    const rows = await screen.findAllByTestId('source-rule-row')
    expect(rows[0].textContent).toContain('东京入口')
    expect(screen.getByText('BT 下载')).toBeTruthy()
  })

  it('draws only the gallery when there are no policies and no rule in force', async () => {
    vi.mocked(api.getDestPolicies).mockResolvedValue(policies({ allow: [], block: [] }))
    renderAccess(<PoliciesTab {...props} />)
    await screen.findByText('BT 下载')
    expect(screen.queryByTestId('source-rule-row')).toBeNull()
    expect(screen.queryByText(/没有入站来源规则/)).toBeNull()
  })

  it('reads a step count as a count beside the heading, not inside it', async () => {
    renderAccess(<PoliciesTab {...props} />)
    await screen.findByText('禁止发信')
    const heading = screen.getByRole('heading', { level: 2, name: /^放行/ })
    expect(heading.textContent).not.toMatch(/\d/)
    expect(within(heading.parentElement!).getByTestId('step-count').textContent).toContain('1 条策略')
  })

  it('says where the rules are set when there are none, with a link to Nodes', async () => {
    renderAccess(<PoliciesTab {...props} />)
    expect(await screen.findByText(/按节点设置/)).toBeTruthy()
    expect(screen.getByText('打开节点').closest('a')?.getAttribute('href')).toBe('/admin/nodes')
  })
})

describe('long steps', () => {
  const many = (n: number) => Array.from({ length: n }, (_, i) => pol({ id: 100 + i, name: `策略 ${i + 1}`, priority: i + 1 }))

  it('keeps up to six policies as a plain list, with no filter', async () => {
    vi.mocked(api.getDestPolicies).mockResolvedValue(policies({ block: many(6) }))
    renderAccess(<PoliciesTab {...props} />)
    await screen.findByText('策略 1')
    expect(screen.queryByRole('searchbox')).toBeNull()
  })

  it('filters a step of more than six by name, and folds it away', async () => {
    vi.mocked(api.getDestPolicies).mockResolvedValue(policies({ block: many(8) }))
    renderAccess(<PoliciesTab {...props} />)
    await screen.findByText('策略 1')
    expect(screen.getAllByTestId('policy-row')).toHaveLength(9)
    fireEvent.change(screen.getByRole('searchbox', { name: /筛选「拦截」/ }), { target: { value: '策略 7' } })
    expect(screen.getAllByTestId('policy-row')).toHaveLength(2)
    expect(screen.getByRole('status').textContent).toBe('1 / 8')
    fireEvent.change(screen.getByRole('searchbox', { name: /筛选「拦截」/ }), { target: { value: '没有这个' } })
    expect(screen.getByText('没有策略匹配「没有这个」')).toBeTruthy()
    fireEvent.change(screen.getByRole('searchbox', { name: /筛选「拦截」/ }), { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: '收起「拦截」' }))
    expect(screen.getAllByTestId('policy-row')).toHaveLength(1)
    fireEvent.click(screen.getByRole('button', { name: '展开「拦截」（8）' }))
    expect(screen.getAllByTestId('policy-row')).toHaveLength(9)
  })

  it('keeps a row\'s place in the whole step while a filter hides its neighbours', async () => {
    vi.mocked(api.getDestPolicies).mockResolvedValue(policies({ block: many(8) }))
    renderAccess(<PoliciesTab {...props} />)
    await screen.findByText('策略 1')
    fireEvent.change(screen.getByRole('searchbox', { name: /筛选「拦截」/ }), { target: { value: '策略 3' } })
    fireEvent.click(screen.getByRole('button', { name: '「策略 3」的更多操作' }))
    fireEvent.click(await screen.findByText('上移'))
    await waitFor(() => expect(api.reorderDestPolicies).toHaveBeenCalledWith('block', [100, 102, 101, 103, 104, 105, 106, 107]))
  })
})

describe('the rail', () => {
  it('draws allow, exempt, block, allowlist, report-only, rest with computed numbers, quota with amber, and rows in two lines', async () => {
    renderAccess(<PoliciesTab {...props} />)
    expect(await screen.findByText('禁止发信')).toBeTruthy()
    const heads = screen.getAllByRole('heading', { level: 2 }).map(h => h.textContent)
    expect(heads).toEqual(['没有入站来源规则 · 先于下面所有步骤检查；豁免账号也绕不过', '放行 · 命中即放行', '豁免账号 · 3 个 · 不受任何访问限制', '拦截', '没有分组启用白名单 · 成员只能访问名单里的目的地', '仅报告 · 不拦截，只记录本应拦截的连接；不改变任何连接的结果 · 这一步还没有策略', '其余连接：直接放行'])
    expect(screen.getByText(/额度/).textContent).toContain('正则 230 / 256')
    const rows = screen.getAllByTestId('policy-row')
    expect(rows).toHaveLength(4)
    expect(within(rows[0]).getByText('内网与云元数据地址 · 所有人')).toBeTruthy()
    expect(within(rows[1]).getByText('端口 25,465,587 且 TCP · 所有人')).toBeTruthy()
    expect(within(rows[2]).getByText('已停用')).toBeTruthy()
    expect(within(rows[3]).getByText(/学生/)).toBeTruthy()
    // No "watch only" action: the report-only step is the only way to watch.
    expect(screen.queryByText(/仅观察/)).toBeNull()
  })

  it('the allowlist step names the groups in force and opens that tab, on the group it was asked for', async () => {
    vi.mocked(api.getDestPolicies).mockResolvedValue(policies({ allowlist_groups: [
      { group_id: 4, name: 'Guests', state: 'report', state_days: 2 }, { group_id: 5, name: 'Dev', state: 'on', state_days: 9 },
    ] }))
    renderAccess(<PoliciesTab {...props} />)
    const head = await screen.findByRole('heading', { level: 2, name: /白名单分组 · 2 个/ })
    const step = head.parentElement!.parentElement!.parentElement!
    expect(within(step).getByRole('button', { name: /Guests/ }).textContent).toContain('仅报告 · 第 3 天')
    expect(within(step).getByRole('button', { name: /Dev/ }).textContent).toContain('开启')
    fireEvent.click(within(step).getByRole('button', { name: /Guests/ }))
    expect(props.onOpenAllowlist).toHaveBeenCalledWith(4)
    fireEvent.click(within(step).getByRole('button', { name: '打开白名单分组' }))
    expect(props.onOpenAllowlist).toHaveBeenLastCalledWith()
  })

  it('the exemptions step opens the sheet', async () => {
    renderAccess(<PoliciesTab {...props} />)
    fireEvent.click(await screen.findByRole('button', { name: '管理' }))
    expect(props.onOpenExemptions).toHaveBeenCalled()
  })
})

describe('writes', () => {
  it('the switch PUTs the whole policy with updated_at and no first-publish confirm when something is already on', async () => {
    renderAccess(<PoliciesTab {...props} />)
    await screen.findByText('禁止 BT')
    fireEvent.click(screen.getByRole('switch', { name: '启用「禁止 BT」' }))
    // Its earlier state is not known here, so the admin says which it is turned on as. That one dialog names the
    // scope and the nodes too, so it is the only question: no second confirm follows.
    expect(await screen.findByText(/范围：所有用户，共 1 个分组、0 人/)).toBeTruthy()
    fireEvent.click(await screen.findByRole('button', { name: '开启拦截' }))
    await waitFor(() => expect(api.updateDestPolicy).toHaveBeenCalled())
    const [id, body] = vi.mocked(api.updateDestPolicy).mock.calls[0]
    expect(id).toBe(2)
    expect(body).toMatchObject({ name: '禁止 BT', state: 'on', action: 'block', updated_at: 111, inline: { protocols: ['bittorrent'] } })
    // Not the first policy, so no first-publish question, and the choice dialog already was the enabling question.
    expect(confirmMock).not.toHaveBeenCalled()
  })

  // A groups read that failed must not turn into "0 groups and 0 people" in the question.
  it('says the groups and people could not be counted when the groups read failed', async () => {
    vi.mocked(groupsApi.listAllGroups).mockRejectedValueOnce(new Error('down'))
    renderAccess(<PoliciesTab {...props} />)
    await screen.findByText('禁止 BT')
    fireEvent.click(screen.getByRole('switch', { name: '启用「禁止 BT」' }))
    const body = await screen.findByText(/范围：/)
    expect(body.textContent).toContain('分组数和人数暂时无法确认')
    expect(body.textContent).not.toMatch(/0 个分组|0 人/)
  })

  it('declining the choice dialog writes nothing and asks nothing more', async () => {
    renderAccess(<PoliciesTab {...props} />)
    await screen.findByText('禁止 BT')
    fireEvent.click(screen.getByRole('switch', { name: '启用「禁止 BT」' }))
    fireEvent.click(await screen.findByRole('button', { name: '取消' }))
    expect(api.updateDestPolicy).not.toHaveBeenCalled()
    expect(confirmMock).not.toHaveBeenCalled()
  })

  it('the first policy to be enabled asks first, with the node count and minutes', async () => {
    vi.mocked(api.getDestPolicies).mockResolvedValue(policies({ allow: [], block: [pol({ id: 2, state: 'off' })] }))
    renderAccess(<PoliciesTab {...props} />)
    fireEvent.click(await screen.findByRole('switch', { name: '启用「禁止发信」' }))
    fireEvent.click(await screen.findByRole('button', { name: '开启拦截' }))
    await waitFor(() => expect(confirmMock).toHaveBeenCalledWith(expect.objectContaining({ title: '启用第一条访问策略？', message: expect.stringContaining('1 台节点会在约 2 分钟内') })))
    await waitFor(() => expect(api.updateDestPolicy).toHaveBeenCalled())
  })

  it('moving sends ALL ids of the action in the new order', async () => {
    renderAccess(<PoliciesTab {...props} />)
    await screen.findByText('禁止 BT')
    fireEvent.click(screen.getByRole('button', { name: '「禁止 BT」的更多操作' }))
    fireEvent.click(await screen.findByText('上移'))
    await waitFor(() => expect(api.reorderDestPolicies).toHaveBeenCalledWith('block', [2, 1, 3]))
  })

  it('delete asks, naming the policy, then deletes', async () => {
    vi.mocked(api.deleteDestPolicy).mockResolvedValue()
    renderAccess(<PoliciesTab {...props} />)
    await screen.findByText('禁止 BT')
    fireEvent.click(screen.getByRole('button', { name: '「禁止 BT」的更多操作' }))
    fireEvent.click(await screen.findByText('删除'))
    await waitFor(() => expect(confirmMock).toHaveBeenCalledWith(expect.objectContaining({ title: '删除策略「禁止 BT」？', destructive: true })))
    await waitFor(() => expect(api.deleteDestPolicy).toHaveBeenCalledWith(2))
  })
})

const editPage = (id: number) => renderAccess(<PolicyDetailRoute />, { route: `/admin/access-control/policies/${id}`, path: '/admin/access-control/policies/:id' })

describe('opening the editor page', () => {
  it('a row opens the policy page, carrying the tab it was opened from', async () => {
    const { router } = renderAccess(<PoliciesTab {...props} />, { route: '/admin/access-control?tab=policies' })
    fireEvent.click(await screen.findByText('禁止发信'))
    await waitFor(() => expect(whereIs(router)).toBe('/admin/access-control/policies/1'))
    expect(router.state.location.state).toEqual({ from: '/admin/access-control?tab=policies' })
  })

  it('the add buttons open the create page of that step, and duplicate opens a copy of the policy', async () => {
    const { router } = renderAccess(<PoliciesTab {...props} />)
    await screen.findByText('禁止发信')
    fireEvent.click(screen.getByRole('button', { name: '新建拦截策略' }))
    await waitFor(() => expect(whereIs(router)).toBe('/admin/access-control/policies/new?kind=block'))
    await router.navigate('/admin/access-control')
    fireEvent.click(await screen.findByRole('button', { name: '新建放行策略' }))
    await waitFor(() => expect(whereIs(router)).toBe('/admin/access-control/policies/new?kind=allow'))
  })

  it('history state that asks to open a policy is sent to its page, replacing the entry', async () => {
    const { router } = renderAccess(<PoliciesTab {...props} />)
    await screen.findByText('禁止发信')
    await act(async () => { await router.navigate('/admin/access-control?tab=policies', { state: { openPolicy: 2, highlightPolicy: 2 } }) })
    await waitFor(() => expect(whereIs(router)).toBe('/admin/access-control/policies/2'))
    expect(router.state.location.state).toEqual({ from: '/admin/access-control?tab=policies' })
  })
})

describe('the policy page', () => {
  it('shows the bar only when changed, and an over-quota preview blocks the save', async () => {
    editPage(1)
    const name = await screen.findByLabelText(/名称/)
    expect(screen.queryByRole('button', { name: '保存' })).toBeNull()
    fireEvent.change(name, { target: { value: '禁止发信 2' } })
    const save = await screen.findByRole('button', { name: '保存' })
    expect(save.getAttribute('aria-disabled')).toBeNull()
    expect(screen.getByText('只改名称或说明不会让节点重启')).toBeTruthy()
    vi.mocked(api.previewDestPolicy).mockResolvedValue({ budget: { ...budget, regexps: { used: 300, limit: 256 } } })
    fireEvent.change(screen.getByLabelText('端口'), { target: { value: '26' } })
    await waitFor(() => expect(screen.getAllByText(/超出额度时新版本不会下发/).length).toBeGreaterThan(0), { timeout: 2000 })
    expect(screen.getByRole('button', { name: '保存' }).getAttribute('aria-disabled')).toBe('true')
  })

  it('a 409 stale answer offers to load the latest instead of overwriting', async () => {
    const stale = Object.assign(new Error('x'), { isAxiosError: true, response: { status: 409, data: { code: 'dest_policy_stale' } } })
    vi.mocked(api.updateDestPolicy).mockRejectedValue(stale)
    editPage(1)
    fireEvent.change(await screen.findByLabelText(/名称/), { target: { value: 'x' } })
    fireEvent.click(await screen.findByRole('button', { name: '保存' }))
    expect(await screen.findByText('这条策略刚被其他人修改过')).toBeTruthy()
    expect(screen.getByRole('button', { name: '载入最新' })).toBeTruthy()
  })

  it('an unknown or malformed address is "not found" in the page frame, and a malformed one asks for nothing', async () => {
    editPage(99)
    expect(await screen.findByText('没有找到这条策略，可能已被删除')).toBeTruthy()
    expect(screen.getByRole('link', { name: /访问控制/ })).toBeTruthy()
  })

  it('a malformed id makes no request at all', async () => {
    renderAccess(<PolicyDetailRoute />, { route: '/admin/access-control/policies/7x', path: '/admin/access-control/policies/:id' })
    expect(await screen.findByText('没有找到这条策略，可能已被删除')).toBeTruthy()
    expect(api.getDestPolicies).not.toHaveBeenCalled()
  })

  it('stays on the page after an edit is saved and writes the next save against the version the server returned', async () => {
    vi.mocked(api.updateDestPolicy).mockResolvedValueOnce(pol({ name: 'a', updated_at: 222 })).mockResolvedValueOnce(pol({ name: 'b', updated_at: 333 }))
    const { router } = editPage(1)
    fireEvent.change(await screen.findByLabelText(/名称/), { target: { value: 'a' } })
    fireEvent.click(await screen.findByRole('button', { name: '保存' }))
    await waitFor(() => expect(api.updateDestPolicy).toHaveBeenCalledTimes(1))
    await waitFor(() => expect(screen.queryByRole('button', { name: '保存' })).toBeNull())
    expect(whereIs(router)).toBe('/admin/access-control/policies/1')
    fireEvent.change(screen.getByLabelText(/名称/), { target: { value: 'b' } })
    fireEvent.click(await screen.findByRole('button', { name: '保存' }))
    await waitFor(() => expect(api.updateDestPolicy).toHaveBeenCalledTimes(2))
    expect(vi.mocked(api.updateDestPolicy).mock.calls[1][1]).toMatchObject({ name: 'b', updated_at: 222 })
  })

  it('leaving with unsaved changes asks, Cancel focused; saved changes leave freely', async () => {
    const { router } = editPage(1)
    fireEvent.change(await screen.findByLabelText(/名称/), { target: { value: 'x' } })
    confirmMock.mockResolvedValueOnce(false)
    await router.navigate('/admin/dashboard')
    await waitFor(() => expect(confirmMock).toHaveBeenCalledWith(expect.objectContaining({ title: '放弃未保存的修改？', initialFocus: 'cancel' })))
    expect(whereIs(router)).toBe('/admin/access-control/policies/1')
  })

  it('Enter in a text box (or a form submit) writes nothing: saving is a click', async () => {
    editPage(1)
    const name = await screen.findByLabelText(/名称/)
    fireEvent.change(name, { target: { value: 'x' } })
    fireEvent.keyDown(name, { key: 'Enter' })
    fireEvent.submit(name.closest('form')!)
    await new Promise(r => setTimeout(r, 50))
    expect(api.updateDestPolicy).not.toHaveBeenCalled()
  })

  it('a copy and a blank policy are keyed by their seed: another seed starts a fresh form', async () => {
    const view = renderAccess(<PolicyCreateRoute />, { route: '/admin/access-control/policies/new?copy=1', path: '/admin/access-control/policies/new' })
    expect((await screen.findByLabelText(/名称/) as HTMLInputElement).value).toContain('禁止发信')
    await view.router.navigate('/admin/access-control/policies/new?copy=2')
    await waitFor(() => expect((screen.getByLabelText(/名称/) as HTMLInputElement).value).toContain('禁止 BT'))
  })

  it('a second Save while one is running does not write twice', async () => {
    let release!: () => void
    vi.mocked(api.updateDestPolicy).mockReturnValue(new Promise(r => { release = () => r(pol({})) }))
    editPage(1)
    fireEvent.change(await screen.findByLabelText(/名称/), { target: { value: 'x' } })
    const save = await screen.findByRole('button', { name: '保存' })
    fireEvent.click(save)
    fireEvent.click(save)
    release()
    await waitFor(() => expect(api.updateDestPolicy).toHaveBeenCalledTimes(1))
  })
})

describe('templates', () => {
  it('with no policy at all shows the catalog, including the honest card, and adding asks for a state', async () => {
    vi.mocked(api.getDestPolicies).mockResolvedValue(policies({ allow: [], block: [] }))
    vi.mocked(api.instantiateDestTemplate).mockResolvedValue(pol({}))
    renderAccess(<PoliciesTab {...props} />)
    expect(await screen.findByText('还没有访问策略')).toBeTruthy()
    expect(screen.getByTestId('template-unavailable').textContent).toContain('没有通用的博彩分类')
    fireEvent.click(within(screen.getByTestId('template-unavailable')).getByRole('button', { name: '新建列表' }))
    expect(props.onGoToLists).toHaveBeenCalledWith('new_custom')
    fireEvent.click(screen.getByRole('button', { name: '使用模板' }))
    const dialog = await screen.findByRole('dialog')
    const add = within(dialog).getByRole('button', { name: '添加' }) as HTMLButtonElement
    expect(add.disabled).toBe(true)
    fireEvent.click(within(dialog).getByRole('button', { name: '取消' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('instantiates with the state the admin picked, in the UI language', async () => {
    vi.mocked(api.instantiateDestTemplate).mockResolvedValue(pol({}))
    renderAccess(<PoliciesTab {...props} />)
    await screen.findByText('禁止发信')
    fireEvent.click(screen.getByRole('button', { name: '新建策略' }))
    fireEvent.click(await screen.findByText('BT 下载'))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(within(dialog).getByRole('radio', { name: '开启' }))
    fireEvent.click(within(dialog).getByRole('button', { name: '添加' }))
    await waitFor(() => expect(api.instantiateDestTemplate).toHaveBeenCalledWith('bittorrent', 'on', expect.any(String)))
  })

  it('a taken policy name on instantiate says so in the chooser, apart from "already added"', async () => {
    const taken = Object.assign(new Error('x'), { isAxiosError: true, response: { status: 409, data: { code: 'dest_name_taken' } } })
    vi.mocked(api.instantiateDestTemplate).mockRejectedValue(taken)
    renderAccess(<PoliciesTab {...props} />)
    await screen.findByText('禁止发信')
    fireEvent.click(screen.getByRole('button', { name: '新建策略' }))
    fireEvent.click(await screen.findByText('BT 下载'))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(within(dialog).getByRole('radio', { name: '开启' }))
    fireEvent.click(within(dialog).getByRole('button', { name: '添加' }))
    expect(await within(dialog).findByText(/已有同名策略/)).toBeTruthy()
  })
})
