import { useState, type FormEvent } from 'react'
import { projectURL } from '@/features/session/project'
import { sessionSnapshot } from '@/features/session/store'
import { WebsiteTrafficRules } from '@/features/local-runtime/traffic/WebsiteTrafficRules'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { timestamp } from '@/shared/display/time'
import { translate } from '@/shared/i18n/runtime'
import { workspaceHref } from '@/shared/navigation/workspace-link'
import { HostThresholdPanel } from './host/HostThresholdPanel'
import { PodThresholdPanel } from './pod/PodThresholdPanel'
import { ContainerThresholdPanel } from './container/ContainerThresholdPanel'
import { listWebsiteRuleSources, ruleSourceLabel } from './api'

export function AlertRulesPanel() {
  const base = projectURL()
  const project = sessionSnapshot()?.project.id
  const [connector, setConnector] = useState('')
  const [after, setAfter] = useState('')
  const [selected, select] = useState('')
  const [generation, refresh] = useState(0)
  const filters = new URLSearchParams()
  if (connector) filters.set('connector', connector)
  if (after) filters.set('after', after)
  const page = useMonitorRead(base + '/alert-rule-sources/website-traffic?' + filters, listWebsiteRuleSources, 20_000, generation)
  const current = page?.data?.items.find((item) => item.connector + '/' + item.site === selected)
  const reload = () => refresh((value) => value + 1)
  function changePage(cursor: string) {
    select('')
    setAfter(cursor)
  }
  function filter(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const next = String(new FormData(event.currentTarget).get('connector') ?? '').trim()
    if (next && !ruleSourceLabel.test(next)) return
    setConnector(next)
    changePage('')
    reload()
  }
  return <section aria-label={translate('alert_rules.title')}>
    <h3>{translate('alert_rules.title')}</h3>
    <h4>{translate('alert_rules.website')}</h4>
    <form className="row-actions" onSubmit={filter}>
      <label>{translate('pod.connector')}<input name="connector" pattern="[A-Za-z0-9][A-Za-z0-9_.\-]{0,127}" maxLength={128} /></label>
      <button type="submit">{translate('alert_rules.filter')}</button>
    </form>
    {!page ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {page?.failed ? <p role="alert">{requestErrorMessage(page.error)}</p> : null}
    {page?.data?.items.length ? <ConsoleTable columns={[
      translate('pod.connector'), translate('alert_rules.site'), translate('alert_rules.enabled'),
      translate('ui.local_last_seen'), translate('ui.operation'),
    ]} rows={page.data.items.map((item) => {
      const id = item.connector + '/' + item.site
      return { key: id, cells: [item.connector, item.site, translate('alert_rules.count', item.enabled, item.configured),
        timestamp(item.last_seen_at), <button type="button" aria-pressed={id === selected} onClick={() => select(id)}>
          {translate('alert_rules.edit')}
        </button>] }
    })} /> : page?.data ? <p>{translate('alert_rules.empty')}</p> : null}
    {after ? <button type="button" onClick={() => changePage('')}>{translate('ui.back_to_first_page')}</button> : null}
    {page?.data?.next ? <button type="button" onClick={() => changePage(page.data?.next ?? '')}>{translate('ui.next_page')}</button> : null}
    {current ? <section>
      <h4>{current.connector} / {current.site}</h4>
      <WebsiteTrafficRules key={selected} endpoint={base + '/local-connectors/' + encodeURIComponent(current.connector) +
        '/website-traffic/' + encodeURIComponent(current.site)} onSaved={reload} />
    </section> : null}
    <HostThresholdPanel base={base} />
    <PodThresholdPanel base={base} />
    <ContainerThresholdPanel base={base} />
    {project ? <section>
      <h4>{translate('alert_rules.budget')}</h4>
      <div className="row-actions">
        <a href={workspaceHref(project, 'project-budget')}>{translate('ui.project_budget')}</a>
        <a href={workspaceHref(project, 'billing-budget')}>{translate('alert_rules.account_budget')}</a>
      </div>
    </section> : null}
  </section>
}
