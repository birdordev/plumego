import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { TimeSeriesChart } from '@/shared/components/TimeSeriesChart'
import { dateTick } from '@/shared/display/monitoring-values'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import { dateText } from '../format'
import { readTrafficHistory, readTrafficSites } from './api'
import { WebsiteTrafficRules } from './WebsiteTrafficRules'
import './traffic.css'

const windows = [
  { id: '1h', seconds: 3600, label: translate('pod.window_1h') },
  { id: '24h', seconds: 86400, label: translate('pod.window_24h') },
  { id: '7d', seconds: 604800, label: translate('pod.window_7d') },
  { id: '30d', seconds: 29 * 86400, label: translate('traffic.window_30d') },
  { id: '90d', seconds: 89 * 86400, label: translate('traffic.window_90d') },
]

const healthLabels = {
  pending: translate('website_health.pending'),
  current: translate('website_health.current'),
  stale: translate('website_health.stale'),
  unavailable: translate('website_health.unavailable'),
} as const

const utcDay = new Intl.DateTimeFormat(consoleLocale, { month: 'short', day: 'numeric', timeZone: 'UTC' })
const number = new Intl.NumberFormat(consoleLocale, { maximumFractionDigits: 1 })
const bytes = new Intl.NumberFormat(consoleLocale, { style: 'unit', unit: 'megabyte', maximumFractionDigits: 2 })
const trafficBytes = (value: number) => bytes.format(value / 1_000_000)
const measures = [
  { id: 'requests', label: translate('traffic.requests'), format: number.format },
  { id: 'bytes_in', label: translate('traffic.received'), format: trafficBytes },
  { id: 'bytes_out', label: translate('traffic.sent'), format: trafficBytes },
  { id: 'gateway_blocks', label: translate('traffic.gateway_blocks'), format: number.format },
  { id: 'server_errors', label: translate('traffic.server_errors'), format: number.format },
] as const

