import { z } from 'zod'
import { request } from '@/features/session/client'
import { projectURL } from '@/features/session/project'
import { time } from '@/shared/api/fields'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { openDetail } from '@/shared/detail/store'
import { DetailFields } from '@/shared/components/DetailFields'
import { statuses } from '@/shared/display/status-labels'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from '@/shared/display/monitoring-values'

const release = z.object({
  id: z.string(), status: z.string(), created_at: time,
  plan: z.object({ kind: z.literal('kubernetes-release'), action: z.enum(['deploy', 'rollback']), target: z.string(), version: z.string() }),
  receipt: z.object({ status: z.string() }).optional(),
})

function readRelease(path: string, signal: AbortSignal) {
  return request(path, { signal }, release)
}

export function showPodRelease(connector: string, operation: string) {
  const path = projectURL() + '/local-connectors/' + encodeURIComponent(connector) + '/operations/' + encodeURIComponent(operation)
  openDetail(translate('pod.release_operation'), (_stamp, signal) => <ReleaseDetail path={path} signal={signal} />)
}

function ReleaseDetail({ path, signal }: { path: string; signal: AbortSignal }) {
  const result = useResourceRead(path, readRelease, signal)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { id, status, plan, receipt, created_at } = result.data
  return <DetailFields fields={[
    [translate('pod.release_operation'), id],
    [translate('ui.operation'), plan.action === 'deploy' ? translate('pod.release_deploy') : translate('pod.release_rollback')],
    [translate('pod.release_target'), plan.target],
    [translate('pod.release_version'), plan.version],
    [translate('ui.status'), statuses[status] ?? status],
    [translate('pod.created'), dateText(created_at)],
    [translate('pod.release_receipt'), receipt ? statuses[receipt.status] ?? receipt.status : translate('ui.unknown')],
  ]} />
}
