import { translate } from '../../../shared/i18n/runtime'
import { CollectionFilters } from '../../../shared/collection/CollectionFilters'
import { SelectField } from '../../../shared/components/SelectField'

const findings = [
  ['', translate('ui.all_databases')],
  ['backup_attention', translate('ui.backup_needs_attention')],
  ['recovery_attention', translate('ui.restore_window_needs_attention')],
  ['inventory_unavailable', translate('ui.asset_inventory_pending_confirmation')],
  ['refresh_failed', translate('ui.enable_schedule_refreshing_anomaly')],
] as const

export function DatabaseProtectionFilters({ filters, apply }: { filters: string; apply: (input: string) => void }) {
  return <CollectionFilters values={filters} onApply={apply}>{(values) => <>
    <SelectField label={translate('ui.cloud_provider')} name="provider" initialValue={values.get('provider')}
      options={[['', translate('ui.all_manufacturers')], ['tencent-cvm', translate('ui.it_s_a_twilight')], ['alibaba-ecs', translate('ui.aliyun')], ['huawei-ecs', translate('ui.the_clouds_of_hua')]]} />
    <label>{translate('ui.account')}<input name="account" maxLength={128} defaultValue={values.get('account') ?? ''} /></label>
    <label>{translate('ui.region')}<input name="region" maxLength={128} defaultValue={values.get('region') ?? ''} /></label>
    <SelectField label={translate('ui.concerns')} name="finding" initialValue={values.get('finding')} options={findings} />
    <label>{translate('ui.observation_duration_sec')}<input name="window_seconds" type="number" min={60} max={604800} required
      defaultValue={values.get('window_seconds') ?? 86400} /></label>
    <label>{translate('ui.maximum_age_of_evidence_sec')}<input name="max_age_seconds" type="number" min={60} max={2592000} required
      defaultValue={values.get('max_age_seconds') ?? 86400} /></label>
  </>}</CollectionFilters>
}
