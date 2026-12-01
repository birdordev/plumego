import { translate } from '../../../shared/i18n/runtime'
import { formatList } from '../../../shared/display/list'
import { OperationForm } from '../../operations/forms/OperationForm'
import { dnsRecordTypes, dnsUpdateInputSchema } from './schema'
import type { DNSAsset, DNSRecord } from './types'

type Props = { base: string; asset: DNSAsset; record: DNSRecord; observedAt: string; stamp: number }

export function DNSRecordUpdateForm({ base, asset, record, observedAt, stamp }: Props) {
  const alias = record.type === dnsRecordTypes.cname
  const multiple = !alias && asset.provider === 'huawei-ecs'
  const schema = dnsUpdateInputSchema(record.type, multiple ? 128 : 1)
  const existing = record.values ?? []
  return <OperationForm stamp={stamp} target={base + '/dns-zones/record-update'} revision={asset.ownership_revision}
    submitLabel={translate('ui.submission_of_request_for_correction')}
    payload={(form) => {
      const input = schema.safeParse({
        account: asset.account, asset_id: asset.id, record_id: record.id, observed_at: observedAt,
        values: String(form.get('values') ?? '').split(/\r?\n/).map((value) => value.trim()).filter(Boolean),
        ttl: Number(form.get('ttl')),
      })
      if (!input.success) throw new Error(translate('ui.check_the_ip_address_and_ttl_of_the_record_type'))
      return input.data
    }}>
    <p>{translate('ui.dns_record_update_approval_hint', record.name, record.type)}</p>
    <p>{translate('ui.dns_address_with_ttl', formatList(existing), record.ttl)}</p>
    {multiple
      ? <label>{translate('ui.target_ip_address_one_per_line')}<textarea name="values" rows={3} defaultValue={existing.join('\n')} required /></label>
      : <label>{alias ? translate('ui.dns_target_domain') : translate('ui.target_ip_address')}<input name="values" defaultValue={existing[0]} maxLength={alias ? 254 : 45} required /></label>}
    <label>{translate('ui.target_ttl_seconds')}<input name="ttl" type="number" min={1} max={604800} defaultValue={record.ttl} required /></label>
  </OperationForm>
}
