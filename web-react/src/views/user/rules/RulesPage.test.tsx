// @vitest-environment jsdom
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import enUser from '@/locales/en-US/user.json'
import zhUser from '@/locales/zh-CN/user.json'
import { api, mountMeRouted, rulesContext, serve, snack } from '../testHarness'
import RulesPage from './RulesPage'

const mount = (text: string, prof: Record<string, unknown> = {}, context: unknown = rulesContext) => {
  serve({ '/user/me/rules': { personal_rules: text }, '/user/me/rules/context': context }, prof)
  return mountMeRouted([{ path: '/user/me/rules', element: <RulesPage /> }], '/user/me/rules')
}
const textBox = () => screen.getByRole('textbox', { name: 'My personal rules' }) as HTMLTextAreaElement
const goText = async () => { fireEvent.click(await screen.findByRole('tab', { name: 'Text' })); return textBox() }
const goList = () => fireEvent.click(screen.getByRole('tab', { name: 'List' }))
const type = (value: string) => fireEvent.change(textBox(), { target: { value } })
const save = () => fireEvent.click(screen.getByRole('button', { name: 'Save' }))
// Opens a row's ⋮ menu the way the portal's other menu tests do.
const openMenu = (line: number) => {
  const trigger = screen.getByRole('button', { name: `More actions for line ${line}` })
  fireEvent.pointerDown(trigger, { button: 0, pointerType: 'mouse' })
  fireEvent.mouseDown(trigger, { button: 0 })
  fireEvent.click(trigger)
}
const requests = () => api.get.mock.calls.length + api.put.mock.calls.length + api.post.mock.calls.length

// What a person might have: a comment, blank lines, a quoted entry the list cannot read, CRLF line ends and no final newline.
const MIXED = "# mine\r\n\r\n- DOMAIN-SUFFIX,a.example,DIRECT\r\n- 'DOMAIN,quoted.example,DIRECT' # why\r\n\r\n- IP-CIDR,10.0.0.0/8,DIRECT,no-resolve"

