import { translate } from '../../../shared/i18n/runtime'
import { formatList } from '../../../shared/display/list'
import { OperationForm } from '../../operations/forms/OperationForm'
import { dnsUpdateInputSchema } from './schema'
import type { DNSAsset, DNSRecord } from './types'

type Props = { base: string; asset: DNSAsset; record: DNSRecord; observedAt: string; stamp: number }

export function DNSRecordUpdateForm({ base, asset, record, observedAt, stamp }: Props) {
  const multiple = asset.provider === 'huawei-ecs'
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
    <p>{record.name} · {record.type}{(' ' + translate('ui.need_for_independent_approval'))}</p>
    <p>{translate('ui.dns_address_with_ttl', formatList(existing), record.ttl)}</p>
    {multiple
      ? <label>{translate('ui.target_ip_address_one_per_line')}<textarea name="values" rows={3} defaultValue={existing.join('\n')} required /></label>
      : <label>{translate('ui.target_ip_address')}<input name="values" defaultValue={existing[0]} maxLength={45} required /></label>}
    <label>{translate('ui.target_ttl_seconds')}<input name="ttl" type="number" min={1} max={604800} defaultValue={record.ttl} required /></label>
  </OperationForm>
}
