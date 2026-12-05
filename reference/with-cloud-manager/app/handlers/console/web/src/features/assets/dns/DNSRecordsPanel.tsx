import { formatSeconds } from '@/shared/display/number'
import { translate } from '@/shared/i18n/runtime'
import { formatList } from '@/shared/display/list'
import { formatNumber } from '@/shared/display/number'
import { canExecute } from '@/features/session/project'
import { openDetail } from '@/shared/detail/store'
import { timestamp } from '@/shared/display/time'
import { DNSRecordCreateForm } from './DNSRecordCreateForm'
import { DNSRecordDeleteForm } from './DNSRecordDeleteForm'
import { DNSRecordStatusForm } from './DNSRecordStatusForm'
import { DNSRecordUpdateForm } from './DNSRecordUpdateForm'
import type { DNSAsset } from './types'
import { dnsRecordTypes, dnsValueLimit } from './schema'
import { useDNSRecords } from './useDNSRecords'

export default function DNSRecordsPanel({ base, asset, signal }: { base: string; asset: DNSAsset; signal: AbortSignal }) {
  const { snapshot, changed, error, loading, loadNext, reload } = useDNSRecords(base, asset, signal)
  const mayApply = asset.ownership_revision > 0 && canExecute()
  return (
    <>
      {snapshot.observedAt && <p>{translate('ui.dns_snapshot_summary',
        asset.name, formatNumber(snapshot.total), timestamp(snapshot.observedAt))}</p>}
      {loading ? <p role="status">{translate('ui.reading_dns_snapshot')}</p> : null}
      {error ? <p role="alert" className="notice" data-error="true">{error}</p> : null}
      {changed ? <p role="status">{translate('ui.the_snapshot_has_been_updated_please_reload')}</p> : null}
      {snapshot.observedAt && !snapshot.total ? <p>{translate('ui.the_current_snapshot_does_not_have_a_parsing_record')}</p> : null}
      {mayApply && snapshot.observedAt && !changed && !error ? (
        <button type="button" onClick={() => openDetail(translate('ui.request_to_add_a_public_network_resolution_record'), (stamp) => (
          <DNSRecordCreateForm asset={asset} base={base} observedAt={snapshot.observedAt} stamp={stamp} />
        ))}>{translate('ui.request_to_add_a_record')}</button>
      ) : null}
      <ul>
        {snapshot.records.map((record) => {
          const values = (record.values && formatList(record.values)) ||
            (record.value_count ? translate('ui.dns_hidden_value_count', formatNumber(record.value_count)) : '')
          const enabled = record.status === 'active' || record.status === 'enable'
          const isMX = record.type === dnsRecordTypes.mx
          const isTXT = record.type === dnsRecordTypes.txt
          const validCAA = record.type === dnsRecordTypes.caa && record.value_count <= dnsValueLimit(record.type, asset.provider) &&
            (asset.provider === 'huawei-ecs' ? !record.line : Boolean(record.line))
          const validType = isMX || validCAA || record.type === dnsRecordTypes.ipv4 || record.type === dnsRecordTypes.ipv6 ||
            (record.type === dnsRecordTypes.cname && record.name !== asset.name && record.values?.length === 1 && record.values[0] !== record.name)
          const editable = mayApply && !changed && !error && (enabled || record.status === 'disable') &&
            (isTXT ? record.txt_manageable === true : validType && Boolean(record.values?.length))
          const mayUpdate = editable && enabled && (
            (asset.provider === 'huawei-ecs' && !record.line) ||
            (['tencent-cvm', 'alibaba-ecs'].includes(asset.provider) && Boolean(record.line) &&
              (isTXT ? record.value_count === 1 : record.values?.length === 1))
          )
          return (
            <li key={record.id}>
              {[record.name, record.type, translate('ui.dns_ttl_value', formatSeconds(record.ttl)), record.status, record.line, values].filter(Boolean).join(' · ')}
              {' '}
              {editable && (enabled || !isMX || !record.values?.includes('0 .')) ? <button type="button" onClick={() => openDetail(
                enabled ? translate('ui.request_to_disable_public_network_resolution') : translate('ui.request_to_enable_public_network_resolution'),
                (stamp) => <DNSRecordStatusForm asset={asset} base={base} record={record} observedAt={snapshot.observedAt}
                  enabled={!enabled} stamp={stamp} />,
              )}>{enabled ? translate('ui.request_to_disable_resolution') : translate('ui.could_not_initialise_bonobo')}</button> : null}
              {mayUpdate ? <button type="button" onClick={() => openDetail(
                translate('ui.request_to_change_the_public_network_resolution_record'),
                (stamp) => <DNSRecordUpdateForm asset={asset} base={base} record={record} observedAt={snapshot.observedAt} stamp={stamp} />,
              )}>{translate('ui.request_to_change_address_or_ttl')}</button> : null}
              {editable && record.status === 'disable' ? <button type="button" onClick={() => openDetail(
                translate('ui.request_to_delete_the_public_network_resolution_record'),
                (stamp) => <DNSRecordDeleteForm asset={asset} base={base} record={record} observedAt={snapshot.observedAt}
                  stamp={stamp} />,
              )}>{translate('ui.request_for_deletion_resolution')}</button> : null}
            </li>
          )
        })}
      </ul>
      {changed ? <button type="button" disabled={loading} onClick={reload}>{translate('ui.reload_snapshot')}</button> : null}
      {!changed && snapshot.next ? <button type="button" disabled={loading} onClick={loadNext}>{translate('ui.load_more')}</button> : null}
    </>
  )
}
