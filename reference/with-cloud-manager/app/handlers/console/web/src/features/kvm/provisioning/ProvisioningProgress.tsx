import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { ConsoleRequestError } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DetailFields } from '../../../shared/components/DetailFields'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import { timestamp } from '../../../shared/display/time'
import { placementPolicyLabels } from '../labels'
import { readProvisioning, releasePlacement, reservePlacement, submitVM } from './api'
import { clearDraft, saveDraft } from './draft'
import type { Draft } from './schema'

type Props = {
  draft: Draft; storageKey: string; sitePath: string; stamp: number; signal: AbortSignal
  resume: (draft: Draft) => void; restart: () => void; openVM: (id: string) => void
}

export default function ProvisioningProgress(props: Props) {
  return props.draft.placement ? <PlacementProgress {...props} placement={props.draft.placement} /> : <ReserveProgress {...props} />
}

function DraftFields({ draft: { site, request, boot } }: { draft: Draft }) {
  const group = request.placement_group
  return <DetailFields fields={[
    [translate('ui.site'), site], [translate('ui.cebu_host'), request.required_host], [translate('ui.network'), request.network],
    [translate('ui.storage_pool'), request.shared_storage_pool_id ?? request.storage_pool],
    ['vCPU', request.vcpu], [translate('ui.memory_mib'), request.memory_mib], [translate('ui.disk_mib'), request.disk_mib],
    [translate('ui.kvm_placement_group'), group?.id],
    [translate('ui.kvm_placement_group_policy'), group && placementPolicyLabels[group.policy]],
    [boot.kind === 'image' ? translate('ui.image') : translate('ui.preset_start_paper'), boot.id], [translate('ui.specify_ipv4'), request.ipv4 || undefined],
  ]} />
}

function ReserveProgress({ draft, storageKey, sitePath, stamp, signal, resume, restart }: Props) {
  const { busy, run } = useDetailAction(stamp)
  const [started, setStarted] = useState(draft.attempted)
  const [resettable, setResettable] = useState(false)

  function reserve() {
    void run(async () => {
      const pending = { ...draft, attempted: true }
      saveDraft(storageKey, pending)
      setStarted(true)
      setResettable(false)
      try {
        const held = await reservePlacement(sitePath, pending.key, pending.request, signal)
        if (held.site !== draft.site || held.host !== draft.request.required_host || !matchesGroup(draft, held.placement_group)) {
          throw new Error(translate('ui.the_reservation_does_not_correspond_to_the_original_application'))
        }
        const updated = { ...pending, placement: held.id }
        saveDraft(storageKey, updated)
        return updated
      } catch (error) {
        if (error instanceof ConsoleRequestError && [400, 409, 413, 415].includes(error.status)) setResettable(true)
        throw error
      }
    }, resume)
  }

  return <>
    <DraftFields draft={draft} />
    <p>{translate('ui.the_reservation_expires_after_five_minutes_once_reserved_either_s')}</p>
    <div className="row-actions">
      <button type="button" className="primary" disabled={busy} onClick={reserve}>{started ? translate('ui.re_test_the_application_for_retention') : translate('ui.reserved_capacity')}</button>
      {(!started || resettable) && <button type="button" disabled={busy} onClick={() => void run(
        async () => clearDraft(storageKey, draft.key), restart,
      )}>{translate('ui.backtoreconfigure')}</button>}
    </div>
  </>
}

const placementLabels = { held: translate('ui.capacity_reserved'), bound: translate('ui.other_organiser'), expired: translate('ui.preserve_expired'), released: translate('ui.retention_released') }

function matchesGroup(draft: Draft, actual: Draft['request']['placement_group']) {
  const expected = draft.request.placement_group
  return actual?.id === expected?.id && actual?.policy === expected?.policy
}

function PlacementProgress({ draft, placement, storageKey, sitePath, stamp, signal, resume, restart, openVM }: Props & { placement: string }) {
  const target = sitePath + '/placements/' + encodeURIComponent(placement)
  const result = useResourceRead(target, readProvisioning, signal)
  const { busy, run } = useDetailAction(stamp)
  const refresh = () => resume(draft)

  function finish(id: string) {
    void run(async () => { clearDraft(storageKey, draft.key); return id }, openVM)
  }

  if (result.state !== 'ready') return <>
    <p role="status">{result.state === 'error' ? translate('ui.reservation_status_load_failed') : translate('ui.checking_original_presets_and_creating_returns')}</p>
    <button type="button" onClick={refresh}>{translate('ui.refresh_application_status')}</button>
  </>
  const { placement: held, vm_id: vm } = result.data
  if (held.id !== placement || held.site !== draft.site || !matchesGroup(draft, held.placement_group)) {
    return <p role="alert">{translate('ui.the_reservation_does_not_correspond_to_the_original_application')}</p>
  }
  const available = held.state === 'held' && !vm

  return <>
    <DraftFields draft={draft} />
    <DetailFields fields={[
      [translate('ui.place_id'), held.id], [translate('ui.status'), vm ? translate('ui.submitted_virtual_machine_created') : placementLabels[held.state]],
      [translate('ui.pre_set_due'), timestamp(held.expires_at)], [translate('ui.distribution_ipv4'), held.ipv4], ['MAC', held.mac], [translate('ui.virtual_machine_id'), vm],
    ]} />
    <div className="row-actions">
      <button type="button" disabled={busy} onClick={refresh}>{translate('ui.refresh_application_status')}</button>
      {available && <>
        <button type="button" className="primary" disabled={busy} onClick={() => void run(async () => {
          const created = await submitVM(sitePath, placement, draft.boot, signal)
          clearDraft(storageKey, draft.key)
          return created.id
        }, openVM)}>{translate('ui.submission_for_creation_approval')}</button>
        <button type="button" disabled={busy} onClick={() => void run(() => releasePlacement(target, signal), refresh)}>{translate('ui.release_this_reservation')}</button>
      </>}
      {vm && <button type="button" className="primary" disabled={busy} onClick={() => finish(vm)}>{translate('ui.open_submitted_virtual_machine')}</button>}
      {!vm && (held.state === 'expired' || held.state === 'released') && <button type="button" disabled={busy} onClick={() => void run(
        async () => clearDraft(storageKey, draft.key), restart,
      )}>{translate('ui.start_new_create')}</button>}
    </div>
  </>
}
