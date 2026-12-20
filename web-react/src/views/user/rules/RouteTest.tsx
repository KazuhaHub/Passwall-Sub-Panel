import { useEffect, useRef, useState, type KeyboardEvent } from 'react'
import type { TFunction } from 'i18next'

import { explainMyRules, type MyExplainResponse } from '@/api/me'
import { explainFailureOf, type ExplainFailure } from '@/api/rules'
import { Notice } from '@/components/common/Notice'
import { ExplainResultView } from '@/components/rules/ExplainResultView'
import { Field } from '@/components/form/Field'
import { pushSnack } from '@/components/feedback/toasts'
import { AsyncButton } from '@/components/common/AsyncButton'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { prepareProbe, type ProbeProblem } from '@/utils/ruleset/match'
import { leadingBlankLines, trimRules } from './rulesIssues'

type Outcome =
  | { status: 'idle' }
  | { status: 'pending' }
  | { status: 'done'; response: MyExplainResponse; asked: Asked }
  | { status: 'failed'; failure: ExplainFailure; asked: Asked }

/** What an answer was asked for: when the text or the connection now differs, the answer is out of date. */
interface Asked { draft: string; probe: string; lead: number }

const retrySeconds = (e: unknown): number => {
  const r = (e as { response?: { headers?: Record<string, string>; data?: { retry_after?: number } } })?.response
  const header = Number(r?.headers?.['retry-after'])
  return Number.isFinite(header) && header > 0 ? header : (r?.data?.retry_after ?? 5)
}

/**
 * "Where does this go?": the person types a domain or an IP and the server walks THEIR subscription (their draft in place of the
 * saved personal rules) and says which rule decides it and where it goes. Nothing is asked while typing: only the Test button or
 * Enter sends, one request at a time. It works on a read-only page too, since it changes nothing.
 *
 * The server numbers the trimmed text; the page shows the draft, so a personal rule's line is moved down by the blank lines the
 * trim removed from the top (the same correction the issue bar makes) before it is shown or opened.
 */
