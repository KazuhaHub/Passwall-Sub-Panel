// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import '@/test/initI18n'
import { RuleEditDialog } from './RuleEditDialog'

afterEach(cleanup)

const choices = { groups: ['Proxy'], rematch: [] }
const initial = { type: 'DOMAIN-SUFFIX', value: '', options: [] }

describe('RuleEditDialog', () => {
  it('without a target is the form it always was: no target field, an answer with no target', () => {
    const onSubmit = vi.fn()
    render(<RuleEditDialog mode="add" groupName="Streaming" initial={initial} onSubmit={onSubmit} onClose={() => {}} />)
    expect(screen.getByText('Add a rule to Streaming')).toBeTruthy()
    expect(screen.queryByLabelText('Goes to')).toBeNull()
    fireEvent.change(screen.getByLabelText('Match'), { target: { value: ' a.example ' } })
    fireEvent.click(screen.getByRole('button', { name: 'Add' }))
    expect(onSubmit).toHaveBeenCalledWith({ type: 'DOMAIN-SUFFIX', value: 'a.example', options: [] })
    expect(Object.keys(onSubmit.mock.calls[0][0])).not.toContain('target')
  })

  it('with a target asks where the rule goes, and answers with the choice', () => {
    const onSubmit = vi.fn()
    render(<RuleEditDialog mode="add" initial={initial} target={{ value: 'DIRECT', choices }} onSubmit={onSubmit} onClose={() => {}} />)
    expect(screen.getByText('Add rule')).toBeTruthy()
    expect((screen.getByLabelText('Goes to') as HTMLSelectElement).value).toBe('DIRECT')
    fireEvent.change(screen.getByLabelText('Match'), { target: { value: 'a.example' } })
    fireEvent.change(screen.getByLabelText('Goes to'), { target: { value: 'Proxy' } })
    fireEvent.click(screen.getByRole('button', { name: 'Add' }))
    expect(onSubmit).toHaveBeenCalledWith({ type: 'DOMAIN-SUFFIX', value: 'a.example', options: [], target: 'Proxy' })
  })

  it('cannot be confirmed while the target holds nothing usable', () => {
    const onSubmit = vi.fn()
    render(<RuleEditDialog mode="add" initial={initial} target={{ value: '', choices }} onSubmit={onSubmit} onClose={() => {}} />)
    fireEvent.change(screen.getByLabelText('Match'), { target: { value: 'a.example' } })
    expect((screen.getByRole('button', { name: 'Add' }) as HTMLButtonElement).disabled).toBe(true)
    fireEvent.change(screen.getByLabelText('Goes to'), { target: { value: 'REJECT' } })
    expect((screen.getByRole('button', { name: 'Add' }) as HTMLButtonElement).disabled).toBe(false)
  })
})
