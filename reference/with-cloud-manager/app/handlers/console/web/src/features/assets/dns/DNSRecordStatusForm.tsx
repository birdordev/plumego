import { formatSeconds } from '../../../shared/display/number'
import { translate } from '../../../shared/i18n/runtime'
import { formatList } from '../../../shared/display/list'
import { OperationForm } from '../../operations/forms/OperationForm'
import { dnsStatusInputSchema } from './schema'
import type { DNSAsset, DNSRecord } from './types'

type Props = { asset: DNSAsset; base: string; record: DNSRecord; observedAt: string; enabled: boolean; stamp: number }

export function DNSRecordStatusForm({ asset, base, record, observedAt, enabled, stamp }: Props) {
  return <>
    <p>{[asset.account, asset.name, record.name, record.type, record.values && formatList(record.values)].filter(Boolean).join(' · ')}</p>
    <p>{translate('ui.dns_record_status_approval_hint', record.status, formatSeconds(record.ttl))}</p>
    <OperationForm stamp={stamp} target={base + '/dns-zones/record-status'} revision={asset.ownership_revision}
      submitLabel={translate('ui.submission_of_applications')} payload={() => {
        const data = dnsStatusInputSchema.safeParse({
          account: asset.account, asset_id: asset.id, record_id: record.id, observed_at: observedAt, enabled,
        })
        if (!data.success) throw new Error(translate('ui.the_current_record_has_changed_please_refresh_the_snapshot'))
        return data.data
      }} />
  </>
}
