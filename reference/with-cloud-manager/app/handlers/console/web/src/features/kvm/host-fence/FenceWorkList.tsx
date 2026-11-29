import { formatNumber } from '../../../shared/display/number'
import { translate } from '../../../shared/i18n/runtime'
import { useCallback, useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { vmStatus } from '../labels'
import type { HostDetail } from '../schema'
import { readFenceWork } from './api'
import { observationsFor } from './recovery/schema'
import type { WorkItem, WorkPage } from './schema'
import { sameFenceSnapshot } from './state'

type Props = {
  first: WorkPage; host: HostDetail; target: string; signal: AbortSignal
  openVM: (id: string) => void; openMigration: (vm: string, id: string) => void
  openRecovery: (item: WorkItem) => void
  onCleanup?: (vm: string, id: string) => void
}

type PageProps = Props & { after: string; next: (after: string) => void; previous: () => void }

function itemStatus(item: WorkItem) {
  if (item.live_migration_id) return translate('ui.real_time_migration_not_terminated')
  if (item.evacuation_id) return translate('ui.evacuate_source_pending_cleanup')
  return vmStatus(item.state)
}

export function FenceWorkList(props: Props) {
  const [pages, setPages] = useState([''])
  const after = pages.at(-1) ?? ''
  const navigation = {
    after, next: (cursor: string) => setPages((current) => [...current, cursor]),
    previous: () => setPages((current) => current.slice(0, -1)),
  }
  return <section aria-label={translate('ui.re_entry_block')}>
    <h3>{translate('ui.re_entry_block')}</h3>
    {after ? <FollowupPage key={after} {...props} {...navigation} /> : <WorkPageTable {...props} {...navigation} page={props.first} />}
  </section>
}

function FollowupPage(props: PageProps) {
  const { after, target, signal } = props
  const read = useCallback((path: string, requestSignal: AbortSignal) => readFenceWork(path, requestSignal, after), [after])
  const result = useResourceRead(target, read, signal)
  if (result.state === 'ready') return <WorkPageTable {...props} page={result.data} />
  return <>
    {result.state === 'loading' ? <p role="status">{translate('ui.loading_block')}</p> :
      <p role="alert" className="notice" data-error="true">{requestErrorMessage(result.error)}</p>}
    <button type="button" onClick={props.previous}>{translate('ui.previous_page')}</button>
  </>
}

function WorkPageTable({ page, host, after, next, previous, openVM, openMigration, openRecovery, onCleanup }: PageProps & { page: WorkPage }) {
  if (!sameFenceSnapshot(host, page)) return <p role="alert">{translate('ui.the_host_version_or_subrogation_has_changed_please_update_the_iso')}</p>
  const nextCursor = page.next
  return <>
    {page.dispatched_volume_cleanups > 0 && <p>{translate('ui.fence_dispatched_volume_cleanup_count', formatNumber(page.dispatched_volume_cleanups))}</p>}
    {page.items.length === 0 ? <p>{translate('ui.there_is_no_virtual_blockage_on_this_page')}</p> : <ConsoleTable
      columns={[translate('ui.virtual_machine'), translate('ui.status'), translate('ui.task_version'), translate('ui.observation_and_disposal')]}
      rows={page.items.map((item) => {
        const { vm_id: id, live_migration_id: migration, evacuation_id: evacuation } = item
        return { key: id + '/' + (migration ?? evacuation ?? item.placement_id), cells: [
          <button type="button" onClick={() => openVM(id)}>{id}</button>, itemStatus(item), item.vm_revision,
          <div>
            {item.observation && <span className="minor">{item.observation}</span>}
            {item.pending_recovery_id && <span className="minor">{translate('ui.fence_pending_recovery_reference', item.pending_recovery_id)}</span>}
            {(item.pending_recovery_id || observationsFor(item.state).length > 0) &&
              <button type="button" onClick={() => openRecovery(item)}>{translate('ui.check_for_restoration_and_live_evidence')}</button>}
            {migration && <button type="button" onClick={() => openMigration(id, migration)}>{translate('ui.view_real_time_migration_returns')}</button>}
            {evacuation && <span className="minor">{translate('ui.fence_evacuation_reference', evacuation)}</span>}
            {evacuation && onCleanup && <button type="button" onClick={() => onCleanup(id, evacuation)}>{translate('ui.register_source_clean_up_evidence')}</button>}
          </div>,
        ] }
      })} />}
    {(after || nextCursor) && <div className="row-actions">
      {after && <button type="button" onClick={previous}>{translate('ui.previous_page')}</button>}
      {nextCursor && <button type="button" onClick={() => next(nextCursor)}>{translate('ui.next_page')}</button>}
    </div>}
  </>
}
