// @vitest-environment jsdom
import type { ReactNode } from 'react'
import { act, renderHook } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { describe, expect, it, vi } from 'vitest'
import type { Server } from '@/api/servers'
import english from '@/locales/en-US/admin.json'
import chinese from '@/locales/zh-CN/admin.json'
import { useServerProbes } from './useServerProbes'

const testServer = vi.hoisted(() => vi.fn())
const snack = vi.hoisted(() => vi.fn())
vi.mock('@/api/servers', () => ({ testServer }))
vi.mock('@/i18n', () => ({ default: { t: (key: string) => key, language: 'en-US' } }))
vi.mock('@/components/feedback/toasts', () => ({ pushSnack: (message: string, severity?: string) => snack(message, severity) }))
// Unlike the page harness, this `t` keeps its interpolation values, which are what this test is about.
vi.mock('react-i18next', () => {
  const t = (key: string, values?: Record<string, unknown>) => values ? `${key} ${JSON.stringify(values)}` : key
  return { useTranslation: () => ({ t, i18n: { language: 'en-US' } }) }
})

const base: Server = {
  id: 1, name: 'server', panel_type: 'psp', url: '', panel_version: '',
  auth_method: 'token', has_api_token: true, has_password: false, insecure_https: false, capabilities: [],
}

const wrapper = ({ children }: { children: ReactNode }) =>
  <QueryClientProvider client={new QueryClient()}>{children}</QueryClientProvider>

async function testOnce(server: Server) {
  snack.mockClear()
  testServer.mockResolvedValue({ ok: true, inbound_count: 2 })
  const { result } = renderHook(() => useServerProbes([server], () => {}), { wrapper })
  await act(() => result.current.probeServer(server, true))
  return snack.mock.calls.at(-1)
}

describe('test connection success message', () => {
  // The message used to read "3X-UI has 2 inbound(s)" for every server, including Passwall Node and S-UI.
  it.each<[Server['panel_type'], string]>([
    ['psp', 'Passwall Node'],
    ['sui', 'S-UI'],
    ['3xui', '3X-UI'],
  ])('names a %s server as %s', async (panelType, label) => {
    const call = await testOnce({ ...base, panel_type: panelType })
    expect(call).toEqual([`admin:servers.toast.test_ok ${JSON.stringify({ type: label, count: 2 })}`, 'success'])
  })

  it('takes the server type from the call in both shipped languages', () => {
    for (const messages of [english, chinese]) {
      const text = messages.servers.toast.test_ok
      expect(text).toContain('{{type}}')
      expect(text).not.toContain('3X-UI')
    }
  })
})
