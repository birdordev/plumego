import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { ConsoleRequestError } from '../../../shared/api/requests'
import { DetailFields } from '../../../shared/components/DetailFields'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import { releasePlacement, reservePlacement } from '../provisioning/api'
import { submitColdMigration } from './api'
import { clearAttempt, saveAttempt } from './attempt'
import type { Attempt, Receipt } from './schema'

type Props = {
  target: string; sitePath: string; keyName: string; attempt: Attempt; stamp: number; signal: AbortSignal
  back: () => void; onSaved: (receipt: Receipt) => void
}

export default function MigrationSubmission({ target, sitePath, keyName, attempt, stamp, signal, back, onSaved }: Props) {
  const [current, setCurrent] = useState(attempt)
  const [failed, setFailed] = useState(false)
  const { busy, run } = useDetailAction(stamp)
  const { source, host, image, verified } = current

  function confirm() {
    void run(async () => {
      let request = { ...current, started: true }
      saveAttempt(keyName, request)
      setCurrent(request)
      setFailed(false)
      try {
        if (host && !request.placement) {
          const hold = await reservePlacement(sitePath, request.id, {
            ...source.vm.capacity, network: source.vm.network, required_host: host.id, storage_pool: host.storage_pool,
            shared_storage_pool_id: host.shared_storage_pool_id, ttl_seconds: 900,
            placement_group: source.vm.placement_group,
            ipv4: source.mode === 'cold' ? source.vm.ipv4 : undefined,
            evacuation_vm_id: source.mode === 'evacuation' ? source.vm.id : undefined,
          }, signal)
          request = { ...request, placement: hold.id }
          saveAttempt(keyName, request)
          setCurrent(request)
          if (hold.host !== host.id || hold.site !== host.site || (hold.ipv4 ?? '') !== (source.mode === 'cold' ? source.vm.ipv4 ?? '' : '')) {
            setFailed(true)
            throw new Error(translate('ui.target_reservation_does_not_match_the_selected_host_or_original_i'))
          }
        }
        const receipt = await submitColdMigration(target, request, signal)
        clearAttempt(keyName, request.id)
        return receipt
      } catch (error) {
        if (error instanceof ConsoleRequestError && [400, 409, 412, 413, 415].includes(error.status)) setFailed(true)
        throw error
      }
    }, onSaved)
  }

  return <>
    <DetailFields fields={[
      [translate('ui.virtual_machine'), source.vm.id], [translate('ui.original_vm_version'), source.vm.revision], [translate('ui.host'), source.vm.host],
      [translate('ui.source_fencing_generation'), source.source_fence_generation], [translate('ui.target_host'), host?.id ?? translate('ui.autolocation_of_other_malfunctioned_domains')],
      [translate('ui.original_ipv4'), source.vm.ipv4], [translate('ui.backup_image'), image], [translate('ui.verify_backup_reply'), verified ? translate('ui.request_for_a_valid_reply') : translate('ui.check_by_site')],
      [translate('ui.target_reserved'), current.placement],
    ]} />
    <div className="row-actions">
      <button type="button" disabled={busy} className="primary" onClick={confirm}>{source.mode === 'cold' ? translate('ui.confirm_cold_migration_request') : translate('ui.confirm_single_vm_evacuation_request')}</button>
      <button type="button" disabled={busy} onClick={back}>{translate('ui.return_migration_log')}</button>
      {(!current.started || failed) && <button type="button" disabled={busy} onClick={() => void run(async () => {
        if (current.placement) await releasePlacement(sitePath + '/placements/' + encodeURIComponent(current.placement), signal)
        clearAttempt(keyName, attempt.id)
      }, back)}>{current.placement ? translate('ui.end_failed_application_and_release_reservation') : translate('ui.discard_the_migration_draft')}</button>}
    </div>
  </>
}
