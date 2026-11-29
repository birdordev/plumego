import { translate } from '../../../shared/i18n/runtime'
import type { ComponentProps } from 'react'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { MetricStrip } from '../../../shared/components/MetricStrip'
import { providerName } from '../../../shared/display/providers'
import { timestamp } from '../../../shared/display/time'
import type { DatabaseEvidence, DatabaseProtectionReport } from './api'

const statusLabels = {
  ready: translate('ui.the_evidence_is_valid'), outdated: translate('ui.it_s_old_evidence'), missing: translate('ui.no_evidence_available'),
  stale: translate('ui.observation_expired'), unobserved: translate('ui.not_observed_at_present'), unsupported: translate('ui.vendor_s_products_are_not_supported'),
}
const outcomes = { success: translate('ui.succeeded'), failure: translate('ui.failed'), throttled: translate('ui.limited_flow') }

export type DatabaseAssetLink = (item: { id: string; account: string; region: string }) => Pick<ComponentProps<'a'>, 'href' | 'onClick'>

export function DatabaseProtectionResults({ report, assetLink }: { report: DatabaseProtectionReport; assetLink: DatabaseAssetLink }) {
  const { summary, items } = report
  const statuses = Object.keys(statusLabels) as (keyof typeof statusLabels)[]
  return <>
    <section aria-label={translate('ui.database_restoration_guarantee_summary')}>
      <MetricStrip values={[
        [translate('ui.visible_database'), summary.total], [translate('ui.asset_inventory_pending_confirmation'), summary.inventory_unavailable], [translate('ui.enable_schedule_refreshing_anomaly'), summary.refresh_failed],
      ]} />
      <p className="minor">{translate('ui.governance_statistics_timestamp', timestamp(report.as_of))}</p>
      <ConsoleTable columns={[translate('ui.observations_6a5f8db0'), ...statuses.map((status) => statusLabels[status])]} rows={[
        { key: 'backups', cells: [translate('ui.backup'), ...statuses.map((status) => summary.backups[status])] },
        { key: 'restore-windows', cells: [translate('ui.restore_window'), ...statuses.map((status) => summary.restore_windows[status])] },
      ]} />
    </section>
    <section aria-label={translate('ui.database_restoration_security_details')}>
      <ConsoleTable columns={[translate('ui.instance'), translate('ui.provider'), translate('ui.account_and_geographical_area'), translate('ui.asset_inventory'), translate('ui.backup'), translate('ui.restore_window')]} rows={items.map((item) => ({
        key: [item.account, item.region, item.id].join('/'),
        cells: [<><a {...assetLink(item)}>{item.name || item.id}</a><span className="minor">{item.engine}</span></>,
          providerName(item.provider), <>{item.account}<span className="minor">{item.region}</span></>,
          item.inventory_available ? translate('ui.available') : translate('ui.pending_confirmation'),
          <Evidence value={item.backups} label={translate('ui.recent_backup_start')} />,
          <Evidence value={item.restore_windows} label={translate('ui.recent_recovery_time')} />],
      }))} />
    </section>
  </>
}

function Evidence({ value, label }: { value: DatabaseEvidence; label: string }) {
  return <>
    {statusLabels[value.status]}
    {value.scope === 'source_instance' && <span className="minor">{translate('ui.backup_range_is_the_source_instance')}</span>}
    {value.latest_evidence_at && <span className="minor">{label} {timestamp(value.latest_evidence_at)}</span>}
    {value.observed_at && <span className="minor">{translate('ui.governance_observed_timestamp', timestamp(value.observed_at))}</span>}
    {value.schedule_enabled === false && <span className="minor">{translate('ui.schedule_disabled')}</span>}
    {value.last_refresh_outcome && <span className="minor">{value.last_refresh_at
      ? translate('ui.governance_refresh_outcome_at', outcomes[value.last_refresh_outcome], timestamp(value.last_refresh_at))
      : translate('ui.governance_refresh_outcome', outcomes[value.last_refresh_outcome])}</span>}
  </>
}
