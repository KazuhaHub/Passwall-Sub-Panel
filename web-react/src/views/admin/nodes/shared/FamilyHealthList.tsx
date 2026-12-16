import type { FamilyHealthEntry } from '@/api/types'
import { StatusDot } from '@/components/common/StatusDot'
import { familyLabel, familyStateKey, familyTone, sortFamilies } from '@/utils/familyHealth'
import { useNodesT } from './useNodesT'

/**
 * The direct line's IPv4 / IPv6 probe results (ADR 0045 section 5). Display-only: they never change the node's
 * own status and never withhold an entry. A version the panel host cannot reach is `not_probed`: neutral, with the
 * reason in words, never a failure.
 */
export function FamilyHealthList({ entries }: { entries: readonly FamilyHealthEntry[] }) {
  const t = useNodesT()
  return (
    <ul className="flex flex-col gap-1" data-testid="family-health">
      {sortFamilies(entries).map(e => {
        const key = familyStateKey(e.state)
        const word = t(`nodes.health.${key}`)
        return (
          <li key={e.family} data-family={e.family} data-state={key} className="min-w-0">
            <StatusDot tone={familyTone(e.state)} label={`${familyLabel(e.family)}: ${word}`}>
              <span className="font-medium">{familyLabel(e.family)}</span>
              <span>{word}</span>
              <span className="truncate text-muted-foreground">{e.address}</span>
            </StatusDot>
            {key === 'not_probed' && <p className="text-xs text-muted-foreground">{t('nodes.health.family_not_probed_hint')}</p>}
            {key !== 'not_probed' && e.detail ? <p className="break-words text-xs text-muted-foreground">{e.detail}</p> : null}
          </li>
        )
      })}
    </ul>
  )
}
