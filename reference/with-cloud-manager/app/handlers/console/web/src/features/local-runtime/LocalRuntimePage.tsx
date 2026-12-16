import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { readHostRestartFocus, type HostRestartHistoryFocus } from '@/shared/navigation/host-restart-history'
import { HostRestartHistoryPanel } from './host/HostRestartHistoryPanel'
import { translate } from '@/shared/i18n/runtime'
import { readConnectors } from './api'
import { connectorStates, SnapshotPanel } from './SnapshotPanel'
import { FirewallScanCorrelations } from './firewall-scans/FirewallScanCorrelations'
import { dateText } from './format'

export default function LocalRuntimePage({ base, filters }: { base: string; filters?: string }) {
  const query = new URLSearchParams(filters)
  const initialConnector = query.get('connector') ?? ''
  const trafficSite = query.get('traffic_site') ?? undefined
  const certificateSource = query.get('certificate_source') ?? undefined
  const operation = query.get('operation') ?? undefined
  const scanSubject = query.get('scan_incident') ?? undefined
  const openMalware = query.get('malware') === '1'
  const openDelivery = query.get('delivery') === '1'
  const restartFocus = initialConnector ? readHostRestartFocus(query) : undefined
  return <ConnectorWorkspace key={JSON.stringify([base, initialConnector, certificateSource, trafficSite, operation, openDelivery, scanSubject, openMalware, restartFocus])}
    base={base} initialConnector={initialConnector} certificateSource={certificateSource}
    trafficSite={trafficSite} operation={operation} openDelivery={openDelivery} scanSubject={scanSubject} openMalware={openMalware} restartFocus={restartFocus} />
}

function ConnectorWorkspace({ base, initialConnector, certificateSource, trafficSite, operation, openDelivery, scanSubject, openMalware, restartFocus }:
  { base: string; initialConnector: string; certificateSource?: string; trafficSite?: string; operation?: string; openDelivery: boolean; scanSubject?: string; openMalware: boolean; restartFocus?: HostRestartHistoryFocus }) {
  const connectors = base + '/local-connectors'
  const [correlate, setCorrelate] = useState(Boolean(scanSubject))
  const [subject, setSubject] = useState(scanSubject)
  const correlations = base + '/firewall-scan-correlations' + (subject ? '?' + new URLSearchParams({ subject }) : '')
  const [after, setAfter] = useState('')
  const [selection, setSelection] = useState(initialConnector)
  const [revision, refresh] = useState(0)
  return <>
    <div className="row-actions">
      <button type="button" aria-expanded={correlate}
        onClick={() => setCorrelate((open) => !open)}>{translate('scan_correlation.title')}</button>
      <button type="button" onClick={() => refresh((value) => value + 1)}>{translate('ui.refresh_list')}</button>
      {after ? <button type="button" onClick={() => setAfter('')}>{translate('ui.back_to_first_page')}</button> : null}
    </div>
    {correlate && subject ? <button type="button" onClick={() => setSubject(undefined)}>{translate('scan_correlation.show_all')}</button> : null}
    {correlate ? <FirewallScanCorrelations key={correlations + ':' + revision} target={correlations}
      selected={Boolean(subject)} show={setSelection} /> : null}
    <ConnectorList key={after + ':' + revision}
      target={connectors + (after ? '?' + new URLSearchParams({ after }) : '')}
      show={setSelection} next={setAfter} />
    {restartFocus && selection === initialConnector && <HostRestartHistoryPanel
      connector={connectors + '/' + encodeURIComponent(selection)} focus={restartFocus} />}
    {selection ? <SnapshotPanel key={selection + ':' + revision}
      target={connectors + '/' + encodeURIComponent(selection)} certificateSource={selection === initialConnector ? certificateSource : undefined}
      trafficSite={selection === initialConnector ? trafficSite : undefined}
      operation={selection === initialConnector ? operation : undefined}
      openDelivery={openDelivery && (!initialConnector || selection === initialConnector)}
      openMalware={openMalware && selection === initialConnector}
      close={() => setSelection('')} /> : null}
  </>
}

function ConnectorList({ target, show, next }: { target: string; show: (id: string) => void; next: (id: string) => void }) {
  const result = useResourceRead(target, readConnectors)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { items, next: nextId } = result.data
  return <>
    <ConsoleTable columns={[translate('ui.name'), translate('ui.status'), translate('ui.local_last_seen'), translate('ui.local_last_snapshot'), translate('ui.operation')]}
      rows={items.map((item) => ({
        key: item.id,
        cells: [item.id, connectorStates[item.status], dateText(item.last_seen_at), dateText(item.observed_at),
          <button type="button" onClick={() => show(item.id)}>{translate('ui.local_show_snapshot', item.id)}</button>],
      }))} />
    {nextId ? <button type="button" onClick={() => next(nextId)}>{translate('ui.next_page')}</button> : null}
  </>
}
