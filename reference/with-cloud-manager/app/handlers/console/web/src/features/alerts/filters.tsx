import { translate } from '@/shared/i18n/runtime'
import { SelectField } from '@/shared/components/SelectField'
import { billingAlertOptions, projectAlertOptions } from './labels'

const states = [
  ['active', translate('ui.not_recovered')], ['open', translate('ui.pending_confirmation')], ['acknowledged', translate('ui.confirmed')], ['resolved', translate('ui.restored')], ['all', translate('ui.all')],
] as const

const rules = [['', translate('ui.all_rules')], ...projectAlertOptions] as const
const adminRules = [...rules, ...billingAlertOptions]

export function AlertFilters({ admin, values }: { admin: boolean; values: URLSearchParams }) {
  return <>
    <SelectField label={translate('ui.alert_status')} name="status" initialValue={values.get('status')} options={states} />
    <SelectField label={translate('ui.alert_rule')} name="rule" initialValue={values.get('rule')} options={admin ? adminRules : rules} />
    <label>{translate('alert_delivery.alert_ref')}
      <input name="ref" defaultValue={values.get('ref') ?? ''} maxLength={6} pattern="[a-f0-9]{6}" />
    </label>
  </>
}
