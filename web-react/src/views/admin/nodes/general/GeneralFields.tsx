import { Field } from '@/components/form/Field'
import { TagsField } from '@/components/form/TagsField'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { OptionCombobox } from '@/components/OptionCombobox'
import { regionOptions as allRegions } from '@/utils/regions'
import type { PreviewHint } from '@/hooks/useDraftPreview'
import { validateHost, validateName } from '@/utils/validators'
import { useNodesT } from '../shared/useNodesT'
import { PreviewNote } from '../lines/fieldKit'
import type { AddressFamily, FamilyAddresses } from './familyAddress'

/** What the General tab and the create page's basics edit of a node. Tags are a list here, a comma text in the inbound form's state. */
export interface GeneralDraft {
  display_name: string
  server_address: string
  region: string
  tags: string[]
}

export type GeneralField = 'display_name' | 'server_address' | 'region'

export const GENERAL_ID: Record<GeneralField, string> = { display_name: 'node-name', server_address: 'node-address', region: 'node-region' }

/** The same rules the legacy editor and the wizard applied: a name up to 64, a host, a region up to 32. A key of the admin namespace, or '' when fine. */
export function generalProblems(d: GeneralDraft): Partial<Record<GeneralField, string>> {
  const out: Partial<Record<GeneralField, string>> = {}
  const name = validateName(d.display_name, { required: true, max: 64 }); if (name) out.display_name = name
  const host = validateHost(d.server_address, { required: true }); if (host) out.server_address = host
  const region = validateName(d.region, { required: true, max: 32 }); if (region) out.region = region
  return out
}

/** The region as the picker holds it: a code upper-cased, anything else trimmed, blank as nothing chosen. */
export function regionValue(r: string): string | null {
  const v = r.trim()
  return v === '' ? null : /^[A-Za-z]{2}$/.test(v) ? v.toUpperCase() : v
}

/** The regions nodes already use, most used first (ties alphabetical); blank values are skipped. */
export function regionOptionsOf(nodes: readonly { region?: string }[]): string[] {
  const count = new Map<string, number>()
  for (const n of nodes) { const r = n.region?.trim(); if (r) count.set(r, (count.get(r) ?? 0) + 1) }
  return [...count].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])).map(([r]) => r)
}

/**
 * The two optional IP-version addresses (ADR 0045). Absent on the create page, which does not set them.
 * `candidates` are what the node's server reported for its own interfaces, offered and never filled in on their own.
 */
export interface FamilyAddressProps {
  draft: FamilyAddresses
  patch: (p: Partial<FamilyAddresses>) => void
  /** A key of the admin namespace for a value that is wrong here, or the server's own refusal text. */
  error: (f: AddressFamily) => { message: string; refusal: boolean } | undefined
  blur: (f: AddressFamily) => void
  candidates: Record<AddressFamily, readonly string[]>
}

const FAMILIES: readonly AddressFamily[] = ['v4', 'v6']

function FamilyAddressFields({ family: p }: { family: FamilyAddressProps }) {
  const t = useNodesT()
  return (
    <div className="flex flex-col gap-1">
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
        {FAMILIES.map(f => {
          const key = f === 'v4' ? 'address_v4' : 'address_v6'
          const err = p.error(f)
          // A refusal that came back from the server is a message to read, not a reason Save stays off: editing the field clears it.
          return (
            <Field key={f} label={t(`nodes.field.${key}`)} error={err && (err.refusal ? err.message : t(err.message))} errorBlocksSave={err?.refusal ? false : undefined}>
              {fp => (
                <div className="flex flex-col gap-1.5">
                  <Input id={fp.id} aria-describedby={fp['aria-describedby']} aria-invalid={fp['aria-invalid']} inputMode="text" autoComplete="off" spellCheck={false}
                    className="font-mono" value={p.draft[key]} onChange={e => p.patch({ [key]: e.target.value })} onBlur={() => p.blur(f)} />
                  {p.candidates[f].length > 0 && (
                    <div data-testid={`address-candidates-${f}`} className="flex flex-wrap items-center gap-1 text-xs text-muted-foreground">
                      <span>{t('nodes.field.address_candidates')}</span>
                      {p.candidates[f].map(a => (
                        <Button key={a} type="button" variant="outline" size="xs" className="font-mono" onClick={() => p.patch({ [key]: a })}>{a}</Button>
                      ))}
                    </div>
                  )}
                </div>
              )}
            </Field>
          )
        })}
      </div>
      <p className="text-xs text-muted-foreground">{t('nodes.field.address_family_hint')}</p>
    </div>
  )
}

