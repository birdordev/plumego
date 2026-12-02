import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { DetailFields } from '../../../shared/components/DetailFields'
import { timestamp } from '../../../shared/display/time'
import { request } from '../../session/client'
import type { Asset } from '../types'
import { showDatabaseRecovery } from './recovery'
import { showExistingSQLServerRecovery, supportsExistingSQLServerRecovery } from './existing-sqlserver-recovery'
import { recoveryPlacement } from './recovery-placement'
import { databaseRestoreWindowsSchema } from './schema'
import './restore-windows.css'

type Props = { target: string; asset: Asset; canExecute: boolean; signal: AbortSignal }
const read = (target: string, signal: AbortSignal) => request(target, { signal }, databaseRestoreWindowsSchema)
const formatUTC = (date: string) => date.replace('T', ' ').replace(/Z$/, '')

export default function DatabaseRestoreWindowsPanel(props: Props) {
  const [reload, setReload] = useState(0)
  return <div className="database-restore-windows">
    <RestoreWindows key={reload} {...props} />
    <button type="button" onClick={() => setReload((value) => value + 1)}>{translate('ui.reread_snapshot')}</button>
  </div>
}

function RestoreWindows({ target, asset, canExecute, signal }: Props) {
  const result = useResourceRead(target, read, signal)
  if (result.state === 'loading') return <p role="status">{translate('ui.reading_recoverable_time')}</p>
  if (result.state === 'error') {
    if (result.error instanceof ConsoleRequestError && result.error.status === 404) {
      return <p role="status">{translate('ui.no_recovery_time_snapshots_are_currently_available')}</p>
    }
    return <p role="alert">{requestErrorMessage(result.error)}</p>
  }
  const snapshot = result.data
  const editable = canExecute && asset.ownership_revision > 0 && snapshot.windows.length > 0
  const placement = editable && snapshot.scope === 'instance' ? recoveryPlacement(asset) : undefined
  const useExisting = editable && snapshot.scope === 'source_instance' && supportsExistingSQLServerRecovery(asset)
  return <>
    <DetailFields fields={[
      [translate('ui.instances_of_databases'), asset.name], [translate('ui.observation_time'), timestamp(snapshot.observed_at)],
      [translate('ui.scope_of_vendor_reporting'), snapshot.scope === 'source_instance' ? translate('ui.source_instance_restore_window') : translate('ui.instance')],
    ]} />
    {snapshot.windows.length ? <ConsoleTable columns={[translate('ui.start_time_utc'), translate('ui.end_time_utc')]}
      rows={snapshot.windows.map((window, index) => ({
        key: window.start_at + '/' + window.end_at + '/' + index,
        cells: [
          <time dateTime={window.start_at}>{formatUTC(window.start_at)}</time>,
          <time dateTime={window.end_at}>{formatUTC(window.end_at)}</time>,
        ],
      }))} /> : <p>{translate('ui.there_is_no_recovery_time_frame_for_the_manufacturer_s_current_re')}</p>}
    {placement
      ? <button type="button" onClick={() => showDatabaseRecovery(asset, { kind: 'time', snapshot }, placement)}>{translate('ui.request_to_resume_to_new_instance')}</button>
      : null}
    {useExisting && <button type="button" onClick={() => showExistingSQLServerRecovery(asset, { kind: 'time', snapshot })}>
      {translate('ui.sqlserver_recovery_existing_title')}
    </button>}
  </>
}
