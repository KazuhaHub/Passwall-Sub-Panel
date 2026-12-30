import { useEffect, useMemo, useState } from 'react'
import { updateNodeMetadata, type LineVisibilityDraft } from '@/api/nodes'
import type { Node } from '@/api/types'
import { pushToast } from '@/components/feedback/toasts'
import { FormValidityProvider } from '@/components/form/FormValidity'
import { SaveBar } from '@/components/form/SaveBar'
import { useAllNodes, useAllServers } from '@/query/nodes'
import { useQueryScope } from '@/query/useQueryScope'
import { removedGroups, useLineVisibility } from '../../useLineVisibility'
import { useApplyNode } from '../lines/useNodeDetail'
import { useNodesT } from '../shared/useNodesT'
import { GENERAL_ID, GeneralFields, generalProblems, regionOptionsOf, type GeneralDraft, type GeneralField } from './GeneralFields'
import { familyAddressPatch, familyAddressProblem, familyCandidates, type AddressFamily, type FamilyAddresses } from './familyAddress'

const NONE: never[] = []
const draftOf = (n: Node): GeneralDraft => ({ display_name: n.display_name, server_address: n.server_address, region: n.region, tags: n.tags ?? [] })
const same = (a: GeneralDraft, b: GeneralDraft) => JSON.stringify(a) === JSON.stringify(b)
const familyOf = (n: Node): FamilyAddresses => ({ address_v4: n.address_v4 ?? '', address_v6: n.address_v6 ?? '' })
const FAMILY_KEY = { v4: 'address_v4', v6: 'address_v6' } as const
const FAMILIES: readonly AddressFamily[] = ['v4', 'v6']
/** The server's own 400 text for an address, when it names the field (the check that is authoritative: public, canonical). */
function refusalOf(e: unknown): string | undefined {
  const r = (e as { response?: { status?: number; data?: { error?: unknown } } } | null)?.response
  return r?.status === 400 && typeof r.data?.error === 'string' && /address_v[46]/.test(r.data.error) ? r.data.error : undefined
}

/**
 * General (design 4.6): what the node is called and who sees it. The save sends the four fields and the node's
 * current `flow` (the server assigns it on every metadata save, so omitting it would clear a VLESS node's flow)
 * and nothing else, except an IPv4 / IPv6 address that was changed (an omitted one is kept by the server): no `relays`, so the lines and the direct line's switch stay as they are, no exit and no
 * `sort_order`, which only the order endpoint writes.
 */
