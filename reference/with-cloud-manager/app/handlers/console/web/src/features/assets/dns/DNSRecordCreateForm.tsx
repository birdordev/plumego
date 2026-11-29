import { translate } from '../../../shared/i18n/runtime'
import { OperationForm } from '../../operations/forms/OperationForm'
import { dnsAddressRecordTypes, dnsCreationInputSchema } from './schema'
import type { DNSAsset } from './types'

type Props = { base: string; asset: DNSAsset; observedAt: string; stamp: number }

export function DNSRecordCreateForm({ base, asset, observedAt, stamp }: Props) {
  const exampleRecordName = 'www.' + asset.name
  return <>
    <p>{asset.account} · {asset.name}{(' ' + translate('ui.need_for_independent_approval'))}</p>
    <OperationForm stamp={stamp} target={base + '/dns-zones/records'} revision={asset.ownership_revision} submitLabel={translate('ui.submit_a_creation_application')}
      payload={(form) => {
        const input = dnsCreationInputSchema.safeParse({
          account: asset.account, asset_id: asset.id, observed_at: observedAt,
          name: form.get('name'), type: form.get('type'), value: String(form.get('value') ?? '').trim(),
          ttl: Number(form.get('ttl')),
        })
        if (!input.success) throw new Error(translate('ui.check_the_full_record_name_address_type_and_ttl'))
        return input.data
      }}>
      <label>{translate('ui.full_name')}<input name="name" required maxLength={254} placeholder={exampleRecordName} /></label>
      <label>{translate('ui.type')}<select name="type">
        {Object.values(dnsAddressRecordTypes).map((type) => <option key={type} value={type}>{type}</option>)}
      </select></label>
      <label>{translate('ui.ip_address')}<input name="value" required maxLength={45} /></label>
      <label>{translate('ui.ttl_seconds')}<input name="ttl" type="number" min={1} max={604800} defaultValue={600} required /></label>
    </OperationForm>
  </>
}
