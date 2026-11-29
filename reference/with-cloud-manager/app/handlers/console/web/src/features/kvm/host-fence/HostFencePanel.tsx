import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DetailFields } from '../../../shared/components/DetailFields'
import { setDetailNotice } from '../../../shared/detail/store'
import { sessionSnapshot } from '../../session/store'
import { openEvacuation } from '../evacuation/open'
import { hostStatus } from '../labels'
import { openMigrationReceipt } from '../live-migration/open'
import { openHostCleanups } from '../volume-cleanup/open'
import { readFence, readFenceWork } from './api'
import { FenceActionForm, type FenceIntent } from './FenceActionForm'
import { FenceEvents } from './FenceEvents'
import { FenceWorkList } from './FenceWorkList'
import type { FenceContext } from './open'
import { openRecovery } from './recovery/open'
import type { FenceHistory } from './schema'
import { availableFenceActions, labels, sameFenceSnapshot } from './state'

type Props = { context: FenceContext; stamp: number; signal: AbortSignal; refresh: () => void }

export default function HostFencePanel(props: Props) {
  const result = useResourceRead(props.context.target, readFence, props.signal)
  if (result.state === 'ready') return <FenceWorkspace {...props} history={result.data} />
  return <>
    {result.state === 'loading' ? <p role="status">{translate('ui.loading_fencing_records')}</p> :
      <p role="alert" className="notice" data-error="true">{requestErrorMessage(result.error)}</p>}
    <div className="row-actions">
      <button type="button" onClick={props.context.backToHost}>{translate('ui.return_host')}</button>
      <button type="button" onClick={props.refresh}>{translate('ui.refresh_fencing_workspace')}</button>
    </div>
  </>
}

function FenceWorkspace({ history, context, stamp, signal, refresh }: Props & { history: FenceHistory }) {
  const [intent, setIntent] = useState<FenceIntent>()
  const result = useResourceRead(context.target, readFenceWork, signal)
  const { host } = history
  const work = result.state === 'ready' ? result.data : undefined
  const snapshotChanged = work !== undefined && !sameFenceSnapshot(host, work)
  const clear = work && !snapshotChanged && work.items.length === 0 && !work.next && work.dispatched_volume_cleanups === 0
  const actions = availableFenceActions(history, context.role, sessionSnapshot()?.profile.principal)

  function cancel() {
    setDetailNotice(stamp)
    setIntent(undefined)
  }

  if (intent && !snapshotChanged) return <FenceActionForm intent={intent} history={history} target={context.target} stamp={stamp} signal={signal}
    cancel={cancel} onSaved={() => { void context.onChanged(); refresh() }} />

  return <>
    <DetailFields fields={[
      [translate('ui.cebu_host'), host.id], [translate('ui.site'), host.site], [translate('ui.status'), hostStatus(host)], [translate('ui.host_version'), host.revision],
      [translate('ui.proxy_substitute'), host.generation], [translate('ui.current_proxy'), host.agent],
    ]} />
    <div className="row-actions">
      <button type="button" onClick={context.backToHost}>{translate('ui.return_host')}</button>
      <button type="button" onClick={refresh}>{translate('ui.refresh_fencing_workspace')}</button>
      <button type="button" onClick={() => openEvacuation({
        target: context.target, sitePath: context.sitePath, role: context.role, back: refresh,
      })}>{translate('ui.hostage_evacuation')}</button>
      {work && !snapshotChanged && work.dispatched_volume_cleanups > 0 && <button type="button" onClick={() => openHostCleanups({
        target: context.target, sitePath: context.sitePath, role: context.role, back: refresh, backLabel: translate('ui.back_to_host_fencing'),
      })}>{translate('ui.view_blocked_retention_roll_cleanup')}</button>}
      {!snapshotChanged && actions.map((action) => <button type="button" key={action}
        disabled={action === 'approve-rejoin' && !clear} onClick={() => setIntent({ action })}>{labels[action]}</button>)}
    </div>
    {actions.includes('approve-rejoin') && !clear && !snapshotChanged &&
      <p>{translate('ui.re_entry_is_authorized_only_after_the_list_has_identified_unblock')}</p>}
    {snapshotChanged && <p role="alert">{translate('ui.the_host_version_or_subrogation_has_changed_please_update_the_iso')}</p>}
    {result.state === 'loading' && <p role="status">{translate('ui.reading_block')}</p>}
    {result.state === 'error' && <p role="alert" className="notice" data-error="true">{requestErrorMessage(result.error)}</p>}
    {work && !snapshotChanged && host.fence_state && <FenceWorkList first={work} host={host} target={context.target} signal={signal}
      openVM={(id) => context.openVM(id, refresh)}
      openRecovery={(item) => openRecovery({ target: context.sitePath + '/vms/' + encodeURIComponent(item.vm_id),
        hostTarget: context.target, host, item, role: context.role, back: refresh })}
      openMigration={(vm, id) => openMigrationReceipt({ target: context.sitePath + '/vms/' + encodeURIComponent(vm),
        sitePath: context.sitePath, role: context.role, backLabel: translate('ui.back_to_host_fencing') }, id, refresh)}
      onCleanup={context.role === 'approver' && (host.fence_state === 'fenced' || host.fence_state === 'rejoin_pending')
        ? (vm, migration) => setIntent({ action: 'cleanup', vm, migration }) : undefined} />}
    <FenceEvents first={history} target={context.target} signal={signal} />
  </>
}
