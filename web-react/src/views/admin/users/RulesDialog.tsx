import { useEffect, useState } from 'react'
import type { User } from '@/api/types'
import { getUserRulesState, updateUserRules } from '@/api/users'
import { AsyncButton } from '@/components/common/AsyncButton'
import { confirm } from '@/components/ConfirmHost'
import { LazyCodeEditor } from '@/components/LazyCodeEditor'
import { pushSnack } from '@/components/feedback/toasts'
import { LoadingState } from '@/components/feedback/LoadingState'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { discardChangesConfirm } from '../accessControl/confirmCopy'
import { useAdminT } from './useAdminT'

const REASONS = ['yaml', 'not_string', 'line_unavailable', 'line_duplicate', 'target_invalid']

/**
 * One user's personal rules, appended to their subscription: one rule per line. Read when the dialog opens; Save
 * is off until the text differs from what was stored, and closing with edits asks first.
 */
export function RulesDialog({ user, onClose }: { user: User; onClose: () => void }) {
  const t = useAdminT()
  const [text, setText] = useState('')
  const [saved, setSaved] = useState('')
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  // What a refused save said (400 personal_rules_invalid), for the text that was sent; cleared on the next edit.
  const [problems, setProblems] = useState<{ client: string; line: number; code: string }[]>([])
  const [degraded, setDegraded] = useState<{ all: boolean; code?: string; lines: number[] } | null>(null)
  const dirty = text.trim() !== saved.trim()

  useEffect(() => {
    let live = true
    getUserRulesState(user.id)
      .then(v => { if (live) { setText(v.text); setSaved(v.text); setDegraded(v.degraded) } })
      .catch(() => { /* reported by the request layer; the empty box would read as "no rules", so close */ if (live) onClose() })
      .finally(() => { if (live) setLoading(false) })
    return () => { live = false }
    // The dialog is mounted per user; onClose is the page's and changes identity each render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [user.id])

  async function close() {
    if (saving) return
    if (dirty && !(await confirm(discardChangesConfirm(t)))) return
    onClose()
  }

  async function save() {
    setSaving(true)
    try {
      const v = text.trim()
      await updateUserRules(user.id, v)
      pushSnack(t('users.rules.saved'), 'success')
      onClose()
    } catch (e) {
      // The request layer toasts the failure; a refusal that names lines is also listed, since a toast cannot point at them.
      const body = (e as { response?: { status?: number; data?: { code?: string; errors?: { client: string; line: number; code: string }[] } } })?.response
      if (body?.status === 400 && body.data?.code === 'personal_rules_invalid') setProblems(body.data.errors ?? [])
    } finally { setSaving(false) }
  }

  return (
    <Dialog open onOpenChange={open => { if (!open) void close() }}>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{t('users.rules.title', { upn: user.upn })}</DialogTitle>
          <DialogDescription>{t('users.rules.hint')}</DialogDescription>
        </DialogHeader>
        {loading
          ? <LoadingState />
          : <LazyCodeEditor language="plain" tabMovesFocus minRows={12} ariaLabel={t('users.rules.title', { upn: user.upn })} value={text}
              onChange={v => { setText(v); setProblems([]) }} placeholder={t('users.rules.placeholder')} />}
        {degraded && !dirty && (
          <p role="status" data-testid="rules-degraded-admin" className="text-sm text-warning-ink">
            {degraded.all ? t(degraded.code === 'yaml' ? 'users.rules.degraded_all' : 'users.rules.degraded_all_render') : t('users.rules.degraded_lines', { lines: degraded.lines.join(', ') })}
          </p>
        )}
        {problems.length > 0 && (
          <div role="alert" data-testid="rules-server-errors" className="text-sm text-destructive">
            <p className="font-medium">{t('users.rules.errors_title')}</p>
            <ul className="mt-1 list-disc pl-5">
              {problems.map((p, i) => (
                <li key={i}>
                  {p.line > 0 && <span className="font-medium tabular-nums">{t('users.rules.error_line', { line: p.line })}{' · '}</span>}
                  {t(`users.rules.client.${p.client === 'sing-box' ? 'singbox' : 'mihomo'}`)}{' · '}
                  <code>{p.code}</code>{' · '}{t(`users.rules.reason.${REASONS.includes(p.code) ? p.code : 'rule'}`)}
                </li>
              ))}
            </ul>
          </div>
        )}
        <DialogFooter>
          <Button variant="outline" disabled={loading || saving || !dirty} onClick={() => setText(saved)}>{t('users.rules.reset')}</Button>
          <Button variant="outline" disabled={saving} onClick={() => void close()}>{t('common:actions.cancel')}</Button>
          <AsyncButton pending={saving} disabled={loading || !dirty} onClick={save}>{t('users.rules.save')}</AsyncButton>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
