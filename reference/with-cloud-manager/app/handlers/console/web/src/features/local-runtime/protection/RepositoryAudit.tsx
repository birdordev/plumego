import type { z } from 'zod'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import { dateText } from '../format'
import type { repositoryAudit } from './schema'

const bytes = new Intl.NumberFormat(consoleLocale, { style: 'unit', unit: 'byte' })

export function RepositoryAudit({ audit, current }: { audit: z.infer<typeof repositoryAudit>; current: boolean }) {
  const u = audit.usage
  const stale = !current || Date.now() - Date.parse(audit.checked_at) > 24 * 3600000
  const total = u ? BigInt(u.published_bytes) + BigInt(u.staged_bytes) + BigInt(u.retired_bytes) : 0n
  const full = u && ((!!u.max_snapshots && u.snapshots >= u.max_snapshots) ||
    (u.max_bytes !== '0' && total >= BigInt(u.max_bytes)))
  const unlimited = translate('protection_status.unlimited')
  return <details>
    <summary>{translate('protection_status.audit', dateText(audit.checked_at))}
      {stale && <div>{translate('protection_status.audit_stale')}</div>}
      {audit.state === 'running' && <div>{translate('protection_status.auditing')}</div>}
      {audit.state === 'failed' && <div role="alert">{translate('protection_status.audit_failed')}</div>}
      {full && <div role="alert">{translate('protection_status.full')}</div>}
      {!!u?.unresolved_protected && <div role="alert">{translate('protection_status.prevented', u.unresolved_protected)}</div>}
    </summary>
    {u && <>
      <div>{translate('protection_status.capacity', bytes.format(total),
        u.max_bytes === '0' ? unlimited : bytes.format(BigInt(u.max_bytes)))}</div>
      <div>{translate('protection_status.quantity', u.snapshots, u.max_snapshots || unlimited)}</div>
      <div>{translate('protection_status.breakdown', bytes.format(BigInt(u.published_bytes)),
        bytes.format(BigInt(u.staged_bytes)), bytes.format(BigInt(u.retired_bytes)))}</div>
      {u.retention ? <>
        <div>{translate('protection_status.kept', u.protected, u.unverified)}</div>
        <div>{translate('protection_status.reclaim', u.candidates, u.pending_reclaim, u.blocked_reclaim)}</div>
      </> : <div>{translate('protection_status.no_retention')}</div>}
    </>}
  </details>
}
