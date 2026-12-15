import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { DiagnosticLines } from '@/shared/components/DiagnosticLines'
import { translate } from '@/shared/i18n/runtime'
import { readProjectLog, requestProjectLog, type ProjectLog } from './log-api'

function complete(result: ProjectLog) {
  return result.status === 'ready' || result.status === 'unavailable'
}

export function ProjectDiagnostics({ path, revision }: { path: string; revision: string }) {
  const active = useRef<AbortController>(null)
  const [job, setJob] = useState<ProjectLog>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => () => active.current?.abort(), [])

  async function start() {
    if (active.current) return
    const controller = new AbortController()
    active.current = controller
    setBusy(true)
    setError('')
    setJob(undefined)
    try {
      const job = await requestProjectLog(path, controller.signal)
      if (job.revision !== revision) throw new Error(translate('delivery.project_log_changed'))
      if (!controller.signal.aborted) setJob(job)
    } catch (reason) {
      if (!controller.signal.aborted) setError(requestErrorMessage(reason))
    } finally {
      active.current = null
      if (!controller.signal.aborted) setBusy(false)
    }
  }

  return <section>
    <h4>{translate('delivery.project_log_title')}</h4>
    <p>{translate('delivery.project_log_hint')}</p>
    <button type="button" disabled={busy} onClick={() => { void start() }}>{translate('pod.log_request')}</button>
    {error && <p role="alert">{error}</p>}
    {job && <ProjectDiagnosticResult key={job.id} path={path + '/' + encodeURIComponent(job.id)} job={job} />}
  </section>
}

function ProjectDiagnosticResult({ path, job }: { path: string; job: ProjectLog }) {
  const entry = useMonitorRead(path, readProjectLog, 3000, 0, complete)
  if (entry?.failed) return <p role="alert">{requestErrorMessage(entry.error)}</p>
  if (entry?.data && (entry.data.id !== job.id || entry.data.revision !== job.revision))
    return <p role="alert">{translate('delivery.project_log_changed')}</p>
  return <DiagnosticLines result={entry?.data ?? job} />
}
