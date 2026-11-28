import { translate } from '../../../shared/i18n/runtime'
import { CollectionFilters } from '../../../shared/collection/CollectionFilters'
import { CollectionPage } from '../../../shared/collection/CollectionPage'
import { useCollection } from '../../../shared/collection/useCollection'
import { SelectField } from '../../../shared/components/SelectField'
import { idleCollection } from './collection'
import { IdleInstancesTable } from './IdleInstancesTable'

const options = [
  ['', translate('ui.all')], ['candidate', translate('ui.low_activity_candidates')], ['active', translate('ui.observation_of_activities')], ['insufficient', translate('ui.insufficient_evidence')], ['not_running', translate('ui.not_run')],
] as const

export default function IdleInstancesPage() {
  const page = useCollection(idleCollection)
  if (!page) return null
  const filters = <CollectionFilters values={page.filters} onApply={idleCollection.applyFilters}>{(values) => <>
    <SelectField label={translate('ui.instance_activity_status')} name="state" initialValue={values.get('state')} options={options} />
    <label>{translate('ui.account')}<input name="account" defaultValue={values.get('account') ?? ''} maxLength={256} /></label>
    <label>{translate('ui.region')}<input name="region" defaultValue={values.get('region') ?? ''} maxLength={256} /></label>
  </>}</CollectionFilters>
  return <CollectionPage {...page} onLoadNext={idleCollection.loadNext} filters={filters}
    tools={<p className="hint">{translate('ui.identification_of_candidates_for_manual_verification_based_on_sev')}</p>}>
    <IdleInstancesTable items={page.items} />
  </CollectionPage>
}
