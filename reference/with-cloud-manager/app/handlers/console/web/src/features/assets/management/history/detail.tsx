import { requestErrorMessage } from '../../../../shared/api/requests'
import { useResourceRead } from '../../../../shared/api/useResourceRead'
import { DetailFields } from '../../../../shared/components/DetailFields'
import { openDetail } from '../../../../shared/detail/store'
import { timestamp } from '../../../../shared/display/time'
import { translate } from '../../../../shared/i18n/runtime'
import { request } from '../../../session/client'
import { TakeoverSummary } from '../TakeoverActivity'
import { takeoverRecordSchema } from './collection'

function readRecord(target: string, signal: AbortSignal) {
  return request(target, { signal }, takeoverRecordSchema)
}

export function showTakeoverRecord(base: string, id: string) {
  const target = base + '/management-takeovers/' + encodeURIComponent(id)
  openDetail(translate('ui.management_takeover'), (stamp, signal) => <TakeoverRecordDetails key={stamp} target={target} signal={signal} />)
}

function TakeoverRecordDetails({ target, signal }: { target: string; signal: AbortSignal }) {
  const result = useResourceRead(target, readRecord, signal)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_page')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const item = result.data
  return <>
    <DetailFields fields={[
      [translate('ui.management_takeover_id'), item.id], [translate('ui.resources'), item.name || item.asset_id],
      [translate('ui.resource_id'), item.asset_id], [translate('ui.resource_type'), item.kind || undefined],
      [translate('ui.cloud_account'), item.account || undefined], [translate('ui.region'), item.region || undefined],
      [translate('ui.applicant'), item.requester], [translate('ui.management_takeover_created_at'), timestamp(item.created_at)],
      [translate('ui.expires_at'), timestamp(item.expires_at)],
      ...(item.reviewer ? [[translate('ui.management_takeover_reviewer'), item.reviewer] as const] : []),
      ...(item.reviewed_at ? [[translate('ui.management_takeover_reviewed_at'), timestamp(item.reviewed_at)] as const] : []),
    ]} />
    <TakeoverSummary takeover={item} />
  </>
}
