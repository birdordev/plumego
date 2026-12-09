import { useEffect, useRef, useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { readLog, requestLog, type Container, type PodLog } from './api'
import { dateText } from './labels'
import { useMonitorRead } from './useMonitorRead'

const statusLabels: Record<PodLog['status'], string> = {
  pending: translate('pod.log_pending'), claimed: translate('pod.log_claimed'),
  ready: translate('pod.log_ready'), unavailable: translate('pod.log_unavailable'),
}
const codes: Record<NonNullable<PodLog['result']>[number]['code'], string> = {
  startup: translate('pod.log_startup'), shutdown: translate('pod.log_shutdown'),
  timeout: translate('pod.log_timeout'), connection_refused: translate('pod.log_connection_refused'),
  out_of_memory: translate('pod.log_out_of_memory'), panic: translate('pod.log_panic'),
  health_check: translate('pod.log_health_check'), other: translate('pod.log_other'),
}
const levels: Record<NonNullable<PodLog['result']>[number]['level'], string> = {
  debug: translate('pod.log_debug'), info: translate('pod.log_info'),
  warn: translate('pod.log_warning'), error: translate('pod.log_error'), unknown: translate('ui.unknown'),
}

export function DiagnosticLog({ path, containers, signal }: { path: string; containers: Container[]; signal: AbortSignal }) {
  const requestController = useRef<AbortController>(null)
  const [job, setJob] = useState<PodLog>()
  const [error, setError] = useState<unknown>()
  const [submitting, setSubmitting] = useState(false)
  useEffect(() => () => requestController.current?.abort(), [])
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (submitting) return
    const form = new FormData(event.currentTarget)
    const controller = new AbortController()
    requestController.current?.abort()
    requestController.current = controller
    const active = AbortSignal.any([signal, controller.signal])
    setSubmitting(true)
    setError(undefined)
    try {
      const value = await requestLog(path + '/logs', active, String(form.get('container')), form.get('previous') !== null)
      if (!active.aborted) setJob(value)
    } catch (error) {
      if (!active.aborted) setError(error)
    } finally {
      if (!active.aborted) setSubmitting(false)
    }
  }
  return <section className="pod-event-section">
    <h3>{translate('pod.diagnostic_log')}</h3>
    <p className="minor">{translate('pod.log_hint')}</p>
    <form className="pod-toolbar" onSubmit={submit}>
      <label>{translate('pod.containers')}<select name="container">{containers.map((item) => <option key={item.name}>{item.name}</option>)}</select></label>
      <label className="pod-log-previous"><input type="checkbox" name="previous" />{translate('pod.log_previous')}</label>
      <button type="submit" disabled={submitting}>{translate('pod.log_request')}</button>
    </form>
    {error ? <p role="alert">{requestErrorMessage(error)}</p> : null}
    {job ? <LogResult key={job.id} path={path + '/logs/' + encodeURIComponent(job.id)} job={job} /> : null}
  </section>
}

function LogResult({ path, job }: { path: string; job: PodLog }) {
  const response = useMonitorRead(path, readLog, 5000)
  const result = response?.data ?? job
  return <>
    {response?.failed ? <p role="alert">{requestErrorMessage(response.error)}</p> : null}
    <p role="status">{statusLabels[result.status]}</p>
    {result.status === 'ready' ? <ConsoleTable columns={[translate('pod.metric_at'), translate('pod.log_level'), translate('pod.log_code')]}
      rows={(result.result ?? []).map((line, index) => ({
        key: line.at + ':' + index, cells: [dateText(line.at), levels[line.level], codes[line.code]],
      }))} /> : null}
  </>
}
