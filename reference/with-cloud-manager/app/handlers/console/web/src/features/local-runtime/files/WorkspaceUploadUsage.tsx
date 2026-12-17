import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import { pruneWorkspaceUploads, type WorkspaceUploadQuota } from './workspace-upload-quota'

const bytes = new Intl.NumberFormat(consoleLocale, { style: 'unit', unit: 'byte' })

export function WorkspaceUploadUsage({ target, usage, stale, reload }: {
  target: string; usage: NonNullable<WorkspaceUploadQuota['usage']>; stale: boolean; reload: () => void
}) {
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const [receipt, setReceipt] = useState('')
  const available = usage.expired > 0 || usage.reclaimable > 0

  async function prune() {
    if (pending || stale || !available || !window.confirm(translate('upload_quota.confirm'))) return
    setPending(true)
    setError('')
    setReceipt('')
    try {
      const result = await pruneWorkspaceUploads(target)
      setReceipt(translate('upload_quota.pruned', result.expired, result.terminal_parts))
      reload()
    } catch (failure) {
      setError(requestErrorMessage(failure))
    } finally {
      setPending(false)
    }
  }

  return <section>
    <p>{translate('upload_quota.stages', usage.queued, usage.queue_limit, usage.transferring, usage.ready, usage.submitted)}</p>
    <p>{translate('upload_quota.reclaimable', usage.expired, usage.reclaimable, bytes.format(usage.reclaimable_bytes))}</p>
    <div className="row-actions">
      <button type="button" disabled={pending} onClick={reload}>{translate('upload_quota.refresh')}</button>
      <button type="button" disabled={pending || stale || !available} onClick={() => void prune()}>
        {translate('upload_quota.prune')}
      </button>
    </div>
    {receipt && <p role="status">{receipt}</p>}
    {error && <p role="alert">{error}</p>}
  </section>
}
