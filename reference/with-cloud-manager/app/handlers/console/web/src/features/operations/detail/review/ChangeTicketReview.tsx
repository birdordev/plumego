import { translate } from '../../../../shared/i18n/runtime'
import type { ReactNode } from 'react'
import { requestErrorMessage } from '../../../../shared/api/requests'
import { DetailFields, type DetailField } from '../../../../shared/components/DetailFields'
import { useResourceRead } from '../../../../shared/api/useResourceRead'
import { timestamp } from '../../../../shared/display/time'
import { readChangeTicket } from './api'

type Props = {
  target: string
  signal: AbortSignal
  reload: () => void
  children: (ready: boolean) => ReactNode
}

export function ChangeTicketReview({ target, signal, reload, children }: Props) {
  const result = useResourceRead(target, readChangeTicket, signal)
  const ticket = result.state === 'ready' ? result.data : undefined
  const evidence = ticket?.evidence
  const dispatchFields = ticket?.dispatch_approvals?.map<DetailField>((approval) => [
    approval.stage === 'first_dispatch' ? translate('operations.ticket.firstDispatch') : translate('operations.ticket.launchReplay'),
    translate('operations.ticket.dispatchApproval', approval.source_revision, timestamp(approval.authorized_at), timestamp(approval.valid_until)),
  ]) ?? []
  return <>
    <section aria-label={translate('ui.external_change_orders')}>
      <h3>{translate('ui.external_change_orders')}</h3>
      {result.state === 'loading' ? <p role="status">{translate('ui.reading_worksheet')}</p> : null}
      {result.state === 'error' ? <p role="alert">{requestErrorMessage(result.error)}</p> : null}
      {ticket ? <DetailFields fields={[
        [translate('ui.policy_version'), ticket.policy_revision],
        [translate('ui.sheets'), evidence?.ticket_id ?? translate('ui.waiting_for_a_letter_from_the_outsider')],
        [translate('ui.external_approval'), ticket.ready ? translate('ui.active') : evidence?.decision === 'revoked' ? translate('ui.withdrawn') : translate('ui.no_valid_approval_at_present')],
        [translate('ui.valid_period'), evidence?.valid_until ? timestamp(evidence.valid_until) : '—'],
        ...dispatchFields,
      ]} /> : null}
      <button type="button" onClick={reload}>{translate('ui.refresh_work_sheet_status')}</button>
    </section>
    {children(ticket?.ready ?? false)}
  </>
}
