import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { FormDialog } from '@/components/data/FormDialog'
import { Field } from '@/components/form/Field'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { validateRuleValue } from '@/utils/ruleset/validate'
import { COMMON_TYPES, IP_TYPES, MORE_TYPES } from '@/utils/ruleset/types'
import { singboxSupports, typeName } from './ruleTypes'
import { TargetSelect } from './TargetSelect'
import type { TargetChoices } from './targets'

export interface RuleDraft {
  type: string
  value: string
  options: string[]
  /** Only when the dialog was given a `target`: where the rule sends traffic. */
  target?: string
}

/**
 * One rule, as a form (design 3.5): its type, what it matches, and for address rules whether the domain may be
 * resolved to check it. By default the target is not here: a rule goes where its group goes, and "Move to…" changes
 * that. Where there are no groups (the user portal's personal rules, one flat list), the caller passes `target` and the
 * form gains a target field under the value; the answer then carries the chosen target. Without `target` nothing about
 * the form or its answer changes. Used for a new rule and for an existing one; the caller turns the answer into the edit.
 */
export function RuleEditDialog({ mode, groupName, initial, target, onSubmit, onClose }: {
  mode: 'add' | 'edit'
  /** The group the rule belongs to, named in the title. Absent when the rule list has no groups. */
  groupName?: string
  initial: RuleDraft
  /** Adds the target field: where it starts and what it may be. */
  target?: { value: string; choices: TargetChoices }
  onSubmit: (rule: RuleDraft) => void
  onClose: () => void
}) {
  const { t } = useTranslation(['common'])
  // What the target field holds right now, null while it holds nothing usable (see TargetSelect). Only read when `target` is given.
  const [chosen, setChosen] = useState<string | null>(target ? target.value || null : null)
  const [type, setType] = useState(initial.type)
  const [value, setValue] = useState(initial.value)
  const [options, setOptions] = useState(initial.options)
  const [attempted, setAttempted] = useState(false)
  const upper = type.toUpperCase()
  const ip = IP_TYPES.has(upper)
  const problem = validateRuleValue(type, value)
  const dirty = type !== initial.type || value !== initial.value || options.join() !== initial.options.join()
  const listed = [...COMMON_TYPES, ...MORE_TYPES] as string[]

  const setNoResolve = (on: boolean) => setOptions(o => {
    const rest = o.filter(x => x.toLowerCase() !== 'no-resolve')
    return on ? [...rest, 'no-resolve'] : rest
  })

  return (
    <FormDialog
      title={mode === 'add' ? (groupName === undefined ? t('common:ruleset.matchers.add_rule') : t('common:ruleset.matchers.add_title', { target: groupName })) : t('common:ruleset.matchers.edit_title')}
      description={groupName}
      dirty={mode === 'add' ? true : dirty || (target !== undefined && chosen !== (target.value || null))}
      pending={false}
      submitDisabled={target !== undefined && chosen === null}
      submitLabel={mode === 'add' ? t('common:ruleset.matchers.add') : t('common:actions.save')}
      onClose={onClose}
      onSubmit={() => {
        setAttempted(true)
        if (problem) return
        onSubmit({ type: type.trim(), value: value.trim(), options, ...(target ? { target: chosen ?? undefined } : {}) })
      }}
    >
      <Field label={t('common:ruleset.matchers.col_type')} hint={singboxSupports(type) ? t('common:ruleset.matchers.support_both') : t('common:ruleset.matchers.support_mihomo')}>
        {/* The type keeps the spelling it had (`domain` stays `domain`) unless it is changed here; the select shows its canonical name. */}
        <NativeSelect value={listed.includes(upper) ? upper : type} onChange={e => {
          const next = e.target.value
          setType(next)
          // A new address rule starts with "do not resolve", as every address rule of the seeded set has it.
          if (mode === 'add' && IP_TYPES.has(next.toUpperCase()) && !IP_TYPES.has(upper)) setNoResolve(true)
          if (!IP_TYPES.has(next.toUpperCase())) setNoResolve(false)
        }}>
          {!listed.includes(upper) && <option value={type}>{type}</option>}
          {COMMON_TYPES.map(c => <option key={c} value={c}>{`${typeName(t, c, true)} · ${c}`}</option>)}
          <optgroup label={t('common:ruleset.matchers.more_types')}>
            {MORE_TYPES.map(c => <option key={c} value={c}>{`${typeName(t, c, true)} · ${c}`}</option>)}
          </optgroup>
        </NativeSelect>
      </Field>
      <Field label={t('common:ruleset.matchers.col_value')} error={attempted && problem ? t(`common:ruleset.validate.${problem}`) : undefined}>
        <Input value={value} className="font-mono" autoFocus onChange={e => setValue(e.target.value)} />
      </Field>
      {target && (
        <TargetSelect value={target.value} choices={target.choices} label={t('common:ruleset.matchers.col_target')} onChange={setChosen} />
      )}
      {ip && (
        <Field label={t('common:ruleset.matchers.no_resolve_label')} hint={t('common:ruleset.matchers.no_resolve_hint')} orientation="horizontal">
          <Switch checked={options.some(o => o.toLowerCase() === 'no-resolve')} onCheckedChange={setNoResolve} />
        </Field>
      )}
    </FormDialog>
  )
}
