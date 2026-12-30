import { useMemo } from 'react'
import { previewLineVisibility, type LineVisibilityDraft, type LineVisibilityView } from '@/api/nodes'
import { useDraftPreview, type DraftPreviewState } from '@/hooks/useDraftPreview'

export type LineVisibilityState = DraftPreviewState<LineVisibilityView>

/** Which groups would see each draft line (ADR 0041), via the shared preview hook. */
export function useLineVisibility(nodeId: number, draft: LineVisibilityDraft | null): LineVisibilityState {
  const key = useMemo(() => (nodeId && draft ? JSON.stringify([nodeId, draft]) : null), [nodeId, draft])
  return useDraftPreview(key, signal => previewLineVisibility(nodeId, draft as LineVisibilityDraft, signal))
}

/** The groups that have the node now and that this save would remove it from. */
export function removedGroups(state: LineVisibilityState): string[] {
  if (state.status !== 'ready') return []
  const names = new Map(state.data.groups.map(group => [group.id, group.name]))
  const kept = new Set(state.data.node_groups)
  return state.data.saved_node_groups.filter(id => !kept.has(id)).map(id => names.get(id) ?? `#${id}`)
}
