// @vitest-environment jsdom
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { api, copy, mountMe, mountMeRouted, profile, serve, snack } from './testHarness'
import MeView from './MeView'

const URL_ = profile.sub_url
const masked = `https://sub.example.test/${'•'.repeat(16)}`

describe('the subscription link is a secret', () => {
  it('is hidden by default, in the text and in the QR code', async () => {
    mountMe(<MeView />)
    await screen.findByText('Subscription URL')
    expect(screen.getByTestId('sub-url').textContent).toBe(masked)
    expect(document.body.textContent).not.toContain('secret-token')
    // Only a blurred decoy code is drawn until revealed, so the link is not in the page.
    expect(screen.getByTestId('qr-placeholder')).toBeTruthy()
  })

  it('shows the whole link and unblurs the QR code only when asked, and hides again on a reload', async () => {
    mountMe(<MeView />)
    await screen.findByText('Subscription URL')
    fireEvent.click(screen.getAllByRole('button', { name: 'Show' })[0])
    expect(screen.getByTestId('sub-url').textContent).toBe(URL_)
    expect(screen.queryByTestId('qr-placeholder')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Hide' }))
    expect(screen.getByTestId('sub-url').textContent).toBe(masked)
  })

  it('copies the real link without revealing it', async () => {
    mountMe(<MeView />)
    await screen.findByText('Subscription URL')
    fireEvent.click(screen.getByRole('button', { name: 'Copy Subscription URL' }))
    await waitFor(() => expect(copy).toHaveBeenCalledWith(URL_, { silent: true }))
    expect(screen.getByTestId('sub-url').textContent).toBe(masked)
  })

  it('never puts the link in the page address or a toast', async () => {
    mountMe(<MeView />)
    await screen.findByText('Subscription URL')
    fireEvent.click(screen.getByRole('button', { name: 'Copy Subscription URL' }))
    expect(window.location.href).not.toContain('secret-token')
    expect(snack).not.toHaveBeenCalledWith(expect.stringContaining('secret-token'), expect.anything())
  })
})

describe('personal rules', () => {
  // The editor is a page of its own now (views/user/rules/RulesPage.test.tsx); here only the door to it is tested.
  it('opens the rules page instead of a dialog', async () => {
    const { router } = mountMeRouted([{ path: '/user/me', element: <MeView /> }, { path: '/user/me/rules', element: <p>rules page</p> }])
    fireEvent.click(await screen.findByRole('button', { name: 'Personal rules' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/user/me/rules'))
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  // With self-service off there is nothing to do with an empty list, so the button is left out. Rules an administrator
  // wrote for the person still shape their subscription, so those stay visible, read-only.
  it('leaves the button out when self-service is off and there are no rules', async () => {
    serve({ '/user/me/rules': { personal_rules: '' } }, { can_edit_personal_rules: false, has_personal_rules: false })
    // Watched from the first render on, so a button drawn while the profile loads and removed after would fail here.
    let everShown = false
    const watch = new MutationObserver(() => { everShown ||= !!screen.queryByRole('button', { name: 'Personal rules' }) })
    watch.observe(document.body, { childList: true, subtree: true })
    mountMe(<MeView />)
    everShown ||= !!screen.queryByRole('button', { name: 'Personal rules' })
    await screen.findByText('Subscription URL')
    watch.disconnect()
    expect(everShown).toBe(false)
    expect(screen.queryByRole('button', { name: 'Personal rules' })).toBeNull()
  })

  it('keeps the button while self-service is on, even with no rules yet', async () => {
    serve({ '/user/me/rules': { personal_rules: '' } }, { can_edit_personal_rules: true, has_personal_rules: false })
    mountMe(<MeView />)
    expect(await screen.findByRole('button', { name: 'Personal rules' })).toBeTruthy()
  })

  it('keeps the button for rules an administrator wrote, with self-service off', async () => {
    serve({}, { can_edit_personal_rules: false, has_personal_rules: true })
    mountMe(<MeView />)
    expect(await screen.findByRole('button', { name: 'Personal rules' })).toBeTruthy()
  })
})

describe('personal rules dropped from the subscription', () => {
  it('says so on the subscription card, with a link to the rules page', async () => {
    serve({}, { can_edit_personal_rules: true, has_personal_rules: true, personal_rules_degraded: { all: false, lines: [2] } })
    const { router } = mountMeRouted([{ path: '/user/me', element: <MeView /> }, { path: '/user/me/rules', element: <p>rules page</p> }])
    const note = await screen.findByTestId('rules-degraded-note')
    expect(note.textContent).toMatch(/not in your subscription/)
    fireEvent.click(within(note).getByRole('button', { name: 'Review your rules' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/user/me/rules'))
  })

  it('stays quiet when nothing was dropped', async () => {
    serve({}, { can_edit_personal_rules: true, has_personal_rules: true, personal_rules_degraded: null })
    mountMe(<MeView />)
    await screen.findByText('Subscription URL')
    expect(screen.queryByTestId('rules-degraded-note')).toBeNull()
  })
})

describe('emergency access', () => {
  const emergency = { enabled: true, available: true, status: 'available', duration_hours: 24, max_count: 3, used_count: 0, remaining: 3, quota_bytes: 0, used_bytes: 0 }

  it('explains itself and asks the backend for a window with the same request as before', async () => {
    serve({}, { emergency_access: emergency })
    api.post.mockResolvedValue({ data: { used_count: 1, remaining: 2, max_count: 3, until: '2030-01-01T00:00:00Z' } })
    mountMe(<MeView />)
    await screen.findByText('After expiry or traffic limit exceeded, this can temporarily restore connection for 24 hour(s).')
    fireEvent.click(screen.getByRole('button', { name: 'Use emergency access' }))
    await waitFor(() => expect(api.post).toHaveBeenCalledWith('/user/me/emergency-access'))
  })

  it('lays out by the card\'s own width (container query), not the window\'s', async () => {
    serve({}, { emergency_access: emergency })
    mountMe(<MeView />)
    const card = await screen.findByTestId('emergency-access')
    expect(card.className).toContain('@container')
    const button = screen.getByRole('button', { name: 'Use emergency access' })
    expect(button.className).toContain('w-full')
    expect(button.className).toContain('@md:w-auto')
    expect(button.parentElement?.className).toContain('@md:flex-row')
    expect(button.parentElement?.className).not.toMatch(/(^|\s)sm:flex-row/)
  })

  it('is off, and says why, when no use is left', async () => {
    serve({}, { emergency_access: { ...emergency, available: false, remaining: 0, status: 'no_quota' } })
    mountMe(<MeView />)
    await screen.findByText('Emergency access has no remaining uses.')
    expect((screen.getByRole('button', { name: 'Use emergency access' }) as HTMLButtonElement).disabled).toBe(true)
  })
})

describe('the IP version preference', () => {
  const picker = () => screen.findByRole('combobox', { name: 'IP version' }) as Promise<HTMLSelectElement>

  it('says what following the default means for this person, and lists the four choices', async () => {
    serve({}, { sub_address_family: '', sub_address_family_effective: 'v6', sub_address_family_default: 'v6' })
    mountMe(<MeView />)
    const select = await picker()
    expect(select.value).toBe('')
    expect([...select.options].map(o => o.textContent)).toEqual(['Follow default (currently: IPv6 only)', "Node's main address", 'IPv4 only', 'IPv6 only', 'One entry for each'])
    expect(screen.getByText(/keeps its original entry/).textContent).toMatch(/next subscription update/)
  })

  it('names the default the person would get, not their own choice', async () => {
    serve({}, { sub_address_family: 'both', sub_address_family_effective: 'both', sub_address_family_default: 'v6' })
    mountMe(<MeView />)
    expect([...(await picker()).options][0].textContent).toBe('Follow default (currently: IPv6 only)')
  })

  it('leaves out the "currently" part when the effective value is unknown', async () => {
    serve({}, { sub_address_family: '', sub_address_family_effective: '', sub_address_family_default: '' })
    mountMe(<MeView />)
    expect([...(await picker()).options][0].textContent).toBe('Follow default')
  })

  it('shows the person\'s own choice', async () => {
    serve({}, { sub_address_family: 'v4', sub_address_family_effective: 'v4' })
    mountMe(<MeView />)
    expect((await picker()).value).toBe('v4')
  })

  it('saves a choice with the self-service endpoint, confirms it and reads the profile again', async () => {
    serve({}, { sub_address_family: '', sub_address_family_effective: 'auto' })
    mountMe(<MeView />)
    const select = await picker()
    const reads = () => api.get.mock.calls.filter(([u]) => u === '/user/me').length
    const before = reads()
    fireEvent.change(select, { target: { value: 'both' } })
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/user/me/sub-address-family', { sub_address_family: 'both' }, { _skipErrorToast: true }))
    await waitFor(() => expect(snack).toHaveBeenCalledWith('Saved', 'success'))
    await waitFor(() => expect(reads()).toBeGreaterThan(before))
  })

  it('still reports success when the profile read after the save fails, and only after that read is done', async () => {
    serve({}, { sub_address_family: '', sub_address_family_default: 'auto' })
    mountMe(<MeView />)
    const select = await picker()
    api.get.mockImplementation(async () => { throw new Error('offline') })
    fireEvent.change(select, { target: { value: 'v6' } })
    await waitFor(() => expect(snack).toHaveBeenCalledWith('Saved', 'success'))
    expect(snack).not.toHaveBeenCalledWith(expect.anything(), 'error')
  })

  it('says so when the save fails, and keeps showing the saved choice', async () => {
    serve({}, { sub_address_family: 'v4', sub_address_family_effective: 'v4' })
    api.put.mockRejectedValue({ response: { status: 500 } })
    mountMe(<MeView />)
    const select = await picker()
    fireEvent.change(select, { target: { value: 'v6' } })
    await waitFor(() => expect(snack).toHaveBeenCalledWith(expect.stringMatching(/could not be saved/i), 'error'))
    await waitFor(() => expect(select.value).toBe('v4'))
  })

  it('is not offered by a server that does not send the preference', async () => {
    mountMe(<MeView />)
    await screen.findByText('Subscription URL')
    expect(screen.queryByRole('combobox', { name: 'IP version' })).toBeNull()
  })
})
