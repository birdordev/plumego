import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { DetailFields } from '../../../shared/components/DetailFields'
import { formatNumber } from '../../../shared/display/number'
import { timestamp } from '../../../shared/display/time'
import { request } from '../../session/client'
import { databaseBackupPageSchema, type DatabaseBackupPage } from './schema'

type Props = { target: string; name: string; signal: AbortSignal }
type Position = { offset: number; stamp?: string }
const firstPage: Position = { offset: 0 }
const kinds = { full: translate('ui.full'), incremental: translate('ui.incremental'), fragment: translate('ui.variance'), unknown: translate('ui.not_provided') }
const modes = { automatic: translate('ui.auto'), manual: translate('ui.manual'), unknown: translate('ui.not_provided') }
const statuses = { ready: translate('ui.completed'), pending: translate('ui.processing'), failed: translate('ui.failed'), deleting: translate('ui.deleting'), unknown: translate('ui.unknown') }
const read = (target: string, signal: AbortSignal) => request(target, { signal }, databaseBackupPageSchema)

export default function DatabaseBackupsPanel({ target, name, signal }: Props) {
  const [position, setPosition] = useState(firstPage)
  const [reload, setReload] = useState(0)
  const url = target + '&offset=' + position.offset + (position.stamp ? '&observed_at=' + encodeURIComponent(position.stamp) : '')
  const restart = () => {
    setPosition(firstPage)
    setReload((value) => value + 1)
  }
  return <>
    <BackupPage key={url + '/' + reload} target={url} signal={signal} name={name} offset={position.offset} move={setPosition} restart={restart} />
    <button type="button" onClick={restart}>{translate('ui.reread_snapshot')}</button>
  </>
}

function BackupPage({ target, name, signal, offset, move, restart }: Props &
  { offset: number; move: (position: Position) => void; restart: () => void }) {
  const result = useResourceRead<DatabaseBackupPage>(target, read, signal)
  if (result.state === 'loading') return <p role="status">{translate('ui.reading_backup_snapshots')}</p>
  if (result.state === 'error') {
    const error = result.error
    if (error instanceof ConsoleRequestError && error.status === 404) return <p role="status">{translate('ui.no_backup_snapshots_are_currently_available')}</p>
    if (error instanceof ConsoleRequestError && error.status === 409) return <p role="status">{translate('ui.backup_snapshot_updated')}<button type="button" onClick={restart}>{translate('ui.back_to_home')}</button></p>
    return <p role="alert">{requestErrorMessage(error)}</p>
  }
  const page = result.data
  return <>
    <DetailFields fields={[
      [translate('ui.instances_of_databases'), name], [translate('ui.observation_time'), timestamp(page.observed_at)],
      [translate('ui.query_range'), translate('ui.database_backup_query_window', timestamp(page.window_start), timestamp(page.window_end))],
      [translate('ui.number_of_backups'), page.total],
    ]} />
    {page.backups.length ? <ConsoleTable columns={[translate('ui.backup_id'), translate('ui.type'), translate('ui.modalities'), translate('ui.status'), translate('ui.start_time'), translate('ui.end_time_f5027644'), translate('ui.size')]}
      rows={page.backups.map((backup) => ({
        key: backup.id,
        cells: [backup.id, kinds[backup.kind], modes[backup.mode], statuses[backup.status],
          timestamp(backup.started_at), backup.ended_at ? timestamp(backup.ended_at) : undefined,
          backup.size_bytes === undefined ? undefined : formatNumber(BigInt(backup.size_bytes)) + ' B'],
      }))} /> : <p>{translate('ui.there_is_no_backup_record_in_this_query_window')}</p>}
    {offset > 0 ? <button type="button" onClick={() => move({ offset: Math.max(0, offset - 50), stamp: page.observed_at })}>{translate('ui.previous_page')}</button> : null}
    {page.next_offset !== undefined ? <button type="button" onClick={() => move({ offset: page.next_offset ?? 0, stamp: page.observed_at })}>{translate('ui.next_page')}</button> : null}
  </>
}
