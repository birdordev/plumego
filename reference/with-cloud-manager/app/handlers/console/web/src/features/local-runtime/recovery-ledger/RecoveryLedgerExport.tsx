import { useEffect, useRef, useState } from 'react'
import { downloadBlob } from '@/shared/api/download'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { collectRecoveryReport } from './export'

export function RecoveryLedgerExport({ base, tenant, project, filters }: {
  base: string; tenant: string; project: string; filters: string
}) {
  const active = useRef<AbortController>(undefined)
  const [exporting, setExporting] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => () => active.current?.abort(), [])

  async function save() {
    if (active.current) return
    const job = new AbortController()
    active.current = job
    setExporting(true)
    setError('')
    try {
      const report = await collectRecoveryReport(base, { tenant, project }, filters, job.signal)
      job.signal.throwIfAborted()
      const blob = new Blob([JSON.stringify(report, null, 2) + '\n'], { type: 'application/json' })
      downloadBlob(blob, 'recovery-ledger-' + report.finished_at.slice(0, 10) + '.json')
    } catch (failure) {
      if (!job.signal.aborted) setError(requestErrorMessage(failure))
    } finally {
      if (active.current === job) {
        active.current = undefined
        setExporting(false)
      }
    }
  }

  return <>
    <button type="button" disabled={exporting} onClick={() => void save()}>{translate('recovery_ledger.export')}</button>
    {exporting ? <>
      <span role="status">{translate('recovery_ledger.export_pending')}</span>
      <button type="button" onClick={() => {
        active.current?.abort()
        active.current = undefined
        setExporting(false)
      }}>{translate('ui.cancel')}</button>
    </> : null}
    {error ? <p role="alert">{error}</p> : null}
  </>
}
