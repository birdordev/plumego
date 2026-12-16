import { useRef, useState } from 'react'
import { z } from 'zod'
import { request } from '@/features/session/client'
import { sessionSnapshot } from '@/features/session/store'
import { dateText } from '@/features/local-runtime/format'
import { time } from '@/shared/api/fields'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { DetailFields } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import { workspaceHref } from '@/shared/navigation/workspace-link'

const cancellation = z.object({
  id: z.string().min(1).max(128),
  status: z.enum(['requested', 'approved', 'claimed', 'succeeded', 'uncertain', 'cancelled', 'rejected']),
  approved_until: time.optional(),
})

const status = z.strictObject({
  state: z.enum(['unobserved', 'scheduled', 'reclaiming', 'reclaimed', 'cancelled']),
  not_before: time,
  observed_at: time.optional(),
  cancellation: cancellation.optional(),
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

export function NativeReclaimStatus({ target, approval }: { target: string; approval: string }) {
  const [revision, refresh] = useState(0)
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState('')
  const [submitted, setSubmitted] = useState<{ id: string; previous?: string }>()
  const requestID = useRef<string>(undefined)
  const endpoint = target + '/native-lnmp-reclaim'
  const snapshot = useMonitorRead(endpoint, readStatus, 20_000, revision, finalStatus)
  const data = snapshot?.data
  const project = sessionSnapshot()?.project
  const connector = target.split('/').at(-3)
  const current = data?.cancellation
  const pendingLocal = submitted && (!current || current.id === submitted.previous) ? submitted.id : undefined
  const cancellationID = pendingLocal ?? current?.id
  const available = !pendingLocal && (current === undefined || current.status === 'rejected' ||
    current.status === 'cancelled' || current.status === 'approved' && current.approved_until !== undefined &&
      Date.parse(current.approved_until) <= Date.now())

  async function requestCancellation() {
    setBusy(true)
    setFailure('')
    const id = requestID.current ?? crypto.randomUUID()
    requestID.current = id
    try {
      const operation = await request(endpoint + '/cancellations',
        { method: 'POST', body: JSON.stringify({ id, approval_sha256: approval }) }, cancellation)
      setSubmitted({ id: operation.id, previous: current?.id })
      requestID.current = undefined
      refresh((value) => value + 1)
    } catch (error) {
      setFailure(requestErrorMessage(error))
    } finally {
      setBusy(false)
    }
  }
  return <>
    {!snapshot && <p role="status">{translate('ui.loading_21bd738e')}</p>}
    {snapshot?.failed && <p role="alert">{requestErrorMessage(snapshot.error)}</p>}
    {data && <DetailFields fields={[
      [translate('delivery.native_reclaim_status'), stateLabel(data.state)],
      [translate('delivery.native_reclaim_not_before'), dateText(data.not_before)],
      ...(data.observed_at ? [[translate('delivery.native_reclaim_observed_at'), dateText(data.observed_at)] as const] : []),
    ]} />}
    {data?.state === 'scheduled' && available && project?.role === 'admin' &&
      <button type="button" disabled={busy} onClick={() => { void requestCancellation() }}>
        {translate('delivery.native_reclaim_request_cancel')}
      </button>}
    {cancellationID && project && connector &&
      <a href={workspaceHref(project.id, 'local-runtime', new URLSearchParams({ connector, operation: cancellationID }).toString())}>
        {translate('delivery.native_reclaim_open_cancellation')}
      </a>}
    {failure && <p role="alert">{failure}</p>}
  </>
}
