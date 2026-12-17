import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { LocalResource } from '../api'
import { mysqlArchiveStates } from './archive-states'
import { dateText } from '../format'

const counts = new Intl.NumberFormat(consoleLocale)

export function MySQLArchiveStatusPanel({
  resources, current, openDiagnostics,
}: { resources: LocalResource[]; current: boolean; openDiagnostics?: (id: string) => void }) {
  const rows = resources.flatMap((item) => {
    if (item.kind !== 'mysql-binlog-archive' || !item.mysql_binlog) return []
    const { status, report, max_status_age_seconds, max_backlog_age_seconds } = item.mysql_binlog
    const now = Date.now()
    const backlogAge = report?.backlog_since ? now - Date.parse(report.backlog_since) : 0
    let label = status === 'missing' ? mysqlArchiveStates.missing : mysqlArchiveStates.unreadable
    if (!current) label = translate('protection_status.stale')
    else if (report) {
      const checkAge = now - Date.parse(report.checked_at)
      if (checkAge < 0 || checkAge >= max_status_age_seconds * 1000) label = mysqlArchiveStates.stale
      else if (report.health === 'healthy' && report.state === 'backlog') {
        label = backlogAge >= max_backlog_age_seconds * 1000 ? mysqlArchiveStates.lagging : mysqlArchiveStates.backlog
      } else label = mysqlArchiveStates[report.health]
    }
    return [{ key: item.id, cells: [
      <>{item.name}{openDiagnostics && <div><button type="button" onClick={() => openDiagnostics(item.id)}>
        {translate('diagnostics.archive_timeline')}
      </button></div>}</>, label, dateText(report?.checked_at), dateText(report?.last_caught_up_at),
      dateText(report?.backlog_since), report?.state === 'backlog' ? counts.format(report.pending_logs) : undefined] }]
  })
  if (!rows.length) return null
  return <section>
    <h3>{translate('mysql_archive.title')}</h3>
    <ConsoleTable columns={[translate('ui.name'), translate('ui.status'), translate('mysql_archive.checked_at'),
      translate('mysql_archive.last_caught_up'), translate('mysql_archive.backlog_since'), translate('mysql_archive.pending_logs')]} rows={rows} />
  </section>
}
