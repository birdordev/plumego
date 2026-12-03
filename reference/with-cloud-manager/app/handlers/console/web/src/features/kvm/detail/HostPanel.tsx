import { translate } from '../../../shared/i18n/runtime'
import { formatList } from '../../../shared/display/list'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DetailFields } from '../../../shared/components/DetailFields'
import { timestamp } from '../../../shared/display/time'
import { readHost } from '../api'
import { hostStatus } from '../labels'
import { MaintenanceReadiness } from '../maintenance/MaintenanceReadiness'
import { capacityFields } from './capacity'

export default function HostPanel({ target, signal, reload, onFence, onCleanups, admin }: {
  target: string; signal: AbortSignal; reload: () => void; onFence: () => void; onCleanups: () => void; admin: boolean
}) {
  const result = useResourceRead(target, readHost, signal)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_host')}</p>
  if (result.state === 'error') return <>
    <p role="alert" className="notice" data-error="true">{requestErrorMessage(result.error)}</p>
    <button type="button" onClick={reload}>{translate('ui.try_again')}</button>
  </>
  const host = result.data
  return <>
    <DetailFields fields={[
      [translate('ui.cebu_host'), host.id], [translate('ui.site'), host.site], ['UUID', host.uuid], [translate('ui.status'), hostStatus(host)],
      [translate('ui.fault_fields'), host.failure_domain], [translate('ui.it_s_been_reported_recently'), timestamp(host.reported_at)],
      [translate('ui.agent_subject'), host.agent], [translate('ui.proxy_substitute'), host.generation], [translate('ui.version_5f76b2bf'), host.revision],
      [translate('ui.network'), formatList(host.networks)], [translate('ui.local_storage_pool'), host.storage_pool], [translate('ui.shared_storage_pool'), host.shared_storage_pool_id],
      ...capacityFields(host.capacity),
    ]} />
    {host.draining && <MaintenanceReadiness target={target} host={host} signal={signal} admin={admin} reload={reload} />}
    <div className="row-actions">
      <button type="button" onClick={onFence}>{translate('ui.host_fencing_and_rejoin')}</button>
      <button type="button" onClick={onCleanups}>{translate('ui.view_retention_volume_cleanup_tasks')}</button>
      <button type="button" onClick={reload}>{translate('ui.refresh_details')}</button>
    </div>
  </>
}
