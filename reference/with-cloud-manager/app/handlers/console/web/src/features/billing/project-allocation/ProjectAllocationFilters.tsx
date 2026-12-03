import { CollectionFilters } from '../../../shared/collection/CollectionFilters'
import { SelectField } from '../../../shared/components/SelectField'
import { providerName } from '../../../shared/display/providers'
import { translate } from '../../../shared/i18n/runtime'

const providers = [
  ['', translate('ui.all_manufacturers')], ['tencent-cvm', providerName('tencent-cvm')],
  ['alibaba-ecs', providerName('alibaba-ecs')], ['huawei-ecs', providerName('huawei-ecs')],
] as const

export function ProjectAllocationFilters({ filters, apply }: { filters: string; apply: (filters: string) => void }) {
  return <CollectionFilters values={filters} onApply={apply}>{(values) => <>
    <label>{translate('ui.term')}<input type="month" name="period" min="2000-01" required defaultValue={values.get('period') ?? ''} /></label>
    <SelectField label={translate('ui.source_of_bill')} name="source"
      options={[[ 'native', translate('ui.vendor_s_bills') ], ['focus-1.0', 'FOCUS 1.0']]} initialValue={values.get('source')} />
    <label>{translate('ui.original_currency')}<input name="currency" required pattern="[A-Z]{3}" maxLength={3}
      defaultValue={values.get('currency') ?? 'CNY'} /></label>
    <SelectField label={translate('ui.cloud_provider')} name="provider" options={providers} initialValue={values.get('provider')} />
  </>}</CollectionFilters>
}