export function RouteTest({ t, draft, onShowLine }: {
  t: TFunction
  /** The text in the page right now, saved or not. */
  draft: string
  /** Opens a line (counted from 0) of the draft in whichever view is showing. */
  onShowLine: (index: number) => void
}) {
  const [address, setAddress] = useState('')
  const [port, setPort] = useState('443')
  const [network, setNetwork] = useState<'tcp' | 'udp'>('tcp')
  const [attempted, setAttempted] = useState(false)
  const [outcome, setOutcome] = useState<Outcome>({ status: 'idle' })
  const pending = useRef<AbortController | null>(null)
  useEffect(() => () => pending.current?.abort(), [])

  const probeKey = JSON.stringify([address, port, network])
  const prepared = address.trim() === '' ? null : prepareProbe({ address, port, network, resolvedIp: '', process: '', srcPort: '', srcIp: '' })
  const problem: ProbeProblem | null = prepared && !prepared.ok ? prepared.problem : attempted && address.trim() === '' ? 'address_empty' : null
  const sent = trimRules(draft)

  async function test() {
    if (pending.current) return
    setAttempted(true)
    const p = prepareProbe({ address, port, network, resolvedIp: '', process: '', srcPort: '', srcIp: '' })
    if (!p.ok) return
    const asked: Asked = { draft, probe: probeKey, lead: leadingBlankLines(draft) }
    const controller = new AbortController()
    pending.current = controller
    setOutcome({ status: 'pending' })
    try {
      const response = await explainMyRules({ personal_rules: sent, probe: { host: p.probe.host, network: p.probe.network, ...(p.probe.port !== null ? { port: p.probe.port } : {}) } }, controller.signal)
      if (!controller.signal.aborted) setOutcome({ status: 'done', response, asked })
    } catch (e) {
      if (controller.signal.aborted) return
      if ((e as { response?: { status?: number } })?.response?.status === 429) {
        pushSnack(t('rules.rate_limited', { seconds: retrySeconds(e) }), 'warning')
        setOutcome({ status: 'idle' })
      } else setOutcome({ status: 'failed', failure: explainFailureOf(e), asked })
    } finally { if (pending.current === controller) pending.current = null }
  }

  const onKeyDown = (e: KeyboardEvent<HTMLElement>) => {
    if (e.key !== 'Enter' || !(e.target instanceof HTMLInputElement)) return
    e.preventDefault()
    // Enter that commits an input-method candidate is not a request to test.
    if (e.nativeEvent.isComposing || e.keyCode === 229) return
    void test()
  }

  const done = outcome.status === 'done' ? outcome : null
  const old = (outcome.status === 'done' || outcome.status === 'failed') && (outcome.asked.draft !== draft || outcome.asked.probe !== probeKey)
  const fieldFailure = outcome.status === 'failed' && outcome.failure.kind === 'field' ? outcome.failure : null
  const failureText = (field: 'address' | 'port') => (fieldFailure?.field === field ? t(`common:ruleset.explain.problem.${fieldFailure.code.replace(/^explain_/, '')}`) : undefined)
  // The server numbers its own text; move a personal rule's line to where the draft shows it.
  const shifted = done && !old ? {
    ...done.response,
    result: { ...done.response.result, ...(done.response.result.source === 'personal' && done.response.result.line ? { line: done.response.result.line + done.asked.lead } : {}) },
    branches: done.response.branches.map(r => (r.source === 'personal' && r.line ? { ...r, line: r.line + done.asked.lead } : r)),
    also_matching: done.response.also_matching.map(r => (r.source === 'personal' && r.line ? { ...r, line: r.line + done.asked.lead } : r)),
    pass_skipped: done.response.pass_skipped?.map(r => (r.source === 'personal' && r.line ? { ...r, line: r.line + done.asked.lead } : r)),
  } : done?.response

  return (
    <section className="flex flex-col gap-3 rounded-lg border p-3 sm:p-4" aria-label={t('rules.test.title')} onKeyDown={onKeyDown} data-testid="rules-test">
      <div>
        <h2 className="font-medium">{t('rules.test.title')}</h2>
        <p className="text-xs text-muted-foreground">{t('rules.test.hint')}</p>
      </div>
      <div className="grid gap-3 sm:grid-cols-[1fr_6rem_6rem]">
        <Field label={t('rules.test.address')} error={problem && problem !== 'resolved_invalid' && problem !== 'src_invalid' && problem !== 'port_invalid' ? t(`common:ruleset.explain.problem.${problem}`) : failureText('address')}>
          <Input value={address} placeholder={t('rules.test.address_placeholder')} autoComplete="off" spellCheck={false} onChange={e => setAddress(e.target.value)} />
        </Field>
        <Field label={t('rules.test.port')} error={problem === 'port_invalid' ? t('common:ruleset.explain.problem.port_invalid') : failureText('port')}>
          <Input value={port} inputMode="numeric" onChange={e => setPort(e.target.value)} />
        </Field>
        <Field label={t('rules.test.network')}>
          <NativeSelect value={network} onChange={e => setNetwork(e.target.value as 'tcp' | 'udp')}>
            <option value="tcp">TCP</option>
            <option value="udp">UDP</option>
          </NativeSelect>
        </Field>
      </div>
      <div><AsyncButton variant="outline" pending={outcome.status === 'pending'} onClick={() => void test()}>{t('rules.test.run')}</AsyncButton></div>

      {outcome.status === 'idle' && <p className="text-sm text-muted-foreground">{t('rules.test.empty')}</p>}
      {shifted && done && (
        <ExplainResultView
          t={t} response={shifted} stale={old}
          onJumpPersonal={old ? undefined : line => onShowLine(line - 1)}
        />
      )}
      {outcome.status === 'failed' && !fieldFailure && (
        <Notice tone="danger">{t(outcome.failure.kind === 'too_large' ? 'rules.test.too_large' : outcome.failure.kind === 'unsupported_client' ? 'rules.test.unsupported' : 'rules.test.failed')}</Notice>
      )}
    </section>
  )
}
