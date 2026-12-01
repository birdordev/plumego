import { translate } from '../../../shared/i18n/runtime'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { RowAction } from '../../../shared/components/RowAction'
import { timestamp } from '../../../shared/display/time'
import { formatCPU, formatNetwork, showIdleEvidence } from './evidence'
import type { IdleInstance } from './schema'

const states = { candidate: translate('ui.low_activity_candidates'), active: translate('ui.observation_of_activities'), insufficient: translate('ui.insufficient_evidence'), not_running: translate('ui.not_run') }
const reasons = { inventory_stale: translate('ui.inventory_evidence_has_expired'), instance_not_running: translate('ui.instance_not_running'),
  metrics_missing: translate('ui.indicators_not_yet_collected'), binding_changed: translate('ui.account_or_attribution_changed'), metrics_stale: translate('ui.monitor_window_expired'),
  incomplete_metrics: translate('ui.there_s_a_gap_in_sampling') }
const collectionStatuses = {
  not_configured: translate('ui.idle_collection_not_configured'), disabled: translate('ui.idle_collection_disabled'),
  cooldown: translate('ui.idle_collection_cooldown'), collecting: translate('ui.idle_collection_collecting'),
  scheduled: translate('ui.idle_collection_scheduled'), queued: translate('ui.idle_collection_queued'),
}
const columns = [translate('ui.instance'), translate('ui.account_geographical'), translate('ui.results_of_analysis'), translate('ui.cpu_peak'), translate('ui.network_peak'), translate('ui.evidence')]

export function IdleInstancesTable({ items }: { items: readonly IdleInstance[] }) {
  const rows = items.map((row) => ({
    key: JSON.stringify([row.account, row.region, row.id]),
    cells: [
      <div>{row.name || row.id}{row.name && row.name !== row.id ? <span className="minor">{row.id}</span> : null}</div>,
      row.account + ' / ' + row.region,
      <div>
        {row.reason && row.reason !== 'instance_not_running' ? states[row.state] + ' · ' + reasons[row.reason] : states[row.state]}
        {row.collection && <span className="minor">
          {row.collection.next_at
            ? translate('ui.idle_collection_due_at', collectionStatuses[row.collection.status], timestamp(row.collection.next_at))
            : collectionStatuses[row.collection.status]}
        </span>}
      </div>,
      formatCPU(row.evidence?.cpu_peak_percent),
      formatNetwork(row.evidence?.network_peak_bytes_per_second),
      row.evidence ? <RowAction onClick={() => showIdleEvidence(row)}>{translate('ui.check_the_evidence')}</RowAction> : '—',
    ],
  }))
  return <ConsoleTable columns={columns} rows={rows} />
}
