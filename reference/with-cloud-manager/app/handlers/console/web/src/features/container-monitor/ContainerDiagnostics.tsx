import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { DiagnosticLines } from '@/shared/components/DiagnosticLines'
import { useDetailAction } from '@/shared/detail/useDetailAction'
import { translate } from '@/shared/i18n/runtime'
import { readContainerDiagnostics, requestContainerDiagnostics, type ContainerDiagnostics as Log } from './api'

function complete(record: Log) { return record.status === 'ready' || record.status === 'unavailable' }

export function ContainerDiagnostics({ path, stamp, signal }: { path: string; stamp: number; signal: AbortSignal }) {
  const { busy, run } = useDetailAction(stamp)
  const [job, setJob] = useState<Log>()
  return <section className="container-monitor-panel">
    <h2>{translate('pod.diagnostic_log')}</h2>
    <p className="minor">{translate('pod.log_hint')}</p>
    <button type="button" disabled={busy} onClick={() => {
      void run(() => requestContainerDiagnostics(path + '/logs', signal), setJob)
    }}>{translate('pod.log_request')}</button>
    {job ? <DiagnosticResult key={job.id} path={path + '/logs/' + encodeURIComponent(job.id)} job={job} /> : null}
  </section>
}

function DiagnosticResult({ path, job }: { path: string; job: Log }) {
  const entry = useMonitorRead(path, readContainerDiagnostics, 4000, 0, complete)
  return <>
    {entry?.failed ? <p role="alert">{requestErrorMessage(entry.error)}</p> : null}
    <DiagnosticLines result={entry?.data ?? job} />
  </>
}
