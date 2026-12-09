import { useEffect, useRef, useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { DiagnosticLines } from '@/shared/components/DiagnosticLines'
import { translate } from '@/shared/i18n/runtime'
import { readLog, requestLog, type Container, type PodLog } from './api'
import { useMonitorRead } from '@/shared/api/useMonitorRead'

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

function complete(record: PodLog) { return record.status === 'ready' || record.status === 'unavailable' }

function LogResult({ path, job }: { path: string; job: PodLog }) {
  const response = useMonitorRead(path, readLog, 5000, 0, complete)
  return <>
    {response?.failed ? <p role="alert">{requestErrorMessage(response.error)}</p> : null}
    <DiagnosticLines result={response?.data ?? job} />
  </>
}
