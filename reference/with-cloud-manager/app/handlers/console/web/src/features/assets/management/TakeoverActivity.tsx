import { requestErrorMessage } from '../../../shared/api/requests'
import { DetailFields } from '../../../shared/components/DetailFields'
import { DetailForm } from '../../../shared/detail/DetailForm'
import { translate } from '../../../shared/i18n/runtime'
import { reviewTakeover, type Takeover, type useManagementTakeover } from './takeover-api'

const modes: Record<Takeover['mode'], string> = {
  observe: translate('ui.instance_power_mode_observe'),
  platform: translate('ui.instance_power_mode_platform'),
  external: translate('ui.instance_power_mode_external'),
}
const coverages = {
  power: translate('ui.instance_management_coverage_power'),
  lifecycle: translate('ui.instance_management_coverage_lifecycle'),
}
const statuses: Record<Takeover['status'], string> = {
  pending: translate('ui.management_takeover_pending'),
  approved: translate('ui.management_takeover_approved'),
  rejected: translate('ui.management_takeover_rejected'),
}

export function TakeoverActivity({ path, signal, stamp, approver, activity, refresh }: {
  path: string; signal: AbortSignal; stamp: number; approver: boolean
  activity: ReturnType<typeof useManagementTakeover>; refresh: () => Promise<void>
}) {
  const { current, initial, setSaved } = activity
  if (!current) {
    return initial.state === 'error' ? <p role="alert">{requestErrorMessage(initial.error)}</p> : null
  }
  return <>
    <DetailFields fields={[
      [translate('ui.management_takeover'), statuses[current.status]],
      [translate('ui.management_takeover_target'), modes[current.mode]],
      [translate('ui.instance_management_coverage'), current.coverage ? coverages[current.coverage] : undefined],
    ]} />
    {approver && current.status === 'pending' && <DetailForm key={current.id} stamp={stamp}
      submitLabel={translate('ui.management_takeover_review')} onSaved={setSaved}
      onSubmit={async (form) => {
        const decision = form.get('decision')
        if (decision !== 'approve' && decision !== 'reject') throw new Error(translate('ui.management_takeover_choose'))
        const result = await reviewTakeover(path, current.id, decision, signal)
        if (result.status === 'approved') await refresh()
        return result
      }}>
      <label>{translate('ui.approval')}<select name="decision" required defaultValue="">
        <option value="" disabled>{translate('ui.management_takeover_choose')}</option>
        <option value="approve">{translate('ui.approve')}</option>
        <option value="reject">{translate('ui.management_takeover_reject')}</option>
      </select></label>
    </DetailForm>}
  </>
}
