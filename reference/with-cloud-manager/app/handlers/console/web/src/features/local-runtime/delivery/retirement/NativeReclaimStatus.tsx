import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { DetailFields } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from '@/features/local-runtime/format'

const status = z.strictObject({
  state: z.enum(['unobserved', 'scheduled', 'reclaiming', 'reclaimed', 'cancelled']),
  not_before: time,
  observed_at: time.optional(),
}).refine(({ state, observed_at }) => (state === 'unobserved') === (observed_at === undefined))

function readStatus(path: string, signal: AbortSignal) {
  return request(path, { signal }, status)
}

function finalStatus(value: z.infer<typeof status>) {
  return value.state === 'reclaimed' || value.state === 'cancelled'
}

function stateLabel(state: z.infer<typeof status>['state']) {
  return {
    unobserved: translate('delivery.native_reclaim_unobserved'),
    scheduled: translate('delivery.native_reclaim_scheduled'),
    reclaiming: translate('delivery.native_reclaim_running'),
    reclaimed: translate('delivery.native_reclaim_complete'),
    cancelled: translate('delivery.native_reclaim_cancelled'),
  }[state]
}

export function NativeReclaimStatus({ target }: { target: string }) {
  const snapshot = useMonitorRead(target + '/native-lnmp-reclaim', readStatus, 20_000, 0, finalStatus)
  const data = snapshot?.data
  return <>
    {!snapshot && <p role="status">{translate('ui.loading_21bd738e')}</p>}
    {snapshot?.failed && <p role="alert">{requestErrorMessage(snapshot.error)}</p>}
    {data && <DetailFields fields={[
      [translate('delivery.native_reclaim_status'), stateLabel(data.state)],
      [translate('delivery.native_reclaim_not_before'), dateText(data.not_before)],
      ...(data.observed_at ? [[translate('delivery.native_reclaim_observed_at'), dateText(data.observed_at)] as const] : []),
    ]} />}
  </>
}
