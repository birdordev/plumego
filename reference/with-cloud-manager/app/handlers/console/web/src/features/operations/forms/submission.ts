import { projectURL } from '@/features/session/project'
import { submitProjectOperation } from './admission'
import { operationAttempt, removeOperationAttempt } from './attempts'

export async function requestVersionedOperation(target: string, body: string, match: number | string | undefined) {
  const identity = JSON.stringify([target, body, match])
  const attempt = operationAttempt(identity, { target, body, match })
  const receipt = await submitProjectOperation(projectURL(), attempt)
  removeOperationAttempt(identity, attempt)
  return receipt
}