describe('the rules page', () => {
  it('shows the rules as rows: what they match and where they go', async () => {
    mount(MIXED)
    expect(await screen.findByText('a.example')).toBeTruthy()
    expect(screen.getByText('Domain suffix')).toBeTruthy()
    expect(screen.getByText('10.0.0.0/8')).toBeTruthy()
    expect(screen.getByText('no-resolve')).toBeTruthy()
    // A comment is drawn, a line the list cannot read is drawn as it is and says so, blank lines are not drawn.
    expect(screen.getByText('# mine')).toBeTruthy()
    expect(screen.getByText("- 'DOMAIN,quoted.example,DIRECT' # why")).toBeTruthy()
    expect(screen.getByText('Line not recognised')).toBeTruthy()
    expect(document.querySelectorAll('li[data-line]')).toHaveLength(4)
  })

  it('goes List to Text to List without changing a byte, and an edit changes only the lines it names', async () => {
    mount(MIXED)
    await screen.findByText('a.example')
    // (A text area reports its value with line ends normalised, so CRLF is compared through what is sent to the server.)
    const lf = (s: string) => s.replace(/\r\n/g, '\n')
    expect((await goText()).value).toBe(lf(MIXED))
    goList()
    await screen.findByText('a.example')
    expect((await goText()).value).toBe(lf(MIXED))
    goList()
    // Moving the rule on line 3 down swaps it with the next row that is drawn (the quoted line); the rest keeps its exact text.
    fireEvent.click(await screen.findByRole('button', { name: 'Move line 3 down' }))
    await goText()
    goList()
    await goText()
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalledWith(
      '/user/me/rules',
      { personal_rules: "# mine\r\n\r\n- 'DOMAIN,quoted.example,DIRECT' # why\r\n- DOMAIN-SUFFIX,a.example,DIRECT\r\n\r\n- IP-CIDR,10.0.0.0/8,DIRECT,no-resolve" },
      { _skipErrorToast: true },
    ))
  })

  it('checks nothing while typing, and sends nothing until Save is clicked', async () => {
    mount('- DOMAIN,a.example,DIRECT')
    await goText()
    const before = requests()
    type('- IP-CIDR,10.0.0.0/99,DIRECT\n- MATCH,DIRECT')
    type('- IP-CIDR,10.0.0.0/99,DIRECT\n- MATCH,DIRECT\n- DOMAIN-REGEX,^a$,DIRECT')
    expect(screen.queryByTestId('rules-issues')).toBeNull()
    expect(requests()).toBe(before)
    save()
    expect(await screen.findByTestId('rules-issues')).toBeTruthy()
    // Changing the text again takes the findings away: they were about text that is no longer there.
    type('- IP-CIDR,10.0.0.0/8,DIRECT')
    expect(screen.queryByTestId('rules-issues')).toBeNull()
  })

  it('does not save a value that is wrong, and says which line', async () => {
    mount('- DOMAIN,a.example,DIRECT')
    await goText()
    type('- DOMAIN,a.example,DIRECT\n- IP-CIDR,10.0.0.0/99,DIRECT')
    save()
    const bar = await screen.findByTestId('rules-issues')
    expect(within(bar).getByText('Line 2')).toBeTruthy()
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(api.put).not.toHaveBeenCalled()
  })

  it('asks "Save anyway?" before saving a list with MATCH, and sends nothing if declined', async () => {
    mount('')
    await goText()
    type('  - MATCH,DIRECT \n')
    save()
    const ask = await screen.findByRole('alertdialog', { name: 'Save anyway?' })
    expect(api.put).not.toHaveBeenCalled()
    fireEvent.click(within(ask).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(api.put).not.toHaveBeenCalled()
    save()
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Save anyway' }))
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/user/me/rules', { personal_rules: '- MATCH,DIRECT' }, { _skipErrorToast: true }))
    expect(snack).toHaveBeenCalledWith('Saved', 'success')
  })

  it('saves information-only findings without asking, and keeps showing them', async () => {
    mount('')
    await goText()
    type('- DOMAIN-REGEX,^a$,DIRECT')
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/user/me/rules', { personal_rules: '- DOMAIN-REGEX,^a$,DIRECT' }, { _skipErrorToast: true }))
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(screen.getByTestId('rules-issues')).toBeTruthy()
    // What was saved is the new baseline: nothing left to save.
    await waitFor(() => expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true))
  })

  it('says it is the admin who turned editing off when the server answers 403', async () => {
    mount('x')
    api.put.mockRejectedValue({ response: { status: 403 } })
    await goText()
    type('- DOMAIN,a.example,DIRECT')
    save()
    await waitFor(() => expect(snack).toHaveBeenCalledWith('Personal rules editing is disabled by admin', 'error'))
    // The page now matches what the server said: read-only, nothing left to save.
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Save' })).toBeNull())
    expect((await goText()).readOnly).toBe(true)
  })

  it('shows the stored rules read-only, with no way to edit or save, when the admin turned self-service off', async () => {
    mount('- DOMAIN,a.example,DIRECT', { can_edit_personal_rules: false, has_personal_rules: true })
    expect(await screen.findByText('a.example')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Save' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Add rule' })).toBeNull()
    expect(screen.queryByRole('button', { name: /^Move line/ })).toBeNull()
    expect(screen.queryByRole('button', { name: /^Edit line/ })).toBeNull()
    expect(screen.queryByRole('button', { name: /^More actions/ })).toBeNull()
    expect(screen.getByText(/Personal rules editing is disabled|turned off|self-service/i)).toBeTruthy()
    expect((await goText()).readOnly).toBe(true)
  })

  it('opens the text view with a notice when a line is outside what the list can show', async () => {
    mount('- DOMAIN,a.example,DIRECT\n  continued: on')
    expect(await screen.findByText(/The list view cannot show some lines/)).toBeTruthy()
    expect(screen.getByRole('tab', { name: 'List' }).getAttribute('aria-disabled')).toBe('true')
    expect(textBox().value).toBe('- DOMAIN,a.example,DIRECT\n  continued: on')
    expect(screen.getByText(/Line 2:/)).toBeTruthy()
  })

  it('starts an empty list from a quick-add that opens the form already filled in', async () => {
    mount('')
    fireEvent.click(await screen.findByRole('button', { name: 'Send a site direct' }))
    const dialog = await screen.findByRole('dialog')
    expect((within(dialog).getByLabelText('Goes to') as HTMLSelectElement).value).toBe('DIRECT')
    fireEvent.change(within(dialog).getByLabelText('Match'), { target: { value: 'example.org' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Add' }))
    expect(await screen.findByText('example.org')).toBeTruthy()
    expect((await goText()).value).toBe('- DOMAIN-SUFFIX,example.org,DIRECT\n')
  })

  it('adds, edits, duplicates and deletes a rule from the list', async () => {
    mount('- DOMAIN-SUFFIX,a.example,Proxy\n')
    await screen.findByText('a.example')
    fireEvent.click(screen.getByRole('button', { name: 'Add rule' }))
    let dialog = await screen.findByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText('Match'), { target: { value: 'b.example' } })
    // The groups the list already uses are offered, so a typo does not quietly make a new one.
    expect((within(dialog).getByLabelText('Goes to') as HTMLSelectElement).textContent).toContain('Proxy')
    fireEvent.change(within(dialog).getByLabelText('Goes to'), { target: { value: 'Proxy' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Add' }))
    await screen.findByText('b.example')

    fireEvent.click(screen.getByRole('button', { name: 'Edit line 1' }))
    dialog = await screen.findByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText('Match'), { target: { value: 'c.example' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    await screen.findByText('c.example')

    openMenu(2)
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Duplicate' }))
    await waitFor(() => expect(screen.getAllByText('b.example')).toHaveLength(2))

    openMenu(3)
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete' }))
    await waitFor(() => expect(screen.getAllByText('b.example')).toHaveLength(1))
    expect((await goText()).value).toBe('- DOMAIN-SUFFIX,c.example,Proxy\n- DOMAIN-SUFFIX,b.example,Proxy\n')
  })

  it('locks editing while a save is in flight, and never loses what is typed meanwhile', async () => {
    mount('- DOMAIN,a.example,DIRECT\n- DOMAIN,b.example,DIRECT')
    let finish: () => void = () => {}
    api.put.mockImplementation(() => new Promise(resolve => { finish = () => resolve({ data: {} }) }))
    await screen.findByText('a.example')
    fireEvent.click(screen.getByRole('button', { name: 'Move line 2 up' }))
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalled())
    // The list's controls are off while the request runs.
    expect((screen.getByRole('button', { name: 'Add rule' }) as HTMLButtonElement).disabled).toBe(true)
    expect((screen.getByRole('button', { name: 'Move line 1 down' }) as HTMLButtonElement).disabled).toBe(true)
    expect((screen.getByRole('button', { name: 'Edit line 1' }) as HTMLButtonElement).disabled).toBe(true)
    const box = await goText()
    expect(box.disabled).toBe(true)
    // Even if a change got through, the success path keeps it and leaves the page dirty instead of overwriting it.
    fireEvent.change(box, { target: { value: '- DOMAIN,typed.example,DIRECT' } })
    finish()
    await waitFor(() => expect(snack).toHaveBeenCalledWith('Saved', 'success'))
    expect(textBox().value).toBe('- DOMAIN,typed.example,DIRECT')
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(false)
  })

  it('keeps the first line indent through a save, so the list stays a list', async () => {
    mount('\n  - DOMAIN,a.example,DIRECT\n  - DOMAIN,b.example,DIRECT\n\n')
    await screen.findByText('a.example')
    fireEvent.click(screen.getByRole('button', { name: 'Move line 3 up' }))
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalledWith('/user/me/rules', { personal_rules: '  - DOMAIN,b.example,DIRECT\n  - DOMAIN,a.example,DIRECT' }, { _skipErrorToast: true }))
    // Still readable as a list (no line was read as indented differently).
    expect(screen.getByRole('tab', { name: 'List' }).getAttribute('aria-disabled')).not.toBe('true')
    expect(document.querySelectorAll('li[data-line]').length).toBeGreaterThan(0)
  })

  it('moves keyboard focus with the line, so the next Enter moves the same line again', async () => {
    mount('- DOMAIN,a.example,X\n- DOMAIN,b.example,X\n- DOMAIN,c.example,X\n- DOMAIN,d.example,X')
    await screen.findByText('a.example')
    const press = (name: string) => { const b = screen.getByRole('button', { name }); b.focus(); fireEvent.click(b) }
    press('Move line 3 up')
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Move line 2 up' })))
    // At the first slot "up" is off, so focus goes to the other move button of that row.
    press('Move line 2 up')
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Move line 1 down' })))
    press('Move line 1 down')
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Move line 2 down' })))
    press('Move line 2 down')
    press('Move line 3 down')
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Move line 4 up' })))
  })

  it('after a 403 keeps the draft guarded and says plainly that it was not saved', async () => {
    const { router } = mount('- DOMAIN,a.example,DIRECT')
    api.put.mockRejectedValue({ response: { status: 403 } })
    await goText()
    type('- DOMAIN,b.example,DIRECT')
    save()
    expect(await screen.findByText(/was NOT saved/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Save' })).toBeNull()
    // Leaving would lose that text, so the page still asks first.
    void router.navigate('/user/me')
    expect(await screen.findByRole('alertdialog', { name: 'You have unsaved changes' })).toBeTruthy()
    expect(router.state.location.pathname).toBe('/user/me/rules')
  })

  it('does not leave a pending focus behind when a move changes nothing', async () => {
    mount('- DOMAIN,a.example,X\n- DOMAIN,a.example,X\n- DOMAIN,b.example,X')
    await screen.findAllByText('a.example')
    const down = screen.getByRole('button', { name: 'Move line 1 down' })
    down.focus()
    fireEvent.click(down)
    // Two equal lines swapped: the text is the same, so nothing is drawn again and nothing should wait to take focus later.
    openMenu(3)
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete' }))
    await waitFor(() => expect(screen.queryByText('b.example')).toBeNull())
    await new Promise(r => setTimeout(r, 50))
    expect(document.activeElement?.getAttribute('data-move')).toBeNull()
  })

  it('offers an example that does not end the list with MATCH, in both shipped languages', async () => {
    mount('')
    await goText()
    fireEvent.click(screen.getByRole('button', { name: 'Insert example rules' }))
    expect(textBox().value).toContain('DOMAIN-SUFFIX')
    // Personal rules come before the site rules in the default template, so a MATCH here would leave every site rule unreachable.
    for (const text of [textBox().value, enUser.rules.example, zhUser.rules.example]) expect(text).not.toMatch(/^\s*-?\s*['"]?MATCH\s*,/m)
  })
})

describe('the rules page with the subscription\'s context', () => {
  it('reads the context on open and offers its groups, never its lines, as targets', async () => {
    mount('', {}, { ...rulesContext, groups: ['Proxy', 'Media'], lines: ['Tokyo'] })
    fireEvent.click(await screen.findByRole('button', { name: 'Send a site through the proxy' }))
    const dialog = await screen.findByRole('dialog')
    const select = within(dialog).getByRole('combobox', { name: /Goes to/i }) as HTMLSelectElement
    const options = Array.from(select.options).map(o => o.value)
    expect(options).toEqual(expect.arrayContaining(['Proxy', 'Media', 'DIRECT']))
    expect(options).not.toContain('Tokyo')
    expect(select.value).toBe('Proxy')
    expect(api.get).toHaveBeenCalledWith('/user/me/rules/context', expect.anything())
  })

  it('builds the example from the first group, or sends it direct when there is none', async () => {
    mount('', {}, { ...rulesContext, groups: ['🚀 Fast'] })
    await goText()
    fireEvent.click(screen.getByRole('button', { name: 'Insert example rules' }))
    expect(textBox().value).toContain('openai.com,🚀 Fast')
    expect(textBox().value).not.toContain('节点选择')
  })

  it('does not put a group name into the example that the line format cannot hold', async () => {
    for (const name of ['A, B', 'Fast #1', 'say "hi"']) {
      const { unmount } = mount('', {}, { ...rulesContext, groups: [name] })
      await goText()
      fireEvent.click(screen.getByRole('button', { name: 'Insert example rules' }))
      expect(textBox().value).toContain('openai.com,DIRECT')
      expect(textBox().value).not.toContain(name)
      unmount()
    }
  })

  it('example without any group goes direct', async () => {
    mount('', {}, { ...rulesContext, groups: [] })
    await goText()
    fireEvent.click(screen.getByRole('button', { name: 'Insert example rules' }))
    expect(textBox().value).toContain('openai.com,DIRECT')
  })

  it('says at the top that changes will not take effect when the template does not use personal rules', async () => {
    mount('- DOMAIN,a.example,DIRECT', {}, { ...rulesContext, placement: 'absent' })
    expect(await screen.findByText(/does not use personal rules/)).toBeTruthy()
  })

  it('asks before saving a target that does not exist, suggesting the nearest group', async () => {
    mount('')
    await goText()
    type('- DOMAIN,a.example,Proxxy')
    save()
    const ask = await screen.findByRole('alertdialog', { name: 'Save anyway?' })
    expect(screen.getByText(/Did you mean "Proxy"\?/)).toBeTruthy()
    fireEvent.click(within(ask).getByRole('button', { name: 'Cancel' }))
    expect(api.put).not.toHaveBeenCalled()
  })

  it('notes a line used as a target and saves without asking', async () => {
    mount('')
    await goText()
    type('- DOMAIN,a.example,Tokyo')
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalled())
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(screen.getByText(/"Tokyo" is a line, not a proxy group/)).toBeTruthy()
  })

  it('shows what the server could not build, on the line it names, and keeps the text unsaved', async () => {
    mount('')
    api.put.mockRejectedValue({ response: { status: 400, data: { code: 'personal_rules_invalid', errors: [
      { client: 'mihomo', line: 2, code: 'not_string', message: 'x' }, { client: 'sing-box', line: 2, code: 'not_string', message: 'x' },
    ] } } })
    await goText()
    // Two blank lines are cut off the top before sending, so the server's line 2 is the draft's line 4.
    type('\n\n- DOMAIN,a.example,DIRECT\n- {a: b}')
    save()
    const bar = await screen.findByTestId('rules-issues')
    expect(within(bar).getByText('Line 4')).toBeTruthy()
    expect(within(bar).getByText(/Mihomo \/ sing-box/)).toBeTruthy()
    expect(snack).toHaveBeenCalledWith(enUser.rules.not_built, 'error')
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(false)
  })

  it('tells the person when to retry after a 429, from Retry-After', async () => {
    mount('')
    api.put.mockRejectedValue({ response: { status: 429, headers: { 'retry-after': '7' }, data: {} } })
    await goText()
    type('- DOMAIN,a.example,DIRECT')
    save()
    await waitFor(() => expect(snack).toHaveBeenCalledWith('Too many checks in a short time. Try again in 7 s.', 'warning'))
  })

  it('still works, with the text\'s own groups, when the context cannot be read, and says so on a 429', async () => {
    mount('', {}, Object.assign(new Error('429'), { response: { status: 429, headers: { 'retry-after': '4' } } }))
    await waitFor(() => expect(snack).toHaveBeenCalledWith('Too many checks in a short time. Try again in 4 s.', 'warning'))
    await goText()
    type('- DOMAIN,a.example,Whatever')
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalled())
    expect(screen.queryByRole('alertdialog')).toBeNull()
  })
})

const answer = (over: Record<string, unknown> = {}) => ({
  client_type: 'mihomo', personal_rules: 'included', probe: { host: 'a.example', network: 'tcp', port: 443 }, total_rules: 10, default_outbound: 'DIRECT',
  result: { state: 'matched', certain: true, source: 'personal', line: 2, rule: 'DOMAIN,a.example,DIRECT', target: 'DIRECT' },
  branches: [], branches_total: 0, also_matching: [], also_matching_total: 0, ...over,
})
const address = () => screen.getByLabelText('Address') as HTMLInputElement
const runTest = () => fireEvent.click(screen.getByRole('button', { name: 'Test' }))
const explainCalls = () => api.post.mock.calls.filter(c => c[0] === '/user/me/rules/explain')

describe('the "where does this go" test area', () => {
  it('asks only when Test is clicked, and sends the unsaved draft with the connection', async () => {
    mount('- DOMAIN,stored.example,DIRECT')
    api.post.mockResolvedValue({ data: answer() })
    await goText()
    type('- DOMAIN,a.example,DIRECT\n- DOMAIN,b.example,REJECT')
    fireEvent.change(address(), { target: { value: 'A.example' } })
    fireEvent.change(screen.getByLabelText('Port'), { target: { value: '8443' } })
    expect(explainCalls()).toHaveLength(0)
    runTest()
    await waitFor(() => expect(explainCalls()).toHaveLength(1))
    expect(explainCalls()[0][1]).toEqual({ personal_rules: '- DOMAIN,a.example,DIRECT\n- DOMAIN,b.example,REJECT', probe: { host: 'a.example', network: 'tcp', port: 8443 } })
    expect(await screen.findByText('DOMAIN,a.example,DIRECT', { selector: 'code' })).toBeTruthy()
    expect(screen.getByText(/Traffic is sent directly/)).toBeTruthy()
  })

  it('shows rule-set hits, which the user answer sends without a line number', async () => {
    mount('- DOMAIN,stored.example,DIRECT')
    // The answer a real panel gives: rule-set refs carry the set's name but no line.
    api.post.mockResolvedValue({ data: answer({
      also_matching: [{ source: 'rule_set', rule_set: 'Default Rules', rule: 'MATCH,Fish', target: 'Fish', status: 'unreachable' }],
      also_matching_total: 1,
      pass_skipped: [{ source: 'rule_set', rule_set: 'Default Rules', rule: 'DOMAIN,x,PASS', target: 'PASS' }],
    }) })
    fireEvent.change(await screen.findByLabelText('Address'), { target: { value: 'a.example' } })
    runTest()
    expect(await screen.findByText('MATCH,Fish', { selector: 'code' })).toBeTruthy()
    expect(screen.queryByText(/line undefined/i)).toBeNull()
  })

  it('does not call the server for an address that is not one, and says why', async () => {
    mount('')
    fireEvent.change(await screen.findByLabelText('Address'), { target: { value: 'https://a.example/x' } })
    runTest()
    expect(await screen.findByText(/Enter a domain or an IP address, without a URL/)).toBeTruthy()
    expect(explainCalls()).toHaveLength(0)
  })

  it('points a personal-rule hit at the person\'s own line, past the blank lines the save would cut', async () => {
    mount('')
    // The server numbers the trimmed text: its line 2 is the draft's line 4 (two blank lines on top).
    api.post.mockResolvedValue({ data: answer({ result: { state: 'matched', certain: true, source: 'personal', line: 2, rule: 'DOMAIN,b.example,DIRECT', target: 'DIRECT' } }) })
    await goText()
    type('\n\n- DOMAIN,a.example,DIRECT\n- DOMAIN,b.example,DIRECT')
    goList()
    fireEvent.change(await screen.findByLabelText('Address'), { target: { value: 'b.example' } })
    runTest()
    fireEvent.click(await screen.findByRole('button', { name: 'Go to line 4' }))
    expect(document.querySelector('li[data-line="3"]')!.className).toContain('ring-2')
  })

  it('moves a skipped PASS rule to the draft\'s own line as well', async () => {
    mount('')
    api.post.mockResolvedValue({ data: answer({ pass_skipped: [{ source: 'personal', line: 1, rule: 'DOMAIN,skip.example,PASS' }] }) })
    await goText()
    type('\n\n- DOMAIN,skip.example,PASS\n- DOMAIN,b.example,DIRECT')
    goList()
    fireEvent.change(await screen.findByLabelText('Address'), { target: { value: 'skip.example' } })
    runTest()
    const note = await screen.findByText(/target is PASS/)
    expect(note.textContent).toMatch(/\b3\b/)
    expect(note.textContent).not.toMatch(/\b1\b/)
  })

  it('answers with the retry time on a 429, and keeps working read-only', async () => {
    mount('- DOMAIN,a.example,DIRECT', { can_edit_personal_rules: false, has_personal_rules: true })
    api.post.mockRejectedValueOnce({ response: { status: 429, headers: { 'retry-after': '6' }, data: {} } })
    fireEvent.change(await screen.findByLabelText('Address'), { target: { value: 'a.example' } })
    expect(screen.queryByRole('button', { name: 'Save' })).toBeNull()
    runTest()
    await waitFor(() => expect(snack).toHaveBeenCalledWith('Too many checks in a short time. Try again in 6 s.', 'warning'))
    api.post.mockResolvedValue({ data: answer() })
    runTest()
    expect(await screen.findByText(/Traffic is sent directly/)).toBeTruthy()
    // What was asked is the stored text, since a read-only page has nothing else.
    expect(explainCalls()[1][1]).toMatchObject({ personal_rules: '- DOMAIN,a.example,DIRECT' })
  })

  it('says the answer is old once the draft or the address changes', async () => {
    mount('- DOMAIN,a.example,DIRECT')
    api.post.mockResolvedValue({ data: answer() })
    fireEvent.change(await screen.findByLabelText('Address'), { target: { value: 'a.example' } })
    runTest()
    await screen.findByText(/Traffic is sent directly/)
    expect(screen.queryByText(/changed since this answer/)).toBeNull()
    fireEvent.change(address(), { target: { value: 'c.example' } })
    expect(screen.getByText(/changed since this answer/)).toBeTruthy()
  })
})

describe('personal rules the subscription has dropped', () => {
  const lost = (over: Record<string, unknown> = {}) => ({ ...rulesContext, degraded: { all: false, lines: [{ line: 2, code: 'line_unavailable', client: 'mihomo' }, { line: 2, code: 'line_unavailable', client: 'sing-box' }], ...over } })

  it('says which line is no longer in the subscription, once however many clients dropped it, and reveals it on click', async () => {
    mount('- DOMAIN,a.example,DIRECT\n- DOMAIN,b.example,Gone', {}, lost())
    const note = await screen.findByTestId('rules-degraded')
    expect(within(note).getAllByRole('button')).toHaveLength(1)
    fireEvent.click(within(note).getByRole('button', { name: 'Line 2' }))
    expect(document.querySelector('li[data-line="1"]')!.className).toContain('ring-2')
    expect(note.textContent).toMatch(/not in your subscription/)
  })

  it('has a whole-set variant', async () => {
    mount('- a', {}, lost({ all: true, code: 'yaml', lines: [] }))
    expect((await screen.findByTestId('rules-degraded')).textContent).toMatch(/None of your personal rules/)
  })

  it('does not bring the notice back after a save moved the rules', async () => {
    mount('- DOMAIN,a.example,DIRECT\n- DOMAIN,b.example,Gone\n- DOMAIN,c.example,DIRECT', {}, lost())
    await screen.findByTestId('rules-degraded')
    await goText()
    type('- DOMAIN,a.example,DIRECT\n- DOMAIN,c.example,DIRECT')
    // Typing hides it (the numbers would describe text that is gone); saving must not bring the old ones back.
    expect(screen.queryByTestId('rules-degraded')).toBeNull()
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalled())
    await waitFor(() => expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true))
    expect(screen.queryByTestId('rules-degraded')).toBeNull()
  })

  it('ignores a context answer that was asked before a save and lands after it', async () => {
    serve({ '/user/me/rules': { personal_rules: '- DOMAIN,a.example,DIRECT\n- DOMAIN,b.example,Gone' }, '/user/me/rules/context': lost() })
    // The context request is held back; the rules themselves load at once.
    let release: (v: { data: unknown }) => void = () => {}
    const base = api.get.getMockImplementation()!
    api.get.mockImplementation(async (url: string, ...rest: unknown[]) => {
      if (url === '/user/me/rules/context') return new Promise(r => { release = r })
      return base(url, ...rest)
    })
    mountMeRouted([{ path: '/user/me/rules', element: <RulesPage /> }], '/user/me/rules')
    await goText()
    type('- DOMAIN,a.example,DIRECT')
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalled())
    await waitFor(() => expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true))
    release({ data: lost() })
    await new Promise(r => setTimeout(r, 20))
    expect(screen.queryByTestId('rules-degraded')).toBeNull()
  })

  it('refreshes the profile after a save, so the card notice clears', async () => {
    mount('- DOMAIN,a.example,DIRECT', {}, lost())
    await goText()
    type('- DOMAIN,c.example,DIRECT')
    save()
    await waitFor(() => expect(api.put).toHaveBeenCalled())
    await waitFor(() => expect(api.get.mock.calls.filter(c => c[0] === '/user/me').length).toBeGreaterThan(1))
  })

  it('counts the blank lines above the rules when it points at a line', async () => {
    mount('- DOMAIN,a.example,DIRECT\n- DOMAIN,b.example,Gone', {}, lost())
    await screen.findByTestId('rules-degraded')
    await goText()
    type('\n\n- DOMAIN,a.example,DIRECT\n- DOMAIN,b.example,Gone')
    goList()
    fireEvent.click(within(await screen.findByTestId('rules-degraded')).getByRole('button', { name: 'Line 2' }))
    expect(document.querySelector('li[data-line="3"]')!.className).toContain('ring-2')
  })

  it('says why when the whole set is left out: unreadable text, or a subscription that could not be built', async () => {
    mount('- a', {}, lost({ all: true, code: 'yaml', lines: [] }))
    expect((await screen.findByTestId('rules-degraded')).textContent).toMatch(/cannot be read/)
  })

  it('says it differently when the subscription could not be built with the rules', async () => {
    mount('- a', {}, lost({ all: true, code: 'render', lines: [] }))
    const note = (await screen.findByTestId('rules-degraded')).textContent ?? ''
    expect(note).toMatch(/could not be built/)
    expect(note).not.toMatch(/cannot be read/)
  })

  it('shows nothing when nothing was dropped', async () => {
    mount('- DOMAIN,a.example,DIRECT', {}, { ...rulesContext, degraded: null })
    await screen.findByText('a.example')
    expect(screen.queryByTestId('rules-degraded')).toBeNull()
  })

  it('has the same words in both languages', () => {
    for (const pack of [enUser, zhUser] as unknown as { rules: { degraded: Record<string, string> }, sub: Record<string, string> }[]) {
      for (const k of ['line', 'all', 'all_render', 'lines_title']) expect(pack.rules.degraded[k], k).toBeTruthy()
      for (const k of ['rules_degraded', 'rules_degraded_all', 'rules_degraded_open']) expect(pack.sub[k], k).toBeTruthy()
    }
  })
})