export function GeneralTab({ node, onDirtyChange }: { node: Node; onDirtyChange: (dirty: boolean) => void }) {
  const t = useNodesT()
  const scope = useQueryScope()
  const apply = useApplyNode()
  const nodes = useAllNodes(scope)
  // null: untouched, so the form follows the node (a refetch must not look like an edit).
  const [edit, setEdit] = useState<GeneralDraft | null>(null)
  const base = useMemo(() => draftOf(node), [node])
  const draft = edit ?? base
  const servers = useAllServers(scope)
  const baseFamily = useMemo(() => familyOf(node), [node])
  const [familyEdit, setFamilyEdit] = useState<FamilyAddresses | null>(null)
  // The addresses as they were when the first edit began: the save compares with these, not with the live node, so a
  // refetch mid-edit cannot turn a field the admin never touched into a write.
  const [familyStart, setFamilyStart] = useState<FamilyAddresses | null>(null)
  const family = familyEdit ?? baseFamily
  // The server's refusal of an address, per field, until that field is edited again.
  const [refused, setRefused] = useState<Partial<Record<AddressFamily, string>>>({})
  const [familyTouched, setFamilyTouched] = useState<ReadonlySet<AddressFamily>>(new Set())
  const dirty = (edit !== null && !same(edit, base)) || (familyEdit !== null && Object.keys(familyAddressPatch(familyEdit, familyStart ?? baseFamily)).length > 0)
  const [touched, setTouched] = useState<ReadonlySet<GeneralField>>(new Set())
  const [attempted, setAttempted] = useState(false)
  const [pending, setPending] = useState(false)
  useEffect(() => { onDirtyChange(dirty) }, [dirty, onDirtyChange])
  useEffect(() => () => onDirtyChange(false), [onDirtyChange])

  const problems = generalProblems(draft)
  const familyProblem = (f: AddressFamily) => familyAddressProblem(family[FAMILY_KEY[f]], f)
  const familyBad = FAMILIES.filter(f => familyProblem(f) !== '')
  const candidates = useMemo(() => {
    const s = (servers.data ?? NONE).find(x => x.id === node.panel_id)
    return { v4: familyCandidates(s, 'v4'), v6: familyCandidates(s, 'v6') }
  }, [servers.data, node.panel_id])
  const error = (f: GeneralField) => (attempted || touched.has(f) ? problems[f] : undefined)
  const regions = useMemo(() => regionOptionsOf(nodes.data ?? NONE), [nodes.data])
  const tags = useMemo(() => [...new Set((nodes.data ?? NONE).flatMap(n => n.tags ?? []))].sort((a, b) => a.localeCompare(b)), [nodes.data])

  // Which groups this save would take the node from; its own lines are sent as saved (they are not edited here).
  const visibilityDraft = useMemo<LineVisibilityDraft>(() => ({
    server_address: draft.server_address, region: draft.region, tags: draft.tags,
    relays: (node.relays ?? []).map(r => ({ id: r.id, region: (r.follow_node ? draft.region : r.region ?? '').trim(), tags: r.follow_node ? draft.tags : r.tags ?? [] })),
  }), [draft.server_address, draft.region, draft.tags, node.relays])
  const removed = removedGroups(useLineVisibility(node.id, visibilityDraft))

  const followers = (node.relays ?? []).filter(r => r.follow_node).length
  const own = (node.relays ?? []).length - followers

  async function save() {
    const bad = Object.keys(problems) as GeneralField[]
    if (bad.length > 0 || familyBad.length > 0) {
      setAttempted(true)
      if (bad.length === 0) { setTimeout(() => document.querySelector<HTMLElement>('form [aria-invalid="true"]')?.focus(), 0); return }
      const first = (['display_name', 'server_address', 'region'] as GeneralField[]).find(f => bad.includes(f))
      if (first) setTimeout(() => document.getElementById(GENERAL_ID[first])?.focus(), 0)
      return
    }
    setPending(true)
    try {
      const saved = await updateNodeMetadata(node.id, { ...draft, flow: node.flow ?? '', ...familyAddressPatch(family, familyStart ?? baseFamily) })
      apply(saved)
      pushToast({ message: t('nodes.toast.saved'), severity: 'success' })
      setEdit(null); setTouched(new Set()); setAttempted(false); setFamilyEdit(null); setFamilyStart(null); setRefused({}); setFamilyTouched(new Set())
    } catch (e) {
      // The request layer already surfaced the failure; the server's word about an address is also put on the field it names.
      const msg = refusalOf(e)
      if (msg) setRefused(Object.fromEntries(FAMILIES.filter(f => msg.includes(FAMILY_KEY[f])).map(f => [f, msg])))
    } finally { setPending(false) }
  }

  return (
    <FormValidityProvider>
      <form className="flex max-w-2xl flex-col gap-5" onSubmit={e => { e.preventDefault(); void save() }} noValidate>
        <GeneralFields draft={draft} patch={p => setEdit({ ...draft, ...p })} error={error} blur={f => setTouched(s => (s.has(f) ? s : new Set(s).add(f)))}
          tagOptions={tags} regionOptions={regions} saved={node} removed={removed}
          family={{
            draft: family,
            patch: p => {
              if (familyEdit === null) setFamilyStart(baseFamily)
              setFamilyEdit({ ...family, ...p })
              setRefused(r => { const next = { ...r }; for (const f of FAMILIES) if (FAMILY_KEY[f] in p) delete next[f]; return next })
            },
            error: f => {
              const bad = familyProblem(f)
              if (bad && (attempted || familyTouched.has(f))) return { message: bad, refusal: false }
              return refused[f] ? { message: refused[f]!, refusal: true } : undefined
            },
            blur: f => setFamilyTouched(s => (s.has(f) ? s : new Set(s).add(f))),
            candidates,
          }} />
        {(node.relays ?? []).length > 0 && <p className="text-xs text-muted-foreground">{followers > 0 ? t('nodes.line_labels.node_followers', { count: followers }) : t('nodes.line_labels.node_followers_none')}{own > 0 && <> {t('nodes.line_labels.node_separate', { count: own })}</>}</p>}
        <SaveBar dirty={dirty} pending={pending} onSave={() => void save()} onDiscard={() => { setEdit(null); setTouched(new Set()); setAttempted(false); setFamilyEdit(null); setFamilyStart(null); setRefused({}); setFamilyTouched(new Set()) }} />
      </form>
    </FormValidityProvider>
  )
}
