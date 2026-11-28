import { translate } from '../../shared/i18n/runtime'
import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '../../shared/api/requests'
import { downloadBlob } from '../../shared/api/download'
import { request } from '../session/client'
import { setWorkspaceNotice } from '../../shared/feedback/notice'
import { auditCollection } from './collection'

export function AuditExport() {
  const [downloading, setDownloading] = useState(false)
  const active = useRef<AbortController>(undefined)

  useEffect(() => () => active.current?.abort(), [])

  async function exportAudit() {
    const { scope, filters } = auditCollection.snapshot()
    if (!scope || active.current) return
    const controller = new AbortController()
    const { signal } = controller
    const isCurrent = () => {
      const current = auditCollection.snapshot()
      return !signal.aborted && current.scope === scope && current.filters === filters
    }
    active.current = controller
    setDownloading(true)
    try {
      const blob = await request(scope.base + '/audit/export' + (filters ? '?' + filters : ''), { csv: true, signal })
      if (isCurrent()) downloadBlob(blob, 'project-audit.csv')
    } catch (error) {
      if (isCurrent()) setWorkspaceNotice(requestErrorMessage(error), true)
    } finally {
      active.current = undefined
      if (!signal.aborted) setDownloading(false)
    }
  }

  return <button id="audit-export" type="button" disabled={downloading} onClick={() => void exportAudit()}>{translate('ui.download_audit_csv')}</button>
}
