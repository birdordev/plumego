import { consoleLocale, translate } from '../../../shared/i18n/runtime'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { providerName } from '../../../shared/display/providers'
import { timestamp } from '../../../shared/display/time'
import type { BacklogCounts, BacklogReport } from './schema'
import './styles.css'

const compactTime = new Intl.DateTimeFormat(consoleLocale, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })

function backlogCell(count: number, time?: string) {
  if (time === undefined) return count
  const full = timestamp(time)
  return <>{count}<time className="minor" dateTime={time} title={full} aria-label={full}>{compactTime.format(new Date(time))}</time></>
}

type StateTime = 'earliest_ready_at' | 'earliest_recovery_at' | 'next_deferred_at'

const states: readonly { label: string; count: Exclude<keyof BacklogCounts, StateTime>; time?: StateTime }[] = [
  { label: translate('ui.receivable_first_available'), count: 'ready', time: 'earliest_ready_at' },
  { label: translate('ui.delayed_implementation_due_next_time'), count: 'deferred', time: 'next_deferred_at' },
  { label: translate('ui.leases_already_in_place'), count: 'leased' },
  { label: translate('ui.takeover_last_due'), count: 'recoverable', time: 'earliest_recovery_at' },
  { label: translate('ui.pending_approval'), count: 'awaiting_approval' },
  { label: translate('ui.pending_review'), count: 'needs_review' },
  { label: translate('ui.queue_abnormal'), count: 'queue_anomalies' },
]

export function BacklogTable({ report }: { report: BacklogReport }) {
  if (report.providers.length === 0) return <p>{translate('ui.there_is_no_non_final_operation_in_the_current_range')}</p>
  const columns = [translate('ui.status'), translate('ui.total'), ...report.providers.map((item) => providerName(item.provider))]
  const groups = [report.summary, ...report.providers]
  const rows = states.map(({ label, count, time }) => ({
    key: count,
    cells: [label, ...groups.map((group) => backlogCell(group[count], time && group[time]))],
  }))
  return <div className="operation-backlog-table"><ConsoleTable columns={columns} rows={rows} /></div>
}
