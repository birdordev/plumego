import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DetailFields } from '../../../shared/components/DetailFields'
import { timestamp } from '../../../shared/display/time'
import { translate } from '../../../shared/i18n/runtime'
import type { HostDetail } from '../schema'
import { maintenanceWindowPath, readMaintenance } from './api'
import { MaintenanceWindowActions, MaintenanceWindowReceipt } from './MaintenanceWindow'

export function MaintenanceReadiness({ target, host, signal, admin, reload }: {
  target: string; host: HostDetail; signal: AbortSignal; admin: boolean; reload: () => void
}) {
  const result = useResourceRead(target, readMaintenance, signal)
  if (result.state === 'loading') return <p role="status">{translate('ui.kvm_maintenance_loading')}</p>
  if (result.state === 'error') return <p role="alert" className="notice" data-error="true">{requestErrorMessage(result.error)}</p>
  const data = result.data
  if (data.host_revision !== host.revision || data.host_generation !== host.generation) {
    return <p role="status">{translate('ui.kvm_maintenance_refresh')}</p>
  }
  return <section aria-label={translate('ui.kvm_maintenance_readiness')}>
    <h3>{translate('ui.kvm_maintenance_readiness')}</h3>
    <DetailFields fields={[
      [translate('ui.status'), data.ready ? translate('ui.kvm_maintenance_ready') : translate('ui.kvm_maintenance_blocked')],
      [translate('ui.kvm_maintenance_checked'), timestamp(data.checked_at)],
      [translate('ui.kvm_maintenance_empty_inventory'), data.empty_inventory_at ? timestamp(data.empty_inventory_at) : translate('ui.kvm_maintenance_missing_inventory')],
      [translate('ui.kvm_maintenance_vms'), data.active_vms],
      [translate('ui.kvm_maintenance_placements'), data.open_placements],
      [translate('ui.kvm_maintenance_live_migrations'), data.live_migrations],
      [translate('ui.kvm_maintenance_cold_migrations'), data.cold_migrations],
      [translate('ui.kvm_maintenance_evacuation_cleanup'), data.evacuation_cleanup],
      [translate('ui.kvm_maintenance_volume_cleanup'), data.volume_cleanups],
    ]} />
    {data.active_maintenance_id && <MaintenanceWindowReceipt target={maintenanceWindowPath(target, data.active_maintenance_id)} signal={signal} />}
    {data.reboot_required && <p role="status">{data.reboot_observed
      ? translate('ui.kvm_maintenance_reboot_observed') : data.reboot_armed
        ? translate('ui.kvm_maintenance_reboot_waiting') : translate('ui.kvm_maintenance_reboot_arming')}</p>}
    {admin && data.ready && (!data.reboot_required || data.reboot_observed) &&
      <MaintenanceWindowActions key={data.host_revision} target={target} active={data.active_maintenance_id}
        bootObserved={data.boot_observed === true} revision={data.host_revision} signal={signal} reload={reload} />}
  </section>
}
