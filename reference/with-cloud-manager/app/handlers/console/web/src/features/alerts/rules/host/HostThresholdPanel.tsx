import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { timestamp } from '@/shared/display/time'
import { translate } from '@/shared/i18n/runtime'
import { listHostSources } from './api'
import { HostThresholdRules } from './HostThresholdRules'

export function HostThresholdPanel({ base }: { base: string }) {
  const [after, setAfter] = useState('')
  const [selected, select] = useState('')
  const [generation, refresh] = useState(0)
  const params = new URLSearchParams()
  if (after) params.set('after', after)
  const page = useMonitorRead(base + '/alert-rule-sources/linux-hosts?' + params, listHostSources, 20_000, generation)
  const current = page?.data?.items.find((item) => item.connector === selected)
  const next = page?.data?.next
  function changePage(cursor: string) {
    select('')
    setAfter(cursor)
  }
  return <section aria-label={translate('host_threshold.title')}>
    <h4>{translate('host_threshold.title')}</h4>
    {!page ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {page?.failed ? <p role="alert">{requestErrorMessage(page.error)}</p> : null}
    {page?.data?.items.length ? <ConsoleTable columns={[
      translate('pod.connector'), translate('host_threshold.host'), translate('alert_rules.enabled'),
      translate('ui.local_last_seen'), translate('ui.operation'),
    ]} rows={page.data.items.map((item) => ({
      key: item.connector,
      cells: [item.connector, item.resource, translate('alert_rules.count',
        item.enabled + (item.detail_enabled ?? 0) + (item.pressure_enabled ?? 0),
        item.configured + (item.detail_configured ?? 0) + (item.pressure_configured ?? 0)),
        timestamp(item.last_seen_at), <button type="button" aria-pressed={item.connector === selected} onClick={() => select(item.connector)}>
          {translate('alert_rules.edit')}
        </button>],
    }))} /> : page?.data ? <p>{translate('host_threshold.empty')}</p> : null}
    {after ? <button type="button" onClick={() => changePage('')}>{translate('ui.back_to_first_page')}</button> : null}
    {next ? <button type="button" onClick={() => changePage(next)}>{translate('ui.next_page')}</button> : null}
    {current ? <HostThresholdRules key={current.connector + '/' + current.resource} resource={current.resource}
      target={base + '/local-connectors/' + encodeURIComponent(current.connector) + '/host-threshold-rules'}
      details={current.detail_configured !== undefined}
      pressure={current.pressure_configured !== undefined}
      onSaved={() => refresh((value) => value + 1)} /> : null}
  </section>
}
