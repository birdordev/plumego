import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import { dateText } from '../format'
import { CertificateHistory } from './CertificateHistory'
import { readWebsiteCertificates } from './api'
import { tlsStates } from './labels'
import './certificates.css'

const sourceStates = {
  current: translate('certificates.current'),
  stale: translate('certificates.stale'),
  unavailable: translate('certificates.monitor_unavailable'),
  ended: translate('certificates.ended'),
}

const hours = new Intl.NumberFormat(consoleLocale)

export function WebsiteCertificatesPanel({ connector, initialSource, openDiagnostics }: {
  connector: string; initialSource?: string; openDiagnostics?: (id: string) => void
}) {
  const result = useMonitorRead(connector + '/website-certificates', readWebsiteCertificates, 30_000)
  const [selection, select] = useState(initialSource ?? '')
  const sources = result?.data ?? []
  const source = sources.find(({ source }) => source === selection) ?? sources[0]

  return <section className="website-certificates">
    <h3>{translate('certificates.title')}</h3>
    {!result ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {result?.failed ? <p role="alert">{requestErrorMessage(result.error)}</p> : null}
    {result?.data && !source ? <p>{translate('certificates.no_sources')}</p> : null}
    {source ? <>
      <label>{translate('certificates.source')}
        <select value={source.source} onChange={(event) => select(event.currentTarget.value)}>
          {sources.map((item) => <option key={item.source} value={item.source}>{item.source}</option>)}
        </select>
      </label>
      {openDiagnostics && <button type="button" onClick={() => openDiagnostics(source.source)}>
        {translate('diagnostics.certificate_timeline')}
      </button>}
      {source.gateway && source.version ? <p>{translate('certificates.gateway_version', source.gateway, source.version)}</p> : null}
      <p role={source.state === 'unavailable' || source.state === 'stale' ? 'alert' : 'status'}>{sourceStates[source.state]}</p>
      <p>{translate('certificates.last_attempt', dateText(source.last_attempt))}</p>
      <p>{translate('certificates.last_check', dateText(source.checked_at))}</p>
      <p>{translate('certificates.threshold', hours.format(source.minimum_hours))}</p>
      {source.sites.length ? <ConsoleTable columns={[
        translate('certificates.domain'), translate('certificates.tls'), translate('certificates.http'),
        translate('certificates.expires_at'), translate('certificates.fingerprint'),
      ]} rows={source.sites.map((site) => ({
        key: site.domain,
        cells: [
          site.domain, tlsStates[site.tls], site.http_status ?? '—', dateText(site.expires_at),
          site.certificate_sha256 ? <details>
            <summary>{translate('certificates.show_fingerprint')}</summary>
            <code>{site.certificate_sha256}</code>
          </details> : '—',
        ],
      }))} /> : <p>{source.checked_at ? translate('certificates.empty_sites') : translate('certificates.no_checks')}</p>}
      <CertificateHistory key={source.source} connector={connector} source={source.source} />
    </> : null}
  </section>
}
