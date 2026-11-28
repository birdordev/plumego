import { translate } from '../../../shared/i18n/runtime'
import { formatList } from '../../../shared/display/list'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { timestamp } from '../../../shared/display/time'
import type { TagReport } from './schema'

const states = { compliant: translate('ui.compliance'), noncompliant: translate('ui.missing_required_tags'), unknown: translate('ui.insufficient_evidence') }
const reasons = { unobserved: translate('ui.no_tag_data_returned'), missing_candidate: translate('ui.inventory_pending_confirmation_of_missing_resources'), account_unavailable: translate('ui.account_is_not_available'),
  credentials_changed: translate('ui.credential_rotated'), observation_expired: translate('ui.the_evidence_has_expired') }
const columns = [translate('ui.resources'), translate('ui.account_geographical'), translate('ui.result'), translate('ui.time_of_evidence'), translate('ui.missing_tab_keys')]

export function TagComplianceTable({ items }: { items: readonly TagReport['items'][number][] }) {
  const rows = items.map((item) => ({
    key: JSON.stringify([item.account, item.region, item.kind, item.id]),
    cells: [
      <div>{item.name || item.id}{item.name && item.name !== item.id ? <span className="minor">{item.id}</span> : null}</div>,
      item.region ? item.account + ' / ' + item.region : item.account,
      item.reason ? states[item.state] + ' · ' + reasons[item.reason] : states[item.state],
      item.tags_observed_at ? timestamp(item.tags_observed_at) : '—',
      (item.missing_keys && formatList(item.missing_keys)) ?? '—',
    ],
  }))
  return <ConsoleTable columns={columns} rows={rows} />
}
