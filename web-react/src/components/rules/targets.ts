import { canWriteField } from '@/utils/ruleset/scalar'
import { BUILTIN_TARGETS } from '@/utils/ruleset/types'

export interface TargetChoices {
  /** Proxy groups the rules already use, in the order the "Proxy groups" tab shows them. */
  groups: string[]
  rematch: string[]
}

const BUILTIN = new Set<string>(BUILTIN_TARGETS)

/** Why a new group name cannot be used, as a locale key, or null. Same rules as the backend's validateMihomoSymbol plus "not taken". */
export function newGroupNameProblem(name: string, choices: TargetChoices): 'name_invalid' | 'name_taken' | null {
  const n = name.trim()
  // Whatever the model would not write into a line is not a name either (a ` #`, a quote...).
  if (canWriteField(n) || /^(no-resolve|src)$/i.test(n)) return 'name_invalid'
  if (choices.groups.includes(n) || choices.rematch.includes(n) || BUILTIN.has(n)) return 'name_taken'
  return null
}

export function isBuiltinTarget(target: string): boolean {
  return BUILTIN.has(target)
}
