import type { ZodType } from 'zod'
import { ConsoleRequestError } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { request } from '@/features/session/client'
import { projectPath } from '@/features/session/project'
import { sessionSnapshot } from '@/features/session/store'
import { admissionReceiptSchema, operationReceiptSchema } from './schema'

export type OperationAttempt = {
  target: string
  body: string
  match?: number | string
  key: string
  running: boolean
  uncertain: boolean
}

async function readAdmissionReceipt<Receipt>(target: string, key: string, schema: ZodType<Receipt>) {
  try {
    return await request(target, { key }, schema)
  } catch (error) {
    if (error instanceof ConsoleRequestError && error.status === 404) return undefined
    throw error
  }
}

export async function submitProjectOperation(project: string, attempt: OperationAttempt) {
  const { receipt } = await submitProjectAdmission(project, attempt, project + '/operations/by-idempotency-key',
    operationReceiptSchema, admissionReceiptSchema)
  return receipt
}

export async function submitProjectAdmission<Receipt>(project: string, attempt: OperationAttempt, lookup: string,
  schema: ZodType<Receipt>, readSchema = schema) {
  const scope = sessionSnapshot()
  const scopeChanged = () => new Error(translate('operations.admission.scopeChanged'))
  if (!scope || projectPath(scope) !== project || !attempt.target.startsWith(project + '/') || !lookup.startsWith(project + '/')) {
    throw scopeChanged()
  }
  if (attempt.running) throw new Error(translate('operations.admission.inProgress'))
  attempt.running = true

  async function readCurrentReceipt() {
    if (scope !== sessionSnapshot()) throw scopeChanged()
    const receipt = await readAdmissionReceipt(lookup, attempt.key, readSchema)
    if (scope !== sessionSnapshot()) throw scopeChanged()
    return receipt
  }

  try {
    if (attempt.uncertain) {
      const original = await readCurrentReceipt()
      if (original) return { receipt: original, recovered: true }
    }
    if (scope !== sessionSnapshot()) throw scopeChanged()
    const { target, body, match, key } = attempt
    try {
      const receipt = await request(target, { method: 'POST', body, match, key }, schema)
      return { receipt, recovered: false }
    } catch (error) {
      if (error instanceof ConsoleRequestError && error.status < 500 && error.status !== 408) throw error
      attempt.uncertain = true
      const original = await readCurrentReceipt()
      if (original) return { receipt: original, recovered: true }
      throw new Error(translate('operations.admission.notVisible'))
    }
  } finally {
    attempt.running = false
  }
}
