import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { readConnectors } from './api'
import { connectorStates, SnapshotPanel } from './SnapshotPanel'
import { dateText } from './format'

export default function LocalRuntimePage({ base }: { base: string }) {
  return <ConnectorWorkspace key={base} base={base + '/local-connectors'} />
}

function ConnectorWorkspace({ base }: { base: string }) {
  const [after, setAfter] = useState('')
  const [selection, setSelection] = useState('')
  const [revision, refresh] = useState(0)
  return <>
    <div className="row-actions">
      <button type="button" onClick={() => refresh((value) => value + 1)}>{translate('ui.refresh_list')}</button>
      {after ? <button type="button" onClick={() => setAfter('')}>{translate('ui.back_to_first_page')}</button> : null}
    </div>
    <ConnectorList key={after + ':' + revision}
      target={base + (after ? '?' + new URLSearchParams({ after }) : '')}
      show={setSelection} next={setAfter} />
    {selection ? <SnapshotPanel key={selection + ':' + revision}
      target={base + '/' + encodeURIComponent(selection)} close={() => setSelection('')} /> : null}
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
