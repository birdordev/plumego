import { useState } from 'react'
import { translate } from '../../../shared/i18n/runtime'
type Props = { id: string; busy: boolean; setID: (id: string) => void; lookup: (mode: 'id' | 'key', value: string) => void }

export function BatchReceiptLookup({ id, busy, setID, lookup }: Props) {
  const [mode, setMode] = useState<'id' | 'key'>('id')
  const [key, setKey] = useState('')
  return <form id="lookup-batch" onSubmit={(event) => { event.preventDefault(); if (!busy) lookup(mode, mode === 'id' ? id : key) }} className="filters batch-lookup">
    <label>{translate('batches.lookup.method')}<select value={mode} disabled={busy}
      onChange={(event) => setMode(event.target.value === 'key' ? 'key' : 'id')}>
      <option value="id">{translate('ui.batch_id')}</option>
      <option value="key">{translate('batches.lookup.idempotencyKey')}</option>
    </select></label>
    {mode === 'id'
      ? <label>{translate('ui.batch_id')}<input id="batch-id" name="id" value={id} onChange={(event) => setID(event.target.value)} required maxLength={128} disabled={busy} /></label>
      : <label>{translate('batches.lookup.idempotencyKey')}<input id="batch-key" name="key" value={key} onChange={(event) => setKey(event.target.value)} required maxLength={128} disabled={busy} autoComplete="off" /></label>}
    <button disabled={busy}>{translate('ui.view_batch')}</button>
  </form>
}
