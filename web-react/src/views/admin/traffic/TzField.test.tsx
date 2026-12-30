// @vitest-environment jsdom
import '@/test/initI18n'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { TzField } from './TzField'

// A short browser list: the real one has over 400 zones, which jsdom takes seconds to query by role.
vi.hoisted(() => {
  (Intl as unknown as { supportedValuesOf: () => string[] }).supportedValuesOf = () => ['America/Los_Angeles', 'Asia/Calcutta', 'Asia/Shanghai', 'Asia/Tokyo']
})

afterEach(cleanup)

const mount = (value = 'America/Los_Angeles') => {
  const onCommit = vi.fn()
  render(<TzField value={value} panelTz="America/Los_Angeles" onCommit={onCommit} />)
  return { onCommit, box: screen.getByRole('combobox') as HTMLInputElement }
}
const open = () => fireEvent.click(screen.getAllByRole('button')[0])
const names = () => screen.queryAllByRole('option').map(o => o.textContent)

// The field always holds a zone, so a list filtered by the text already in it would offer that zone alone.
describe('trend time zone', () => {
  it('opens on every zone, not only the one already chosen', async () => {
    const { box } = mount()
    expect(box.value).toBe('America/Los_Angeles')
    open()
    await waitFor(() => expect(names()).toEqual(expect.arrayContaining(['America/Los_Angeles', 'Asia/Shanghai', 'Asia/Tokyo'])))
  })

  it('commits a pick, and nothing while typing', async () => {
    const { onCommit, box } = mount()
    open()
    fireEvent.change(box, { target: { value: 'Tokyo' } })
    await waitFor(() => expect(names()).toEqual(['Asia/Tokyo']))
    expect(onCommit).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('option', { name: 'Asia/Tokyo' }))
    expect(onCommit).toHaveBeenCalledTimes(1)
    expect(onCommit).toHaveBeenCalledWith('Asia/Tokyo')
  })

  it('says so when the text matches no zone', async () => {
    const { onCommit, box } = mount()
    open()
    fireEvent.change(box, { target: { value: 'Mars/Olympus' } })
    expect(await screen.findByText(/timezone_unknown|未知时区|Unknown time zone/)).toBeTruthy()
    expect(onCommit).not.toHaveBeenCalled()
  })

  it('offers UTC and the current zone names the browser list leaves out', async () => {
    mount()
    open()
    await waitFor(() => expect(names()).toEqual(expect.arrayContaining(['UTC', 'Asia/Kolkata'])))
  })

  it('keeps a valid zone from a link that the browser does not list', async () => {
    const { box } = mount('US/Pacific')
    expect(box.value).toBe('US/Pacific')
    open()
    await waitFor(() => expect(names()).toContain('US/Pacific'))
  })

  it('commits the top match on Enter', async () => {
    const { onCommit, box } = mount()
    box.focus()
    open()
    // Without an inputType the combobox takes the change for autofill and highlights nothing.
    fireEvent.input(box, { target: { value: 'Asia/Tokyo' }, inputType: 'insertText' })
    await waitFor(() => expect(box.getAttribute('aria-activedescendant')).toBeTruthy())
    fireEvent.keyDown(box, { key: 'Enter' })
    await waitFor(() => expect(onCommit).toHaveBeenCalledWith('Asia/Tokyo'))
  })

  it('puts the zone back when the box is left empty, by deleting or by Escape', async () => {
    const { onCommit, box } = mount()
    box.focus()
    fireEvent.change(box, { target: { value: '' } })
    fireEvent.keyDown(box, { key: 'Escape' })
    fireEvent.keyDown(box, { key: 'Escape' })
    fireEvent.blur(box)
    await waitFor(() => expect(box.value).toBe('America/Los_Angeles'))
    expect(onCommit).not.toHaveBeenCalled()
  })

  it('flags a zone from a link that does not exist', () => {
    const { box } = mount('Mars/Olympus')
    expect(screen.getByRole('alert')).toBeTruthy()
    expect(box.getAttribute('aria-invalid')).toBe('true')
  })
})
