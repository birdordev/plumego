import { ConsoleRequestError } from '../../../shared/api/requests'
import { translate } from '../../../shared/i18n/runtime'
import { request } from '../../session/client'
import { projectPath } from '../../session/project'
import { sessionSnapshot } from '../../session/store'
import { admissionReceiptSchema, operationReceiptSchema } from './schema'

export type OperationAttempt = {
  target: string
  body: string
  match?: number | string
  key: string
  running: boolean
  uncertain: boolean
}

async function readAdmissionReceipt(project: string, key: string) {
  try {
    return await request(project + '/operations/by-idempotency-key', { key }, admissionReceiptSchema)
  } catch (error) {
    if (error instanceof ConsoleRequestError && error.status === 404) return undefined
    throw error
  }
}

export async function submitProjectOperation(project: string, attempt: OperationAttempt) {
  const scope = sessionSnapshot()
  const scopeChanged = () => new Error(translate('operations.admission.scopeChanged'))
  if (!scope || projectPath(scope) !== project || !attempt.target.startsWith(project + '/')) throw scopeChanged()
  if (attempt.running) throw new Error(translate('operations.admission.inProgress'))
  attempt.running = true

  async function readCurrentReceipt() {
    if (scope !== sessionSnapshot()) throw scopeChanged()
    const receipt = await readAdmissionReceipt(project, attempt.key)
    if (scope !== sessionSnapshot()) throw scopeChanged()
    return receipt
  }

  try {
    if (attempt.uncertain) {
      const original = await readCurrentReceipt()
      if (original) return original
    }
    if (scope !== sessionSnapshot()) throw scopeChanged()
    const { target, body, match, key } = attempt
    try {
      return await request(target, { method: 'POST', body, match, key }, operationReceiptSchema)
    } catch (error) {
      if (error instanceof ConsoleRequestError && error.status < 500 && error.status !== 408) throw error
      attempt.uncertain = true
      const original = await readCurrentReceipt()
      if (original) return original
      throw new Error(translate('operations.admission.notVisible'))
    }
  } finally {
    attempt.running = false
  }
}
