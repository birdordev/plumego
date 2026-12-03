import type { OperationAttempt } from './admission'

const attempts = new Map<string, OperationAttempt>()

export function operationAttempt(identity: string, input: Pick<OperationAttempt, 'target' | 'body' | 'match'>) {
  const previous = attempts.get(identity)
  if (previous) return previous
  const attempt = { ...input, key: crypto.randomUUID(), running: false, uncertain: false }
  attempts.set(identity, attempt)
  return attempt
}

export function removeOperationAttempt(identity: string, attempt: OperationAttempt) {
  if (attempts.get(identity) === attempt) attempts.delete(identity)
}

export function clearOperationAttempts() {
  attempts.clear()
}
