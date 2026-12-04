import { translate } from '@/shared/i18n/runtime'
import { useRef, useState } from 'react'
import type { OperationAttempt } from '@/features/operations/forms/admission'
import { sessionSnapshot } from '@/features/session/store'
import { batchCollectionPath, submitBatch } from './api'
import type { BatchReceipt } from './schema'

export function useBatchSubmission(base: string, onReceipt: (receipt: BatchReceipt, recovered: boolean) => void, onError: (text: string) => void) {
  const [saving, setSaving] = useState(false)
  const inFlight = useRef(false)
  const previous = useRef<OperationAttempt | undefined>(undefined)

  function prepare(payload: string) {
    const target = base + batchCollectionPath
    const attempt = previous.current
    if (attempt?.target === target && attempt.body === payload) return attempt
    const next = { target, body: payload, key: crypto.randomUUID(), running: false, uncertain: false }
    previous.current = next
    return next
  }

  async function submit(payload: string) {
    const attempt = previous.current
    if (inFlight.current || attempt?.target !== base + batchCollectionPath || attempt.body !== payload) return

    const session = sessionSnapshot()
    inFlight.current = true
    setSaving(true)
    try {
      const { receipt, recovered } = await submitBatch(base, attempt)
      attempt.uncertain = false
      if (sessionSnapshot() === session) onReceipt(receipt, recovered)
    } catch (error) {
      if (sessionSnapshot() === session) onError(error instanceof Error ? error.message : translate('ui.failed_to_submit_batch'))
    } finally {
      inFlight.current = false
      if (sessionSnapshot() === session) setSaving(false)
    }
  }

  return { prepare, saving, submit }
}
