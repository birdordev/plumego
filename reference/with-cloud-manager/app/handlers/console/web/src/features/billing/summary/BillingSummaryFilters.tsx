import { translate } from '../../../shared/i18n/runtime'
import { CollectionFilters } from '../../../shared/collection/CollectionFilters'
import { SelectField } from '../../../shared/components/SelectField'

const providers = [
  ['', translate('ui.all_manufacturers')], ['tencent-cvm', translate('ui.it_s_a_twilight')], ['alibaba-ecs', translate('ui.aliyun')], ['huawei-ecs', translate('ui.the_clouds_of_hua')],
] as const

export function BillingSummaryFilters({ filters, apply }: { filters: string; apply: (filters: string) => void }) {
  return <CollectionFilters values={filters} onApply={apply}>{(values) => <>
    <label>{translate('ui.commencement_period')}<input type="month" name="from" required min="2000-01" defaultValue={values.get('from') ?? ''} /></label>
    <label>{translate('ui.final_account_period')}<input type="month" name="through" required min="2000-01" defaultValue={values.get('through') ?? ''} /></label>
    <SelectField label={translate('ui.source_of_bill')} name="source" options={[[ 'native', translate('ui.vendor_s_bills') ], ['focus-1.0', 'FOCUS 1.0']]}
      initialValue={values.get('source')} />
    <label>{translate('ui.original_currency')}<input name="currency" required pattern="[A-Z]{3}" maxLength={3} defaultValue={values.get('currency') ?? 'CNY'} /></label>
    <SelectField label={translate('ui.cloud_provider')} name="provider" initialValue={values.get('provider')} options={providers} />
    <SelectField label={translate('ui.account_details')} name="missing_only" options={[[ '', translate('ui.all_accounts') ], ['true', translate('ui.only_to_import')]]}
      initialValue={values.get('missing_only')} />
  </>}</CollectionFilters>
}
