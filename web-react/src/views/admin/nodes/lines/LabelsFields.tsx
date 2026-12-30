import { Field } from '@/components/form/Field'
import { TagsField } from '@/components/form/TagsField'
import { Input } from '@/components/ui/input'
import { Badge } from '@/components/ui/badge'
import { Switch } from '@/components/ui/switch'
import type { Node } from '@/api/types'
import { GroupAccess } from '../../access/AccessCheck'
import { nodeLabels } from '../../access/rules'
import { useNodesT } from '../shared/useNodesT'
import { ID, type FieldsProps } from './fieldKit'

/**
 * A line's own Region and Tags (ADR 0040). They label the line in subscriptions (flag, region and tag sets,
 * placeholders) and decide which groups receive it (ADR 0041). A line follows its node's unless it is given its own
 * (ADR 0046); the groups that would receive it, with the unsaved values, are the caption under the fields.
 */
export function LabelsFields({ draft, patch, error, blur, tagOptions, node }: FieldsProps & { tagOptions: readonly string[]; node: Node }) {
  const t = useNodesT()
  const follow = !!draft.follow_node
  return (
    <div className="flex flex-col gap-3">
      <Field orientation="horizontal" label={t('nodes.line_labels.follow')} hint={t(follow ? 'nodes.line_labels.follow_on' : 'nodes.line_labels.follow_off')}>
        <Switch checked={follow} onCheckedChange={follow_node => patch({ follow_node })} />
      </Field>
      {follow ? (
        <p className="flex flex-wrap items-center gap-1 text-sm">{node.region && <Badge variant="outline">{node.region}</Badge>}{(node.tags ?? []).map(x => <Badge key={x} variant="secondary">{x}</Badge>)}{!(node.tags ?? []).length && <span className="text-muted-foreground">{t('nodes.line_labels.node_no_tags')}</span>}</p>
      ) : (
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-[8rem_minmax(0,1fr)]">
        <Field label={t('nodes.line_labels.region')} error={error('region') && t(`nodes.${error('region')}`)}>
          <Input id={ID.region} value={draft.region ?? ''} maxLength={64} onChange={e => patch({ region: e.target.value })} onBlur={() => blur('region')} />
        </Field>
        <Field label={t('nodes.line_labels.tags')}>
          {p => <TagsField id={p.id} aria-labelledby={p.labelId} value={draft.tags ?? []} suggestions={tagOptions} onChange={tags => patch({ tags })} />}
        </Field>
      </div>
      )}
      <GroupAccess node={nodeLabels(node)} nodeId={node.id} panelId={node.panel_id} line={follow ? nodeLabels(node) : { region: (draft.region ?? '').trim(), tags: draft.tags ?? [], address: node.server_address }}
        onAdd={tags => patch({ tags: [...(draft.tags ?? []), ...tags] })} />
    </div>
  )
}
