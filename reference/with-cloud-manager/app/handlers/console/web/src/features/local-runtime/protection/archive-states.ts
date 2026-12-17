import { translate } from '@/shared/i18n/runtime'

export const mysqlArchiveStates = {
  healthy: translate('mysql_archive.caught_up'),
  lagging: translate('mysql_archive.lagging'),
  failed: translate('mysql_archive.failed'),
  stale: translate('mysql_archive.stale'),
  missing: translate('mysql_archive.missing'),
  unreadable: translate('mysql_archive.unreadable'),
  backlog: translate('mysql_archive.backlog'),
  caught_up: translate('mysql_archive.caught_up'),
}

export const postgresWALStates = {
  stale: translate('postgres_wal.stale'),
  healthy: translate('postgres_wal.healthy'),
  backlog: translate('postgres_wal.backlog'),
  lagging: translate('postgres_wal.lagging'),
  disabled: translate('postgres_wal.disabled'),
  failed: translate('postgres_wal.failed'),
  awaiting_archive: translate('postgres_wal.awaiting_archive'),
  archive_unverified: translate('postgres_wal.archive_unverified'),
  unavailable: translate('postgres_wal.unavailable'),
}
