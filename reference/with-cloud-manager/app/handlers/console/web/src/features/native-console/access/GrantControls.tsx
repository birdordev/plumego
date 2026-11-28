import { translate } from '../../../shared/i18n/runtime'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import type { Session } from '../../session/store'
import { grantsCollection } from '../grants/collection'
import { isVNCInstance } from '../labels'
import type { GrantDetail } from './schema'
import { decideGrant, revokeGrant } from './api'
import { SerialActivationForm } from './SerialActivationForm'

type Props = { item: GrantDetail; target: string; stamp: number; session: Session | null; reload: () => void }

export function GrantControls({ item, target, stamp, session, reload }: Props) {
  const { busy, run } = useDetailAction(stamp)
  const own = item.requester === session?.profile.principal
  const role = session?.project.role
  const supportsVNC = isVNCInstance(item.provider, item.asset_id)
  const revocable = ['awaiting_approval', 'approved'].includes(item.status) || (supportsVNC && item.status === 'in_use')
  const novnc = own && item.status === 'approved' && supportsVNC && session?.profile.native_console
  const serial = own && item.status === 'approved' && item.provider === 'aws-ec2' && session?.profile.native_serial_console

  function update(decision: 'approve' | 'reject' | 'revoke') {
    void run(() => decision === 'revoke' ? revokeGrant(target, item.revision) : decideGrant(target, item.revision, decision),
      () => { void grantsCollection.refresh(); reload() })
  }

  return <>
    <div className="row-actions">
      {item.status === 'awaiting_approval' && role === 'approver' && !own ? <>
        <button type="button" disabled={busy} onClick={() => update('approve')}>{translate('ui.visits_authorized')}</button>
        <button type="button" disabled={busy} onClick={() => update('reject')}>{translate('ui.access_denied')}</button>
      </> : null}
      {novnc ? <a target="_blank" rel="noopener noreferrer"
        href={'/console-assets/novnc/vnc.html#' + new URLSearchParams({ path: target + '/stream', autoconnect: '1', reconnect: '0' })}>{translate('ui.open_novnc')}</a> : null}
      {(own || role === 'admin') && revocable ? <button type="button" disabled={busy} onClick={() => update('revoke')}>{translate('ui.cancel_access')}</button> : null}
    </div>
    {serial ? <SerialActivationForm target={target} revision={item.revision} stamp={stamp} /> : null}
  </>
}
