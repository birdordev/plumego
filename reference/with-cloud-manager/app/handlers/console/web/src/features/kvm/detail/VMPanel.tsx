import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DetailFields } from '../../../shared/components/DetailFields'
import { setDetailNotice } from '../../../shared/detail/store'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import type { Project } from '../../session/store'
import { changeVM, readVM, type VMAction } from '../api'
import { openColdMigrations } from '../cold-migration/open'
import { openVMHistory } from '../history/open'
import { placementPolicyLabels, vmStatus } from '../labels'
import { openLiveMigrations } from '../live-migration/open'
import type { VMDetail } from '../schema'
import { openVMVolumes } from '../volume-cleanup/open'
import { capacityFields } from './capacity'
import { actionDescription, actionLabels, availableActions } from './vm-actions'

type Props = {
  base: string; target: string; site: string; sitePath: string; role: Project['role']; stamp: number; signal: AbortSignal
  reload: () => void; onChanged: () => Promise<void>; back?: () => void
}

export default function VMPanel({ base, target, site, sitePath, role, stamp, signal, reload, onChanged, back }: Props) {
  const result = useResourceRead(target, readVM, signal)
  const [saved, setSaved] = useState<VMDetail>()
  const [action, setAction] = useState<VMAction>()
  const { busy, run } = useDetailAction(stamp)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_virtual_machines')}</p>
  if (result.state === 'error') return <>
    <p role="alert" className="notice" data-error="true">{requestErrorMessage(result.error)}</p>
    <button type="button" onClick={reload}>{translate('ui.try_again')}</button>
  </>
  const vm = saved ?? result.data

  function confirm(next: VMAction) {
    setAction(undefined)
    void run(() => changeVM(target, next, vm.revision, signal), (updated) => {
      setSaved(updated)
      setDetailNotice(stamp, translate('ui.vm_state_updated', vmStatus(updated.state)))
      void onChanged()
    })
  }

  return <>
    <DetailFields fields={[
      [translate('ui.virtual_machine'), vm.id], [translate('ui.site'), site], [translate('ui.cebu_host'), vm.host], [translate('ui.status'), vmStatus(vm.state)], [translate('ui.version_5f76b2bf'), vm.revision],
      [translate('ui.place_id'), vm.placement_id], [translate('ui.proxy_substitute'), vm.generation], [translate('ui.recent_observations'), vm.observation],
      [translate('ui.network'), vm.network], ['IPv4', vm.ipv4], ['MAC', vm.mac],
      [translate('ui.kvm_placement_group'), vm.placement_group?.id],
      [translate('ui.kvm_placement_group_policy'), vm.placement_group && placementPolicyLabels[vm.placement_group.policy]],
      [translate('ui.local_storage_pool'), vm.storage_pool], [translate('ui.shared_storage_pool'), vm.shared_storage_pool_id], [translate('ui.start_volume'), vm.boot_volume], [translate('ui.image'), vm.image_id],
      ...capacityFields(vm.capacity),
    ]} />
    {action ? <section aria-label={translate('ui.confirm_kvm_operations')}>
      <p>{actionDescription(action, vm.state)}</p>
      <div className="row-actions">
        <button className="primary" type="button" onClick={() => confirm(action)}>{translate('ui.confirm_named_action', actionLabels[action])}</button>
        <button type="button" autoFocus onClick={() => setAction(undefined)}>{translate('ui.cancel')}</button>
      </div>
    </section> : <div className="row-actions">
      {availableActions(role, vm.state).map((next) => <button type="button" key={next} disabled={busy}
        onClick={() => { setDetailNotice(stamp); setAction(next) }}>{actionLabels[next]}</button>)}
      <button type="button" disabled={busy} onClick={() => openLiveMigrations({
        target, sitePath, vm, role, backToVM: () => { void onChanged(); reload() },
      })}>{translate('ui.real_time_migration')}</button>
      <button type="button" disabled={busy} onClick={() => openColdMigrations({ base, target, site, sitePath, role,
        backToVM: () => { void onChanged(); reload() },
      })}>{translate('ui.cold_migration_and_single_plane_evacuation')}</button>
      <button type="button" disabled={busy} onClick={() => openVMVolumes({ target, sitePath, role, back: reload })}>{translate('ui.retain_volume_and_clean_history')}</button>
      <button type="button" disabled={busy} onClick={() => openVMHistory(target, vm.id, reload)}>{translate('kvm.history.title')}</button>
      <button type="button" disabled={busy} onClick={reload}>{translate('ui.refresh_details')}</button>
      {back && <button type="button" disabled={busy} onClick={back}>{translate('ui.back_to_host_fencing')}</button>}
    </div>}
  </>
}
