import { useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { amount, dateText } from '@/shared/display/monitoring-values'
import { translate } from '@/shared/i18n/runtime'
import { readRuntimeContainers, type ContainerPage, type RuntimeContainer } from './api'
import { showRuntimeContainer } from './ContainerDetail'
import { ContainerTrend, ranges, type ContainerWindow } from './ContainerTrend'
import { composeName, engineLabel, formattedSample, healthLabels, sourceStatus, stateLabels } from './labels'

type Props = {
  path: string; query: string; admin: boolean; window: string
  update: (values: Record<string, string>) => void
}

export function ContainerInventory({ path, query, admin, window, update }: Props) {
  const [after, setAfter] = useState('')
  const params = new URLSearchParams(query)
  if (after) params.set('after', after)
  const result = useMonitorRead(path + '/containers?' + params, readRuntimeContainers, 18_000)
  const data = result?.data
  const compose = params.get('compose_project') ?? ''
  const state = params.get('state') ?? ''
  const uid = params.get('uid')
  const search = params.get('q') ?? ''
  const range = Object.hasOwn(ranges, window) ? window as ContainerWindow : '15m'
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    update({ q: String(form.get('q') ?? '').trim() })
  }
  return <>
    {result?.failed ? <p role="alert">{requestErrorMessage(result.error)}</p> : null}
    {!result ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {data ? <ContainerOverview data={data} state={state} update={update} /> : null}
    <ContainerTrend path={path} range={range} compose={compose} onRange={(value) => update({ window: value })} />
    <form className="container-monitor-toolbar" onSubmit={submit}>
      <label>{translate('container_monitor.compose_project')}<select value={compose} disabled={!data}
        onChange={(event) => update({ compose_project: event.target.value, uid: '' })}>
        <option value="">{translate('container_monitor.all_projects')}</option>
        {compose && !data?.projects.includes(compose) ? <option value={compose}>{composeName(compose)}</option> : null}
        {data?.projects.map((item) => <option key={item} value={item}>{composeName(item)}</option>)}
      </select></label>
      <label>{translate('container_monitor.search')}<input name="q" defaultValue={search} maxLength={128} /></label>
      <button type="submit">{translate('pod.apply')}</button>
      {query ? <button type="button" onClick={() => update({ q: '', state: '', uid: '', compose_project: '' })}>{translate('pod.reset')}</button> : null}
      {uid ? <button type="button" onClick={() => showRuntimeContainer(path, uid, data?.source.logs_available === true && admin)}>
        {translate('container_monitor.inspect_id', uid.slice(0, 12))}
      </button> : null}
    </form>
    {data ? <section className="container-monitor-panel">
      <h2>{translate('container_monitor.list')}</h2>
      <ConsoleTable columns={[translate('ui.name'), translate('container_monitor.compose_project'), translate('ui.status'),
        translate('container_monitor.health'), translate('pod.restarts'), translate('pod.cpu'), translate('pod.memory')]}
        rows={data.items.map((item) => containerRow(item, () => showRuntimeContainer(path, item.id, admin && data.source.logs_available, item.name)))} />
      <div className="container-monitor-toolbar">
        {after ? <button type="button" onClick={() => setAfter('')}>{translate('ui.back_to_first_page')}</button> : null}
        {data.next ? <button type="button" onClick={() => setAfter(data.next ?? '')}>{translate('ui.next_page')}</button> : null}
      </div>
    </section> : null}
  </>
}

function containerRow(item: RuntimeContainer, show: () => void) {
  return {
    key: item.id,
    cells: [
      <button type="button" className="container-monitor-link" onClick={show}>{item.name}</button>,
      <div>{composeName(item.compose_project)}{item.compose_service ? <small className="minor">{item.compose_service}</small> : null}</div>,
      stateLabels[item.state], healthLabels[item.health], amount(item.restarts),
      formattedSample(item.usage, 'cpu_milli'), formattedSample(item.usage, 'memory_bytes'),
    ],
  }
}

function ContainerOverview({ data, state, update }: { data: ContainerPage; state: string; update: Props['update'] }) {
  const { source, total, unhealthy, running, measured, usage } = data
  return <>
    <div className="container-monitor-source" data-status={source.status} role="status">
      <strong>{sourceStatus[source.status]}</strong>
      <span>{engineLabel(source)}</span>
      {source.observed_at ? <span>{translate('pod.inventory_at', dateText(source.observed_at))}</span> : null}
    </div>
    <div className="container-monitor-cards">
      <button type="button" aria-pressed={state === 'running'} onClick={() => update({ state: state === 'running' ? '' : 'running' })}>
        <small>{translate('container_monitor.running')}</small><strong>{amount(running)} / {amount(total)}</strong>
      </button>
      <button type="button" aria-pressed={state === 'unhealthy'} data-unhealthy={unhealthy > 0}
        onClick={() => update({ state: state === 'unhealthy' ? '' : 'unhealthy' })}>
        <small>{translate('container_monitor.unhealthy')}</small><strong>{amount(unhealthy)}</strong>
      </button>
      <article><small>{translate('pod.cpu')}</small><strong>{formattedSample(usage, 'cpu_milli') ?? '—'}</strong></article>
      <article><small>{translate('pod.memory')}</small><strong>{formattedSample(usage, 'memory_bytes') ?? '—'}</strong></article>
    </div>
    <div className="container-monitor-toolbar">
      <span className="minor">{usage ? translate('container_monitor.coverage', measured, running) : translate('pod.no_metrics')}</span>
      <button type="button" aria-pressed={state === 'stopped'} onClick={() => update({ state: state === 'stopped' ? '' : 'stopped' })}>
        {translate('container_monitor.inactive', data.stopped)}
      </button>
    </div>
  </>
}
