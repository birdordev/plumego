import { requestErrorMessage } from '../../../shared/api/requests'
import { DetailFields } from '../../../shared/components/DetailFields'
import { translate } from '../../../shared/i18n/runtime'
import { type Takeover, type useManagementTakeover } from './takeover-api'
import { TakeoverReviewForm } from './TakeoverReviewForm'

export const takeoverModes: Record<Takeover['mode'], string> = {
  observe: translate('ui.instance_power_mode_observe'),
  platform: translate('ui.instance_power_mode_platform'),
  external: translate('ui.instance_power_mode_external'),
}
const coverages = {
  power: translate('ui.instance_management_coverage_power'),
  lifecycle: translate('ui.instance_management_coverage_lifecycle'),
}
export const takeoverStatuses = {
  pending: translate('ui.management_takeover_pending'),
  approved: translate('ui.management_takeover_approved'),
  rejected: translate('ui.management_takeover_rejected'),
  expired: translate('ui.management_takeover_expired'),
  stale: translate('ui.management_takeover_stale'),
}

export function TakeoverSummary({ takeover }: { takeover: Pick<Takeover, 'coverage' | 'mode'> & { status: keyof typeof takeoverStatuses } }) {
  return <DetailFields fields={[
    [translate('ui.management_takeover'), takeoverStatuses[takeover.status]],
    [translate('ui.management_takeover_target'), takeoverModes[takeover.mode]],
    [translate('ui.instance_management_coverage'), takeover.coverage ? coverages[takeover.coverage] : undefined],
  ]} />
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
    <TakeoverSummary takeover={current} />
    {approver && current.status === 'pending' && <TakeoverReviewForm path={path} stamp={stamp} signal={signal}
      id={current.id} onSaved={setSaved} refresh={refresh} />}
  </>
}
