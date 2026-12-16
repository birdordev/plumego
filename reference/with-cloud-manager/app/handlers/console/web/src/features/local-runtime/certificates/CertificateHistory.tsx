import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import { dateText } from '../format'
import { readCertificateHistory, type CertificateChange } from './api'
import { tlsStates } from './labels'

const clock = new Intl.DateTimeFormat(consoleLocale, { dateStyle: 'medium', timeStyle: 'medium' })

function Snapshot({ current, earlier }: { current: CertificateChange; earlier: CertificateChange[] }) {
  const previous = earlier.find((entry) => entry.available)
  const prior = previous?.gateway === current.gateway ? previous?.sites ?? [] : []
  const removed = prior.filter((old) => !current.sites.some((site) => old.domain === site.domain))
  const rows = current.sites.map((site) => {
    let old: CertificateChange['sites'][number] | undefined
    for (const entry of earlier) {
      if (!entry.available) continue
      if (entry.gateway !== current.gateway) break
      old = entry.sites.find((candidate) => candidate.domain === site.domain)
      if (!old || old.certificate_sha256) break
    }
    const changed = old?.certificate_sha256 && site.certificate_sha256 && old.certificate_sha256 !== site.certificate_sha256
    return {
      key: site.domain, changed,
      cells: [site.domain, tlsStates[site.tls], site.http_status, dateText(site.expires_at),
        site.certificate_sha256 && <details>
          <summary>{changed ? translate('certificates.changed') : translate('certificates.show_fingerprint')}</summary>
          <code>{site.certificate_sha256}</code>
          {changed && old && <p>{translate('certificates.previous', dateText(old.expires_at))}<br />
            <code>{old.certificate_sha256}</code></p>}
        </details>],
    }
  })
  return <details>
    <summary>
      <time dateTime={current.observed_at}>{clock.format(new Date(current.observed_at))}</time>
      {' · '}{current.available ? translate('certificates.gateway_version', current.gateway, current.version) :
        translate('certificates.monitor_unavailable')}
      {rows.some(({ changed }) => changed) && <> · {translate('certificates.changed')}</>}
    </summary>
    <p>{translate('certificates.threshold', current.minimum_hours)}</p>
    {current.available && (rows.length ? <ConsoleTable columns={[
      translate('certificates.domain'), translate('certificates.tls'), translate('certificates.http'),
      translate('certificates.expires_at'), translate('certificates.fingerprint'),
    ]} rows={rows} /> : <p>{translate('certificates.empty_sites')}</p>)}
    {current.available && removed.map(({ domain }) => <p key={domain}>{translate('certificates.removed', domain)}</p>)}
  </details>
}

export function CertificateHistory({ connector, source }: { connector: string; source: string }) {
  const [open, setOpen] = useState(false)
  const endpoint = connector + '/website-certificates/history?' + new URLSearchParams({ source })
  const state = useMonitorRead(open ? endpoint : '', readCertificateHistory, 30_000)
  const entries = state?.data ?? []
  return <section>
    <button type="button" aria-expanded={open} onClick={() => setOpen(!open)}>{translate('certificates.history')}</button>
    {open && <>
      <p>{translate('certificates.history_note')}</p>
      {!state && <p role="status">{translate('ui.loading_21bd738e')}</p>}
      {state?.failed && <p role="alert">{requestErrorMessage(state.error)}</p>}
      {state?.data && !entries.length && <p>{translate('certificates.history_empty')}</p>}
      {entries.map((entry, index) => <Snapshot key={entry.observed_at} current={entry}
        earlier={entries.slice(index + 1)} />)}
    </>}
  </section>
}
