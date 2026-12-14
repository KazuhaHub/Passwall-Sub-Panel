import { useState } from 'react'
import type { SubAddressFamily } from '@/api/types'
import { Field } from '@/components/form/Field'
import { NativeSelect } from '@/components/ui/native-select'
import { useMeT } from './useMeT'

const CHOICES = ['auto', 'v4', 'v6', 'both'] as const

/**
 * The person's own IP version preference for their subscription (ADR 0045). The first entry follows the default and,
 * when the server knows it, says what that default is for them right now; the other four are the choices. A save is
 * one request: the caller sends it and reads the profile again, and the select shows the saved value until then.
 */
export function AddressFamilyPicker({ value, fallback, onChange }: {
  value: SubAddressFamily | ''
  /** What following the default gives this person (group over global, never their own choice); '' when unknown. */
  fallback: SubAddressFamily | ''
  /** Saves the choice; rejects when it could not be saved. */
  onChange: (next: SubAddressFamily | '') => Promise<void>
}) {
  const { t } = useMeT()
  const [pending, setPending] = useState<SubAddressFamily | '' | null>(null)
  const label = (f: SubAddressFamily) => t(`sub.ip_version_${f}`)
  return (
    <Field label={t('sub.ip_version')} hint={t('sub.ip_version_hint')}>
      {fp => (
        <NativeSelect id={fp.id} aria-describedby={fp['aria-describedby']} value={pending ?? value} disabled={pending !== null}
          onChange={e => {
            const next = e.target.value as SubAddressFamily | ''
            setPending(next)
            void onChange(next).catch(() => { /* the caller worded the failure */ }).finally(() => setPending(null))
          }}>
          <option value="">{fallback ? t('sub.ip_version_default_current', { value: label(fallback) }) : t('sub.ip_version_default')}</option>
          {CHOICES.map(f => <option key={f} value={f}>{label(f)}</option>)}
        </NativeSelect>
      )}
    </Field>
  )
}
