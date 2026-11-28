import { translate } from '../../../shared/i18n/runtime'
import { requestErrorMessage } from '../../../shared/api/requests'
import { DetailFields, type DetailField } from '../../../shared/components/DetailFields'
import { StateBadge } from '../../../shared/components/RowAction'
import { openDetail } from '../../../shared/detail/store'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { grantPurposes } from '../labels'
import { timestamp } from '../../../shared/display/time'
import { projectURL } from '../../session/project'
import { sessionSnapshot, type Session } from '../../session/store'
import { GrantControls } from './GrantControls'
import { readGrant } from './api'

export function showNativeGrant(id: string) {
  const target = projectURL() + '/console-grants/' + encodeURIComponent(id)
  const session = sessionSnapshot()
  openDetail(translate('ui.native_console_access'), (stamp, signal) =>
    <GrantDetail target={target} stamp={stamp} signal={signal} session={session} reload={() => showNativeGrant(id)} />)
}

function GrantDetail({ target, stamp, signal, session, reload }:
  { target: string; stamp: number; signal: AbortSignal; session: Session | null; reload: () => void }) {
  const result = useResourceRead(target, readGrant, signal)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert" className="notice" data-error="true">{requestErrorMessage(result.error)}</p>

  const item = result.data
  const state = item.provider === 'aws-ec2' && item.status === 'in_use' ? translate('ui.issued_4a6154fc') : <StateBadge status={item.status} />
  const fields: DetailField[] = [[translate('ui.instance'), item.asset_id], [translate('ui.account_geographical'), item.account + ' / ' + item.region],
    [translate('ui.use'), grantPurposes[item.purpose] || item.purpose], [translate('ui.applicant'), item.requester], [translate('ui.approver'), item.reviewer || '—'],
    [translate('ui.status'), state], [translate('ui.valid_period'), timestamp(item.expires_at)]]
  if (item.key_fingerprint) fields.push([translate('ui.public_key_fingerprints'), item.key_fingerprint])
  if (item.provider_request_id) fields.push([translate('ui.aws_request_id'), item.provider_request_id])

  return <>
    <DetailFields fields={fields} />
    <GrantControls item={item} target={target} stamp={stamp} session={session} reload={reload} />
  </>
}
