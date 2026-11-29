import { formatSeconds } from '../../../shared/display/number'
import { translate } from '../../../shared/i18n/runtime'
import { formatList } from '../../../shared/display/list'
import { OperationForm } from '../../operations/forms/OperationForm'
import { dnsDeletionInputSchema } from './schema'
import type { DNSAsset, DNSRecord } from './types'

type Props = { asset: DNSAsset; base: string; record: DNSRecord; observedAt: string; stamp: number }

export function DNSRecordDeleteForm({ asset, base, record, observedAt, stamp }: Props) {
  return <>
    <p>{[asset.account, asset.name, record.name, record.type, record.line, record.values && formatList(record.values)].filter(Boolean).join(' · ')}</p>
    <p>{translate('ui.dns_record_delete_cache_hint', record.id, formatSeconds(record.ttl))}</p>
    <p>{translate('ui.this_record_is_deleted_after_independent_approval_recreate_the_re')}</p>
    <OperationForm stamp={stamp} target={base + '/dns-zones/record-deletion'} revision={asset.ownership_revision}
      submitLabel={translate('ui.submission_of_a_request_for_deletion')} payload={() => {
        const data = dnsDeletionInputSchema.safeParse({
          account: asset.account, asset_id: asset.id, record_id: record.id, observed_at: observedAt,
        })
        if (!data.success || record.status !== 'disable') throw new Error(translate('ui.the_current_record_has_changed_please_refresh_the_snapshot'))
        return data.data
      }} />
  </>
}
