import { translate } from '@/shared/i18n/runtime'
import { useState } from 'react'
import { clearSelection } from '@/features/assets/instances/selection-store'
import { previewBatch } from './preview/api'
import type { BatchPreview } from './preview/schema'
import { lookupBatch, lookupBatchByKey } from './receipt/api'
import type { BatchReceipt } from './receipt/schema'
import { useBatchSubmission } from './receipt/useBatchSubmission'
import { batchInputError } from './request/input'
import { useBatchRead } from './useBatchRead'

type Report = { preview: BatchPreview } | { receipt: BatchReceipt }
type Notice = { text: string; error?: boolean }

export function useBatchEditor(base: string, initialInput: string) {
  const [input, setInput] = useState(initialInput)
  const [id, setID] = useState('')
  const [ready, setReady] = useState(false)
  const [report, setReport] = useState<Report>()
  const [notice, setNotice] = useState<Notice>()
  const showError = (text: string) => setNotice({ text, error: true })
  const { read, reading, cancel } = useBatchRead(showError)
  const submission = useBatchSubmission(base, (receipt, recovered) => {
    setReady(false)
    setID(receipt.id)
    setReport({ receipt })
    setNotice({ text: recovered ? translate('batches.admission.recovered') : translate('ui.the_batch_has_been_accepted_please_see_the_status') })
    clearSelection()
  }, showError)

  function edit(next: string) {
    cancel()
    setInput(next)
    setReady(false)
    setReport(undefined)
    setNotice(undefined)
  }

  async function preview() {
    const error = batchInputError(input)
    setReady(false)
    setReport(undefined)
    if (error) {
      setNotice({ text: error, error: true })
      return
    }
    setNotice(undefined)
    await read((signal) => previewBatch(base, input, signal), (result) => {
      const { uncertain } = submission.prepare(input)
      setReport({ preview: result })
      setReady(result.can_submit || uncertain)
      setNotice(uncertain
        ? { text: translate('ui.last_submission_pending_confirmation_retrieving_receipts_with_ori') }
        : { text: result.can_submit ? translate('ui.preview_is_approved_and_can_be_submitted') : translate('ui.please_deal_with_block_items_or_reduce_batches'), error: !result.can_submit })
    })
  }

  async function submit() {
    if (ready) await submission.submit(input)
  }

  function lookup(mode: 'id' | 'key', value: string) {
    const input = value.trim()
    if (!input) return
    setReady(false)
    setReport(undefined)
    setNotice(undefined)
    void read((signal) => mode === 'key' ? lookupBatchByKey(base, input, signal) : lookupBatch(base, input, signal), (receipt) => {
      setID(receipt.id)
      setReport({ receipt })
    })
  }

  return { input, id, busy: reading || submission.saving, ready, report, notice, edit, setID, preview, submit, lookup }
}
