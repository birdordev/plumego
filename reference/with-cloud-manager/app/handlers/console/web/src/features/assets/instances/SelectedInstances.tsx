import { translate } from '../../../shared/i18n/runtime'
import { formatNumber } from '../../../shared/display/number'
import { useSyncExternalStore } from 'react'
import { selectionCount, subscribeSelection } from './selection-store'

export function SelectedInstances({ onBatch }: { onBatch: () => void }) {
  const count = useSyncExternalStore(subscribeSelection, selectionCount)
  return count ? <button id="selected" onClick={onBatch} type="button">{translate('ui.batch_operations_count', formatNumber(count))}</button> : null
}
