import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { timestamp } from '../../../shared/display/time'
import { translate } from '../../../shared/i18n/runtime'
import { request } from '../../session/client'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'
import { cacheRecoverySourcesSchema } from './schema'

const read = (target: string, signal: AbortSignal) => request(target, { signal }, cacheRecoverySourcesSchema)

export function ClassicRecoverySources({ asset, signal, onSelect }: { asset: Asset; signal: AbortSignal; onSelect: (id: string) => void }) {
  const [cursors, setCursors] = useState([''])
  const [reload, setReload] = useState(0)
  const params = new URLSearchParams({ account: asset.account, region: asset.region, limit: '10' })
  const cursor = cursors.at(-1)
  if (cursor) params.set('cursor', cursor)
  const target = projectURL() + '/assets/caches/' + encodeURIComponent(asset.id) + '/recovery-sources?' + params
  return <>
    <p>{translate('ui.cache_recovery_source_hint')}</p>
    <ClassicSourcesPage key={target + '/' + reload} target={target} signal={signal} onSelect={onSelect}
      next={(value) => setCursors((history) => [...history, value])} />
    {cursor && <button type="button" onClick={() => setCursors((history) => history.slice(0, -1))}>{translate('ui.previous_page')}</button>}
    <button type="button" onClick={() => {
      setCursors([''])
      setReload((value) => value + 1)
    }}>{translate('ui.reread_snapshot')}</button>
  </>
}

function ClassicSourcesPage({ target, signal, onSelect, next }: {
  target: string; signal: AbortSignal; onSelect: (id: string) => void; next: (cursor: string) => void
}) {
  const result = useResourceRead(target, read, signal)
  if (result.state === 'loading') return <p role="status">{translate('ui.reading_backup_snapshots')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const page = result.data
  return <>
    <ConsoleTable columns={[
      translate('ui.cache_recovery_backup_operation'), translate('ui.end_time_f5027644'),
      translate('ui.cache_backup_expires_at'), translate('ui.cache_recovery_file_count'), translate('ui.actions'),
    ]} rows={page.items.map((item) => ({ key: item.backup_operation_id, cells: [
      item.backup_operation_id, timestamp(item.completed_at), timestamp(item.not_after), item.file_count,
      <button type="button" disabled={Date.parse(item.not_after) <= Date.now()} onClick={() => onSelect(item.backup_operation_id)}>
        {translate('ui.cache_recovery_use_backup')}
      </button>,
    ] }))} />
    {page.next && <button type="button" onClick={() => { if (page.next) next(page.next) }}>{translate('ui.next_page')}</button>}
  </>
}
