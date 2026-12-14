import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from '../format'

const site = z.object({ connector: z.string(), scope: z.string(), observed_through: time })
const report = z.object({ items: z.array(z.object({
  subject: z.string().regex(/^scan\/[0-9a-f]{64}$/).optional(),
  connector_count: z.number().int().min(2),
  sites: z.array(site).min(2).max(20),
})).max(20) })

function readCorrelations(target: string, signal: AbortSignal) {
  return request(target, { signal }, report)
}

export function FirewallScanCorrelations({ target, selected, show }: { target: string; selected: boolean; show: (connector: string) => void }) {
  const result = useResourceRead(target, readCorrelations)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  if (!result.data.items.length) return <p>{selected ? translate('scan_correlation.incident_empty') : translate('scan_correlation.empty')}</p>
  return <>
    <p>{translate('scan_correlation.coverage')}</p>
    {result.data.items.map(({ subject, connector_count, sites }, index) => <section key={subject ?? index}>
      <h3>{translate('scan_correlation.connectors', connector_count)}</h3>
      <ConsoleTable columns={[translate('ui.name'), translate('scan_correlation.scope'), translate('scan_correlation.observed')]}
        rows={sites.map((item) => ({
          key: item.connector + '/' + item.scope,
          cells: [<button type="button" onClick={() => show(item.connector)}>{item.connector}</button>,
            item.scope, dateText(item.observed_through)],
        }))} />
    </section>)}
  </>
}
