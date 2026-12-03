import { ConsoleRequestError } from '../../../shared/api/requests'
import { translate } from '../../../shared/i18n/runtime'
import { submitProjectAdmission, type OperationAttempt } from '../../operations/forms/admission'
import { request } from '../../session/client'
import { batchReceiptSchema } from './schema'

export const batchCollectionPath = '/operation-batches'
const lookupSuffix = batchCollectionPath + '/by-idempotency-key'

export function submitBatch(base: string, attempt: OperationAttempt) {
  return submitProjectAdmission(base, attempt, base + lookupSuffix, batchReceiptSchema)
}

export function lookupBatch(base: string, id: string, signal: AbortSignal) {
  return request(base + batchCollectionPath + '/' + encodeURIComponent(id), { signal }, batchReceiptSchema)
}

export async function lookupBatchByKey(base: string, key: string, signal: AbortSignal) {
  try {
    return await request(base + lookupSuffix, { key, signal }, batchReceiptSchema)
  } catch (error) {
    if (error instanceof ConsoleRequestError && error.status === 404) {
      throw new Error(translate('batches.lookup.noReceipt'))
    }
    throw error
  }
}