/**
 * Name, address, region and tags, with the groups that would receive the node (ADR 0041) under the last two.
 * Controlled by the caller; it knows nothing about saving, so the General tab and the create page share it.
 */
export function GeneralFields({ draft, patch, error, blur, tagOptions, regionOptions = [], visible, removed, family }: {
  draft: GeneralDraft
  patch: (p: Partial<GeneralDraft>) => void
  error: (f: GeneralField) => string | undefined
  blur: (f: GeneralField) => void
  tagOptions: readonly string[]
  /** Regions in use (ISO codes), listed first in the country picker. */
  regionOptions?: readonly string[]
  /** The groups that would see the node with these values; absent on the create page (nothing is saved yet to compare with). */
  visible?: PreviewHint
  removed?: string[]
  /** The IPv4 / IPv6 address fields, under the address; the create page leaves them out. */
  family?: FamilyAddressProps
}) {
  const t = useNodesT()
  const { i18n } = useTranslation()
  const set = patch
  const regions = useMemo(() => {
    const cur = regionValue(draft.region)
    const used = cur && !regionOptions.includes(cur) ? [...regionOptions, cur] : regionOptions
    return allRegions(used, i18n.resolvedLanguage ?? 'en')
  }, [regionOptions, draft.region, i18n.resolvedLanguage])
  return (
    <div className="flex flex-col gap-4">
      <Field label={t('nodes.field.display_name')} required hint={t('nodes.field.display_name_factor_hint', { placeholder: '{{ factor }}' })} error={error('display_name') && t(error('display_name')!)}>
        <Input id={GENERAL_ID.display_name} value={draft.display_name} maxLength={128} onChange={e => set({ display_name: e.target.value })} onBlur={() => blur('display_name')} />
      </Field>
      <Field label={t('nodes.field.server_address')} required error={error('server_address') && t(error('server_address')!)}>
        <Input id={GENERAL_ID.server_address} value={draft.server_address} onChange={e => set({ server_address: e.target.value })} onBlur={() => blur('server_address')} />
      </Field>
      {family && <FamilyAddressFields family={family} />}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-[18rem_minmax(0,1fr)]">
        <Field label={t('nodes.field.region')} required error={error('region') && t(error('region')!)}>
          <OptionCombobox id={GENERAL_ID.region} options={regions} value={regionValue(draft.region)}
            placeholder={t('nodes.field.region_search_placeholder')} emptyText={t('nodes.field.region_none')}
            onChange={region => { set({ region: region ?? '' }); blur('region') }} />
        </Field>
        <Field label={t('nodes.field.tags')}>
          {p => <TagsField id={p.id} aria-labelledby={p.labelId} value={draft.tags} suggestions={tagOptions} onChange={tags => set({ tags })} />}
        </Field>
      </div>
      {(visible || (removed?.length ?? 0) > 0) && (
        <div className="flex flex-col gap-1">
          <PreviewNote hint={visible} testId="node-groups" none={t('nodes.node_groups.none')} unknown={t('nodes.line_labels.visibility_unknown')}
            ready={groups => t('nodes.node_groups.visible', { groups: groups.join(t('nodes.line_labels.group_separator')) })} />
          {(removed?.length ?? 0) > 0 && (
            <p data-testid="node-groups-removed" className="text-xs text-destructive">{t('nodes.node_groups.removed', { groups: removed!.join(t('nodes.line_labels.group_separator')) })}</p>
          )}
        </div>
      )}
    </div>
  )
}
