import { translate } from '../../../shared/i18n/runtime'
type Props = { id: string; busy: boolean; setID: (id: string) => void; lookup: () => void }

export function BatchReceiptLookup({ id, busy, setID, lookup }: Props) {
  return <form id="lookup-batch" onSubmit={(event) => { event.preventDefault(); lookup() }} className="filters batch-lookup">
    <label>{translate('ui.batch_id')}<input id="batch-id" name="id" value={id} onChange={(event) => setID(event.target.value)} required maxLength={128} /></label>
    <button disabled={busy}>{translate('ui.view_batch')}</button>
  </form>
}
