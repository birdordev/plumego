import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DetailFields } from '../../../shared/components/DetailFields'
import { timestamp } from '../../../shared/display/time'
import { translate } from '../../../shared/i18n/runtime'
import { finishMaintenanceWindow, readMaintenanceWindow, startMaintenanceWindow } from './api'

export function MaintenanceWindowReceipt({ target, signal }: { target: string; signal: AbortSignal }) {
  const receipt = useResourceRead(target, readMaintenanceWindow, signal)
  return <>
    <p role="status">{translate('ui.kvm_maintenance_window_active')}</p>
    {receipt.state === 'loading' && <p role="status">{translate('ui.kvm_maintenance_loading')}</p>}
    {receipt.state === 'error' && <p role="alert" className="notice" data-error="true">{requestErrorMessage(receipt.error)}</p>}
    {receipt.state === 'ready' && <DetailFields fields={[
      [translate('ui.kvm_maintenance_window_id'), receipt.data.id],
      [translate('ui.kvm_maintenance_window_started'), timestamp(receipt.data.started_at)],
      [translate('ui.kvm_maintenance_window_operator'), receipt.data.started_by],
    ]} />}
  </>
}

export function MaintenanceWindowActions({ target, active, revision, signal, reload }: {
  target: string; active?: string; revision: number; signal: AbortSignal; reload: () => void
}) {
  const [confirmation, setConfirmation] = useState<string>()
  const [pending, setPending] = useState(false)
  const [error, setError] = useState<unknown>()
  const label = active ? translate('ui.kvm_maintenance_window_finish') : translate('ui.kvm_maintenance_window_start')

  async function submit(id: string) {
    setPending(true)
    setError(undefined)
    try {
      if (active) await finishMaintenanceWindow(target, id, revision, signal)
      else await startMaintenanceWindow(target, id, revision, signal)
      if (!signal.aborted) reload()
    } catch (failure) {
      if (!signal.aborted) {
        setError(failure)
        setPending(false)
      }
    }
  }

  if (confirmation === undefined) {
    return <button type="button" onClick={() => setConfirmation(active ?? crypto.randomUUID())}>{label}</button>
  }
  return <div>
    <p>{active ? translate('ui.kvm_maintenance_window_finish_prompt') : translate('ui.kvm_maintenance_window_start_prompt')}</p>
    {error !== undefined && <p role="alert" className="notice" data-error="true">{requestErrorMessage(error)}</p>}
    <div className="row-actions">
      <button type="button" className="primary" disabled={pending} onClick={() => void submit(confirmation)}>{label}</button>
      <button type="button" disabled={pending} onClick={() => { setError(undefined); setConfirmation(undefined) }}>{translate('ui.cancel')}</button>
    </div>
  </div>
}