export function WebsiteTrafficPanel({ connector, initialSite, openDiagnostics }: {
  connector: string; initialSite?: string; openDiagnostics?: (site: string) => void
}) {
  const endpoint = connector + '/website-traffic'
  const sites = useMonitorRead(endpoint, readTrafficSites, 30_000)
  const [selected, setSelected] = useState(initialSite ?? '')
  const items = sites?.data?.items ?? []
  const site = items.find(({ id }) => id === selected) ?? items[0]
  return <section>
    <h3>{translate('traffic.title')}</h3>
    {!sites ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {sites?.failed ? <p role="alert">{requestErrorMessage(sites.error)}</p> : null}
    {sites?.data && !site ? <p>{translate('traffic.empty_sites')}</p> : null}
    {site ? <>
      <label>{translate('traffic.site')}<select value={site.id} onChange={(event) => setSelected(event.target.value)}>
        {items.map(({ id, format }) => <option key={id} value={id}>{id} ({format})</option>)}
      </select></label>
      {openDiagnostics ? <button type="button" onClick={() => openDiagnostics(site.id)}>
        {translate('diagnostics.website_timeline')}
      </button> : null}
      <WebsiteTrafficHistory key={site.id} endpoint={endpoint + '/' + encodeURIComponent(site.id)} />
    </> : null}
  </section>
}

function WebsiteTrafficHistory({ endpoint }: { endpoint: string }) {
  const [range, setRange] = useState(windows[0])
  const [rules, setRules] = useState(false)
  const [routeFilter, setRouteFilter] = useState('')
  const [measure, setMeasure] = useState<(typeof measures)[number]>(measures[0])
  const query = new URLSearchParams({ window: range.id })
  if (routeFilter) query.set('route', routeFilter)
  const state = useMonitorRead(endpoint + '?' + query, readTrafficHistory, 30_000)
  const history = state?.data
  const daily = history?.step_seconds === 86400
  const tick = daily ? utcDay.format : dateTick
  return <>
    <div className="row-actions" aria-label={translate('pod.time_window')}>
      {windows.map((item) => <button key={item.id} type="button" aria-pressed={item === range} onClick={() => setRange(item)}>{item.label}</button>)}
    </div>
    {routeFilter ? <div className="row-actions">
      <span>{translate('traffic.route_filter', routeFilter === 'other' ? translate('traffic.other') : routeFilter)}</span>
      <button type="button" onClick={() => setRouteFilter('')}>{translate('traffic.all_routes')}</button>
    </div> : null}
    <button type="button" aria-expanded={rules} onClick={() => setRules((visible) => !visible)}>{translate('traffic.rules')}</button>
    {rules ? <WebsiteTrafficRules key={endpoint} endpoint={endpoint} /> : null}
    {daily ? <p>{translate('traffic.utc_daily')}</p> : null}
    {!state ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {state?.failed ? <p role="alert">{requestErrorMessage(state.error)}</p> : null}
    {history ? <>
      {history.site.health_status ? <p>{history.site.health_at
        ? translate('website_health.last_report', healthLabels[history.site.health_status], dateText(history.site.health_at))
        : healthLabels[history.site.health_status]}</p> : null}
      {history.site.cursor_ready !== false ? <p>{translate('traffic.ingested_at', dateText(history.site.last_seen_at))}</p> : null}
      {history.site.gaps || history.site.dropped ? <p role="status">
        {translate('traffic.coverage', number.format(history.site.gaps), number.format(history.site.dropped))}
      </p> : null}
      <TrafficSummary data={history} />
      {history.gateway_rules ? <GatewayRuleSummary report={history.gateway_rules} /> : null}
      {history.items.length ? <>
        <div className="row-actions" aria-label={translate('traffic.trend')}>
          {measures.map((item) => <button key={item.id} type="button" aria-pressed={item === measure} onClick={() => setMeasure(item)}>{item.label}</button>)}
        </div>
        <TimeSeriesChart points={history.items.map((item) => ({ at: item.at, value: item[measure.id] }))}
          step={history.step_seconds} seconds={range.seconds} measure={measure.id} floor={1} format={measure.format} tick={tick}
          pointLabel={translate('pod.chart_point')} describe={(item) => translate('pod.chart_value_remote', tick(Date.parse(item.at)), measure.format(item.value))} />
      </> : <p>{translate('pod.empty_trend')}</p>}
      {history.routes.length ? <>
        <h4>{translate('traffic.routes')}</h4>
        <ConsoleTable columns={[translate('traffic.route'), translate('traffic.requests'), translate('traffic.client_errors'), translate('traffic.server_errors'), translate('traffic.gateway_blocks')]}
          rows={history.routes.map((route) => ({
            key: route.name, cells: [<button type="button" aria-pressed={route.name === routeFilter} onClick={() => setRouteFilter(route.name)}>
              {route.name === 'other' ? translate('traffic.other') : route.name}
            </button>, number.format(route.requests),
              number.format(route.client_errors), number.format(route.server_errors), number.format(route.gateway_blocks)],
          }))} />
      </> : null}
    </> : null}
  </>
}

type History = Awaited<ReturnType<typeof readTrafficHistory>>

function duration(value?: number, overflow?: boolean) {
  if (value === undefined) return translate('ui.unknown')
  return overflow ? translate('traffic.ms_over', number.format(value)) : translate('traffic.ms_upper', number.format(value))
}

function TrafficSummary({ data: { total, latency } }: { data: History }) {
  const cards = [
    [translate('traffic.requests'), number.format(total.requests)],
    [translate('traffic.page_views'), number.format(total.page_views)],
    [translate('traffic.received'), trafficBytes(total.bytes_in)],
    [translate('traffic.sent'), trafficBytes(total.bytes_out)],
    [translate('traffic.redirects'), number.format(total.redirects)],
    [translate('traffic.client_errors'), number.format(total.client_errors)],
    [translate('traffic.gateway_blocks'), number.format(total.gateway_blocks)],
    [translate('traffic.server_errors'), number.format(total.server_errors)],
    [translate('traffic.slow'), number.format(total.slow_requests)],
    [translate('traffic.p50'), duration(latency.p50_ms, latency.p50_overflow)],
    [translate('traffic.p95'), duration(latency.p95_ms, latency.p95_overflow)],
  ]
  return <dl className="traffic-summary">
    {cards.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}
  </dl>
}

function GatewayRuleSummary({ report }: { report: NonNullable<History['gateway_rules']> }) {
  if (!report.items.length && !report.other) return null
  const rows = report.items.map(({ rule, blocks }) => ({
    key: rule, cells: [rule, number.format(blocks)],
  }))
  if (report.other) rows.push({ key: 'other', cells: [translate('traffic.gateway_rules_other'), number.format(report.other)] })
  return <>
    <h4>{translate('traffic.gateway_rules')}</h4>
    <ConsoleTable columns={[translate('traffic.gateway_rule'), translate('traffic.gateway_blocks')]} rows={rows} />
  </>
}
