import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { LocalResource } from '../api'
import { dateText } from '../format'

const counts = new Intl.NumberFormat(consoleLocale)
const stateLabels = {
  healthy: translate('postgres_wal.healthy'),
  backlog: translate('postgres_wal.backlog'),
  lagging: translate('postgres_wal.lagging'),
  disabled: translate('postgres_wal.disabled'),
  failed: translate('postgres_wal.failed'),
  awaiting_archive: translate('postgres_wal.awaiting_archive'),
  archive_unverified: translate('postgres_wal.archive_unverified'),
}

export function PostgresWALStatusPanel({ resources, current }: { resources: LocalResource[]; current: boolean }) {
  const now = Date.now()
  const rows = resources.flatMap((item) => {
    if (item.kind !== 'postgres-wal-archive' || !item.postgres_wal) return []
    const observation = item.postgres_wal
    const report = observation.status === 'observed' ? observation.report : undefined
    let state = report?.state
    if (state === 'backlog' && report?.oldest_pending_at &&
        now - Date.parse(report.oldest_pending_at) >= observation.max_backlog_age_seconds * 1000) state = 'lagging'
    const sampleAge = report ? now - Date.parse(report.checked_at) : 0
    const label = !current || sampleAge < 0 || sampleAge >= 120_000 ? translate('protection_status.stale') :
      state ? stateLabels[state] : translate('postgres_wal.unavailable')
    return [{ key: item.id, cells: [item.name, label, dateText(report?.checked_at), dateText(report?.last_archived_at),
      dateText(report?.last_failed_at), dateText(report?.oldest_pending_at), report && counts.format(report.pending_files)] }]
  })
  if (!rows.length) return null
  return <section>
    <h3>{translate('postgres_wal.title')}</h3>
    <ConsoleTable columns={[translate('ui.name'), translate('ui.status'), translate('postgres_wal.checked_at'),
      translate('postgres_wal.last_archived_at'), translate('postgres_wal.last_failed_at'),
      translate('postgres_wal.oldest_pending_at'), translate('postgres_wal.pending_files')]} rows={rows} />
  </section>
}
