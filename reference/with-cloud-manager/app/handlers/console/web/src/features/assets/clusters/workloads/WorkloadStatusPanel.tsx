import { useState } from 'react'
import { useResourceRead } from '../../../../shared/api/useResourceRead'
import { timestamp } from '../../../../shared/display/time'
import { translate } from '../../../../shared/i18n/runtime'
import type { ClusterAsset } from '../snapshot'
import { readWorkloadStatus } from './api'

const stateLabels = {
  not_configured: translate('ui.workload_watch_not_configured'),
  paused: translate('ui.workload_watch_paused'),
  pending: translate('ui.workload_watch_pending'),
  observing: translate('ui.workload_watch_observing'),
  retrying: translate('ui.workload_watch_retrying'),
  stale: translate('ui.workload_watch_stale'),
}

export function WorkloadStatusPanel({ base, cluster, signal }: { base: string; cluster: ClusterAsset; signal: AbortSignal }) {
  const [revision, setRevision] = useState(0)
  const query = new URLSearchParams({ account: cluster.account, region: cluster.region })
  const target = base + '/assets/kubernetes-clusters/' + encodeURIComponent(cluster.id) + '/workloads/status?' + query
  return <>
    <WorkloadStatusResult key={revision} target={target} signal={signal} />
    <button type="button" onClick={() => setRevision((value) => value + 1)}>{translate('ui.workload_watch_refresh')}</button>
  </>
}

function WorkloadStatusResult({ target, signal }: { target: string; signal: AbortSignal }) {
  const result = useResourceRead(target, readWorkloadStatus, signal)
  if (result.state === 'loading') return <p role="status">{translate('ui.workload_watch_loading')}</p>
  if (result.state === 'error') return <p role="status">{translate('ui.workload_watch_unavailable')}</p>
  const start = result.data.snapshot?.watch_round_started_at
  return <div role="status">
    <p>{translate('ui.workload_watch_status', stateLabels[result.data.state])}</p>
    {start && <p>{translate('ui.workload_watch_last_round', timestamp(start))}</p>}
  </div>
}
