import { useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import {
  checkOfficialRules, getOfficialRulesStatus, previewOfficialRulesReplace, previewOfficialRulesUpdate, replaceOfficialRules, setOfficialRulesMode,
  updateOfficialRules,
  type OfficialRulesStatus, type OfficialRulesUpdate,
} from '@/api/rules'
import { confirm } from '@/components/ConfirmHost'
import { pushToast } from '@/components/feedback/toasts'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { ruleKeys } from '@/query/keys'
import { useQueryScope } from '@/query/useQueryScope'

/** How many of the lines that go are listed in the question; the rest are counted. */
const REPLACE_LINES_SHOWN = 10

/**
 * The official rule set's release, on the page of the rule set that carries it: which release is installed, whether the
 * rules repository has a newer one, and the button that takes it. Taking a release replaces the rules and keeps everything
 * else of the rule set (members, options, switches); rules that were edited are outside it altogether, and the panel
 * says so instead of offering an update.
 *
 * It is an addition to the page: when its status cannot be read it shows nothing.
 */
export function OfficialRulesPanel({ dirty, readOnly, onApplied }: {
  /** The page holds unsaved changes. An update rewrites the file under them, so it waits. */
  dirty: boolean
  readOnly: boolean
  /** The rule set on disk changed: read it again. */
  onApplied: () => Promise<void>
}) {
  const { t } = useTranslation(['admin'])
  const scope = useQueryScope()
  const queryClient = useQueryClient()
  const key = ruleKeys.official(scope)
  // Read once per visit to the page: the server already limits how often a visit makes it ask the rules repository, and
  // coming back to the window is no reason to ask again.
  const { data: status } = useQuery({
    queryKey: key, queryFn: ({ signal }) => getOfficialRulesStatus(signal), retry: false, refetchOnWindowFocus: false, refetchOnReconnect: false,
  })
  const [busy, setBusy] = useState(false)
  // The update asks the server twice and the person once before it writes. A draft may be started in the meantime, and
  // the page reloads after an update: the latest value decides, not the one the click saw.
  const dirtyNow = useRef(dirty)
  dirtyNow.current = dirty
  if (!status) return null

  const put = (next: OfficialRulesStatus) => queryClient.setQueryData(key, next)
  const { installed, latest } = status

  async function check() {
    setBusy(true)
    try {
      const next = await checkOfficialRules()
      put(next)
      if (!next.last_error) {
        pushToast({
          message: next.update_available && next.latest ? t('admin:rules.official.toast.checked_new', { serial: next.latest.serial }) : t('admin:rules.official.toast.checked_none'),
          severity: 'info',
        })
      }
    } catch {
      // The request layer already surfaced the failure; the reason is now on the status.
      await queryClient.invalidateQueries({ queryKey: key })
    } finally { setBusy(false) }
  }

  async function setMode(mode: OfficialRulesStatus['mode']) {
    setBusy(true)
    try { put(await setOfficialRulesMode(mode)) } catch { /* The request layer already surfaced the failure. */ } finally { setBusy(false) }
  }

  /** Says why nothing was, or would be, updated. */
  function explain(r: OfficialRulesUpdate) {
    const message = r.outcome === 'current' || r.outcome === 'newer' ? t('admin:rules.official.toast.current')
      : r.outcome === 'edited' ? t('admin:rules.official.toast.edited')
        : t('admin:rules.official.toast.not_applied', { detail: r.detail || r.outcome })
    pushToast({ message, severity: r.outcome === 'current' || r.outcome === 'newer' ? 'info' : 'warning' })
  }

  async function update() {
    setBusy(true)
    try {
      const plan = await previewOfficialRulesUpdate()
      put(plan.status)
      if (plan.outcome !== 'update') { explain(plan); return }
      const groups = (plan.added_groups.length > 0 ? t('admin:rules.official.confirm_groups_added', { names: plan.added_groups.join('、') }) : '')
        + (plan.removed_groups.length > 0 ? t('admin:rules.official.confirm_groups_removed', { names: plan.removed_groups.join('、') }) : '')
      const ok = await confirm({
        title: t('admin:rules.official.confirm_title'),
        message: t(plan.from > 0 ? 'admin:rules.official.confirm_message' : 'admin:rules.official.confirm_from_early',
          { from: plan.from, to: plan.to, added: plan.added_rules.toLocaleString(), removed: plan.removed_rules.toLocaleString(), groups }),
        confirmText: t('admin:rules.official.confirm_action'),
      })
      if (!ok) return
      if (dirtyNow.current) { pushToast({ message: t('admin:rules.official.save_first'), severity: 'warning' }); return }
      const done = await updateOfficialRules()
      put(done.status)
      if (!done.written) { explain(done); return }
      // The page stayed editable while the server worked. A draft started then is kept: the page is not reloaded
      // under it, and its save will meet the changed rule set and ask, as for any other change made elsewhere.
      if (dirtyNow.current) {
        pushToast({ message: t('admin:rules.official.toast.updated_under_draft', { serial: done.to }), severity: 'warning' })
        return
      }
      pushToast({ message: t('admin:rules.official.toast.updated', { serial: done.to }), severity: 'success' })
      await onApplied()
    } catch {
      // The request layer already surfaced the failure; the reason, and whether a release is still on offer, are on the status.
      await queryClient.invalidateQueries({ queryKey: key })
    } finally { setBusy(false) }
  }

  /** Edited rules, put back to the official ones: what is kept, and what cannot be, is shown before anything is written. */
  async function replace() {
    setBusy(true)
    try {
      const plan = await previewOfficialRulesReplace()
      put(plan.status)
      if (plan.outcome !== 'update') { explain(plan); return }
      const shown = plan.kept_rule_lines.slice(0, REPLACE_LINES_SHOWN)
      const ok = await confirm({
        title: t('admin:rules.official.replace_confirm_title'),
        message: [
          t('admin:rules.official.replace_confirm_message', { added: plan.added_rules.toLocaleString(), to: plan.to }),
          ...(plan.kept_rules > 0 ? [t('admin:rules.official.replace_confirm_keeps', { count: plan.kept_rules }), ...shown]
            : plan.removed_rule_lines.length === 0 ? [t('admin:rules.official.replace_confirm_keeps_none')] : []),
          ...(plan.kept_rules > shown.length ? [t('admin:rules.official.replace_confirm_more', { count: plan.kept_rules - shown.length })] : []),
          ...(plan.removed_rule_lines.length > 0 ? [t('admin:rules.official.replace_confirm_removes', { count: plan.removed_rule_lines.length }), ...plan.removed_rule_lines.slice(0, REPLACE_LINES_SHOWN)] : []),
          ...(plan.removed_rules > plan.removed_rule_lines.length ? [t('admin:rules.official.replace_confirm_old', { count: plan.removed_rules - plan.removed_rule_lines.length })] : []),
          ...(plan.removed_groups.length > 0 ? [t('admin:rules.official.confirm_groups_removed', { names: plan.removed_groups.join('、') })] : []),
          t('admin:rules.official.replace_confirm_kept'),
        ].join('\n'),
        confirmText: t('admin:rules.official.replace_confirm_action'),
        // The rules are reordered and nothing undoes it: a stray Enter must not answer yes.
        destructive: true, initialFocus: 'cancel',
      })
      if (!ok) return
      if (dirtyNow.current) { pushToast({ message: t('admin:rules.official.save_first'), severity: 'warning' }); return }
      const done = await replaceOfficialRules(plan.installed_sha256)
      put(done.status)
      if (!done.written) { explain(done); return }
      if (dirtyNow.current) {
        pushToast({ message: t('admin:rules.official.toast.updated_under_draft', { serial: done.to }), severity: 'warning' })
        return
      }
      pushToast({ message: t('admin:rules.official.toast.replaced', { serial: done.to }), severity: 'success' })
      await onApplied()
    } catch {
      await queryClient.invalidateQueries({ queryKey: key })
    } finally { setBusy(false) }
  }

  return (
    <section className="flex max-w-xl flex-col gap-2 rounded-md border p-4 text-sm" aria-label={t('admin:rules.official.title')}>
      <h3 className="font-medium">{t('admin:rules.official.title')}</h3>
      <p>
        {!installed.official ? t('admin:rules.official.installed_edited')
          : installed.serial > 0 ? t('admin:rules.official.installed_official', { serial: installed.serial })
            : t('admin:rules.official.installed_early')}
      </p>
      {installed.official && installed.own_rules > 0 && (
        <p className="text-muted-foreground">{t('admin:rules.official.own_rules', { count: installed.own_rules })}</p>
      )}
      {latest && (
        <p className="text-muted-foreground">
          {status.update_available ? t('admin:rules.official.latest_available', { serial: latest.serial, rules: latest.rules.toLocaleString() })
            : installed.official ? t('admin:rules.official.up_to_date')
              : t('admin:rules.official.latest_known', { serial: latest.serial })}
        </p>
      )}
      <p className="text-muted-foreground">
        {status.checked_at ? t('admin:rules.official.checked_at', { time: new Date(status.checked_at).toLocaleString() }) : t('admin:rules.official.never_checked')}
      </p>
      {status.last_error && <p className="text-destructive">{t('admin:rules.official.last_error', { error: status.last_error })}</p>}
      {status.auto_skipped && (
        <p className="text-destructive">{t('admin:rules.official.auto_skipped', { serial: status.auto_skipped.serial, reason: status.auto_skipped.reason })}</p>
      )}
      {readOnly ? (
        <p className="text-muted-foreground">{t(status.mode === 'auto' ? 'admin:rules.official.auto_on' : 'admin:rules.official.auto_off')}</p>
      ) : (
        <div className="flex flex-col gap-1 pt-1">
          <div className="flex items-center gap-2">
            <Switch id="official-rules-auto" aria-describedby="official-rules-auto-hint" checked={status.mode === 'auto'} disabled={busy}
              onCheckedChange={on => void setMode(on ? 'auto' : 'manual')} />
            <Label htmlFor="official-rules-auto">{t('admin:rules.official.auto')}</Label>
          </div>
          <p id="official-rules-auto-hint" className="text-muted-foreground">{t('admin:rules.official.auto_hint')}</p>
        </div>
      )}
      {!readOnly && (
        <div className="flex flex-wrap items-center gap-2 pt-1">
          {status.update_available && latest && (
            <Button size="sm" disabled={busy || dirty} onClick={() => void update()}>{t('admin:rules.official.update', { serial: latest.serial })}</Button>
          )}
          {!installed.official && (
            <Button variant="outline" size="sm" disabled={busy || dirty} onClick={() => void replace()}>{t('admin:rules.official.replace')}</Button>
          )}
          <Button variant="outline" size="sm" disabled={busy} onClick={() => void check()}>{t('admin:rules.official.check')}</Button>
          {(status.update_available || !installed.official) && dirty && <span className="text-muted-foreground">{t('admin:rules.official.save_first')}</span>}
        </div>
      )}
    </section>
  )
}
