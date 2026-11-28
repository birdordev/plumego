import { useDetailAction } from '../../../../shared/detail/useDetailAction'
import { translate } from '../../../../shared/i18n/runtime'
import { request } from '../../../session/client'
import { operationsCollection } from '../../history/collection'

export function OperationCancellation({ target, stamp, onSaved }: { target: string; stamp: number; onSaved: () => void }) {
  const { busy, run } = useDetailAction(stamp)
  function cancel() {
    void run(() => request(target + '/cancellation', { method: 'POST', body: '{}' }), () => {
      onSaved()
      void operationsCollection.refresh()
    })
  }
  return <div className="row-actions">
    <button type="button" disabled={busy} onClick={cancel}>{translate('ui.withdraw_undispatched_operation')}</button>
  </div>
}
