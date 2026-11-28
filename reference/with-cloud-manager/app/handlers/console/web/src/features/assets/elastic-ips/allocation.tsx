import { translate } from '../../../shared/i18n/runtime'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import { assetsCollection } from '../inventory/collection'

const addressNamePattern = '[a-zA-Z0-9][a-zA-Z0-9_.\\-]{0,63}'

export function showElasticIPAllocation() {
  const account = new URLSearchParams(assetsCollection.snapshot().filters).get('account') ?? ''
  const target = projectURL() + '/network-operations'
  openDetail(translate('ui.request_elastic_ip'), (stamp) => <>
    <p className="hint">{translate('ui.request_an_unbound_ipv4_address_with_pay_as_you_go_traffic_billin')}</p>
    <OperationForm stamp={stamp} target={target} submitLabel={translate('ui.submission_of_applications')}
      payload={(data) => ({ kind: 'elastic-ip', account: formText(data, 'account').trim(), region: formText(data, 'region').trim(),
        name: formText(data, 'name'), bandwidth_mbps: Number(data.get('bandwidth_mbps')),
        address_pool: formText(data, 'address_pool') || undefined })}>
      <label>{translate('ui.account')}<input name="account" required maxLength={128} defaultValue={account} /></label>
      <label>{translate('ui.region')}<input name="region" required maxLength={128} /></label>
      <label>{translate('ui.name')}<input name="name" required maxLength={64} pattern={addressNamePattern} /></label>
      <label>{translate('ui.bandwidth_cap_mbps')}<input name="bandwidth_mbps" type="number" min={5} max={200} step={1} required /></label>
      <label>{translate('ui.address_pool_change_only')}<input name="address_pool" maxLength={64} pattern={addressNamePattern} /></label>
    </OperationForm>
  </>)
}
