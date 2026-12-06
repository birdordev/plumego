import { formatNumber } from '@/shared/display/number'
import { translate } from '@/shared/i18n/runtime'
import { useState } from 'react'
import { PagedResults } from '@/shared/collection/PagedResults'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { setDetailNotice } from '@/shared/detail/store'
import { useDetailAction } from '@/shared/detail/useDetailAction'
import { timestamp } from '@/shared/display/time'
import type { Account } from '../schema'
import { changeSchedule, listSchedules, type Schedule } from './api'
import { scheduleKindLabel, scheduleRegionLabel } from './kinds'
import { ScheduleForm } from './ScheduleForm'
import { scheduleFailureLabel } from './schedule-results'

const outcomes = { success: translate('ui.succeeded'), failure: translate('ui.failed'), throttled: translate('ui.limited_flow') }

export function AccountSchedules({ account, target, stamp, signal, back }: {
  account: Account; target: string; stamp: number; signal: AbortSignal; back: () => void
}) {
  const [selected, setSelected] = useState<Schedule | 'new'>()
  const [refresh, setRefresh] = useState(0)
  const { busy, run } = useDetailAction(stamp)
  const readable = account.mode === 'read_only' || account.mode === 'write_enabled'
  function reload() {
    setDetailNotice(stamp)
    setSelected(undefined)
    setRefresh((value) => value + 1)
  }
  if (selected) return <ScheduleForm current={selected === 'new' ? undefined : selected}
    target={target} provider={account.provider} stamp={stamp} signal={signal} readable={readable} saved={reload} cancel={reload} />
  return <>
    <div className="row-actions">
      <button type="button" disabled={busy} onClick={back}>{translate('ui.return_cloud_account')}</button>
      <button type="button" disabled={busy} onClick={reload}>{translate('ui.refresh_inventory_schedules')}</button>
      <button type="button" disabled={busy} onClick={() => setSelected('new')}>{translate('ui.register_inventory_schedule')}</button>
    </div>
    <PagedResults key={refresh} target={target} signal={signal} read={listSchedules}>{(items) => items.length
      ? <ConsoleTable columns={[translate('ui.resource_type'), translate('ui.region'), translate('ui.interval_seconds'), translate('ui.status'), translate('ui.recent_results'), translate('ui.next_time'), translate('ui.operation')]}
        rows={items.map((item) => ({ key: item.id, cells: [
          <>{scheduleKindLabel(item.kind)}{item.target_id && <span className="minor">{item.target_id}</span>}</>,
          scheduleRegionLabel(item.region), item.interval_seconds, <>{item.enabled ? translate('ui.enabled_dfb80223') : translate('ui.disabled_a8c3698b')}
            {item.alert_on_finding && <span className="minor">{translate('ui.bucket_schedule_finding_alert_enabled')}</span>}</>,
          <>{item.last_outcome === 'success' && item.bucket_batch_rejected ? translate('ui.garbage_not_updated') : item.last_outcome && outcomes[item.last_outcome]}
            {item.last_failure_reason && <span className="minor">{scheduleFailureLabel(item.last_failure_reason)}</span>}
            {item.bucket_batch_rejected != null && <span className="minor">{translate('ui.schedule_bucket_batch_rejected_count', formatNumber(item.bucket_batch_rejected))}</span>}</>,
          item.enabled ? timestamp(item.next_at) : undefined,
          <div className="row-actions">
            <button type="button" disabled={busy} onClick={() => setSelected(item)}>{translate('ui.edit')}</button>
            {readable && item.enabled && <button type="button" disabled={busy} onClick={() => void run(
              () => changeSchedule(target, item, { enabled: true, interval_seconds: item.interval_seconds, run_now: true }, signal), reload,
            )}>{translate('ui.run_inventory_now')}</button>}
          </div>,
        ] }))} />
      : <p>{translate('ui.no_inventory_schedules')}</p>}</PagedResults>
  </>
}
