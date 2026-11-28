import { translate } from '../../../shared/i18n/runtime'
import { useSyncExternalStore } from 'react'
import { selectionCount, subscribeSelection } from '../../assets/instances/selection-store'

type Props = {
  canExecute: boolean
  input: string
  busy: boolean
  ready: boolean
  edit: (input: string) => void
  preview: () => Promise<void>
  submit: () => Promise<void>
  action: string
  setAction: (action: string) => void
  fill: () => void
}

export function BatchRequestForm({ canExecute, input, busy, ready, edit, preview, submit, action, setAction, fill }: Props) {
  const count = useSyncExternalStore(subscribeSelection, selectionCount)
  return (
    <form id="batch-editor" hidden={!canExecute} onSubmit={(event) => { event.preventDefault(); void preview() }}>
      <div className="batch-top">
        <label>{translate('ui.apply_to_selected_instances')}<select id="batch-action" value={action} onChange={(event) => setAction(event.target.value)}>
          <option value="start">{translate('ui.start')}</option><option value="stop">{translate('ui.stop')}</option>
          <option value="reboot">{translate('ui.restart')}</option><option value="delete">{translate('ui.delete')}</option>
        </select></label>
        <button id="fill-batch" onClick={fill} type="button" hidden={count === 0} disabled={busy}>{translate('ui.fill_in_the_selected_instance')}</button>
      </div>
      <label>{translate('ui.batch_request_json')}<textarea id="batch-input" value={input} onChange={(event) => edit(event.target.value)}
        disabled={busy} rows={12} spellCheck={false} aria-describedby="batch-help" /></label>
      <p id="batch-help" className="hint">{translate('ui.maximum_25_items_per_batch_could_be_submitted_after_the_preview')}</p>
      <div className="row-actions">
        <button id="preview-batch" type="submit" className="primary" disabled={busy}>{translate('ui.preview_batch')}</button>
        <button id="submit-batch" onClick={() => void submit()} type="button" disabled={busy || !ready}>{translate('ui.submit_batch')}</button>
      </div>
    </form>
  )
}
