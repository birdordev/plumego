import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { RecoveryEntry } from './api'

const formatTime = new Intl.DateTimeFormat(consoleLocale, {
  year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', second: '2-digit',
  fractionalSecondDigits: 3, timeZone: 'UTC', timeZoneName: 'short',
})

export function RecoveryTimeline({ timeline, readBack, deadline, overdueAsOf, authorized, waitDeadline }: {
  timeline: NonNullable<RecoveryEntry['timeline']>; readBack?: string; deadline?: string; overdueAsOf?: string
  authorized?: string; waitDeadline?: string
}) {
  const fields = [
    [translate('recovery_ledger.window_start'), timeline.window_start],
    [translate('recovery_ledger.window_end'), timeline.window_end],
    [translate('recovery_ledger.recovery_point_at'), timeline.recovery_point_at],
    [translate('recovery_ledger.replay_cutoff_at'), timeline.replay_cutoff_at],
    [translate('recovery_ledger.last_commit_at'), timeline.last_commit_at],
    [translate('recovery_ledger.failure_at'), timeline.failure_at],
    [translate('recovery_ledger.reference_at'), timeline.reference_at],
    [translate('recovery_ledger.authorized'), authorized],
    [translate('recovery_ledger.wait_deadline'), waitDeadline],
    [translate('recovery_ledger.started_at'), timeline.started_at],
    [translate('recovery_ledger.deadline'), deadline],
    [translate('recovery_ledger.overdue_as_of'), overdueAsOf],
    [translate('recovery_ledger.read_back_at'), readBack],
  ]
  return <details>
    <summary>{translate('recovery_ledger.timeline')}</summary>
    <dl>{fields.map(([label, value]) => value && <div key={label}>
      <dt>{label}</dt>
      <dd><time dateTime={value}>{formatTime.format(new Date(value))}</time></dd>
    </div>)}</dl>
  </details>
}
