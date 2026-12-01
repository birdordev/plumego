import { translate } from '../../../shared/i18n/runtime'
import { useState, type ReactNode } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DetailFields } from '../../../shared/components/DetailFields'
import { timestamp } from '../../../shared/display/time'

type Snapshot = {
  observed_at: string; window_start: string; window_end: string; total: number; next_offset?: number
}
type Props<Page extends Snapshot> = {
  target: string; name: string; nameLabel: string; signal: AbortSignal
  read: (target: string, signal: AbortSignal) => Promise<Page>
  renderRecords: (page: Page) => ReactNode
}
type Position = { offset: number; stamp?: string }
const firstPage: Position = { offset: 0 }
export function BackupSnapshotPanel<Page extends Snapshot>(props: Props<Page>) {
  const { target } = props
  const [position, setPosition] = useState(firstPage)
  const [reload, setReload] = useState(0)
  const url = target + '&offset=' + position.offset + (position.stamp ? '&observed_at=' + encodeURIComponent(position.stamp) : '')
  const restart = () => {
    setPosition(firstPage)
    setReload((value) => value + 1)
  }
  return <>
    <BackupPage key={url + '/' + reload} {...props} target={url} offset={position.offset} move={setPosition} restart={restart} />
    <button type="button" onClick={restart}>{translate('ui.reread_snapshot')}</button>
  </>
}

function BackupPage<Page extends Snapshot>({ target, name, nameLabel, read, signal, renderRecords, offset, move, restart }: Props<Page> &
  { offset: number; move: (position: Position) => void; restart: () => void }) {
  const result = useResourceRead<Page>(target, read, signal)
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
      [nameLabel, name], [translate('ui.observation_time'), timestamp(page.observed_at)],
      [translate('ui.query_range'), translate('ui.database_backup_query_window', timestamp(page.window_start), timestamp(page.window_end))],
      [translate('ui.number_of_backups'), page.total],
    ]} />
    {page.total ? renderRecords(page) : <p>{translate('ui.there_is_no_backup_record_in_this_query_window')}</p>}
    {offset > 0 ? <button type="button" onClick={() => move({ offset: Math.max(0, offset - 50), stamp: page.observed_at })}>{translate('ui.previous_page')}</button> : null}
    {page.next_offset !== undefined ? <button type="button" onClick={() => move({ offset: page.next_offset ?? 0, stamp: page.observed_at })}>{translate('ui.next_page')}</button> : null}
  </>
}
