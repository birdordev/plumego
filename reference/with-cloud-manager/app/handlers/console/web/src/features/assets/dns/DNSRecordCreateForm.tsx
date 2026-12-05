import { useState } from 'react'
import { translate } from '@/shared/i18n/runtime'
import { OperationForm } from '@/features/operations/forms/OperationForm'
import { dnsCAACaps, dnsCAAExample } from './caa'
import { dnsRecordTypes, dnsCreationInputSchema, dnsTXTCaps } from './schema'
import type { DNSAsset } from './types'

type Props = { base: string; asset: DNSAsset; observedAt: string; stamp: number }

export function DNSRecordCreateForm({ base, asset, observedAt, stamp }: Props) {
  const exampleRecordName = 'www.' + asset.name
  const [type, setType] = useState<string>(dnsRecordTypes.ipv4)
  const isMX = type === dnsRecordTypes.mx
  const isTXT = type === dnsRecordTypes.txt
  const isCAA = type === dnsRecordTypes.caa
  return <>
    <p>{translate('ui.dns_record_create_approval_hint', asset.account, asset.name)}</p>
    <OperationForm stamp={stamp} target={base + '/dns-zones/records'} revision={asset.ownership_revision} submitLabel={translate('ui.submit_a_creation_application')}
      payload={(form) => {
        const value = String(form.get('value') ?? '')
        const input = dnsCreationInputSchema(asset.provider).safeParse({
          account: asset.account, asset_id: asset.id, observed_at: observedAt,
          name: form.get('name'), type: form.get('type'), value: isTXT ? value : value.trim(),
          ttl: Number(form.get('ttl')),
        })
        if (!input.success) throw new Error(isTXT ? translate('ui.dns_txt_invalid_value') : translate('ui.check_the_full_record_name_address_type_and_ttl'))
        return input.data
      }}>
      <label>{translate('ui.full_name')}<input name="name" required maxLength={254} placeholder={exampleRecordName} /></label>
      <label>{translate('ui.type')}<select name="type" value={type} onChange={(event) => setType(event.target.value)}>
        {Object.values(dnsRecordTypes).map((type) => <option key={type} value={type}>{type}</option>)}
      </select></label>
      {isCAA ? <label>{translate('ui.dns_caa_value')}
        <input name="value" required maxLength={dnsCAACaps.presentationLength} placeholder={dnsCAAExample} />
      </label> : <label>{isTXT ? translate('ui.dns_txt_value') : isMX ? translate('ui.dns_mx_value') : translate('ui.dns_record_value')}
        <input name="value" required maxLength={isTXT ? dnsTXTCaps.valueLength : isMX ? 260 : 254} placeholder={isMX ? translate('ui.dns_mx_value_example') : undefined} />
      </label>}
      {isTXT ? <p>{translate('ui.dns_txt_hidden_approval')}</p> : null}
      <label>{translate('ui.ttl_seconds')}<input name="ttl" type="number" min={1} max={604800} defaultValue={600} required /></label>
    </OperationForm>
  </>
}
