import { translate } from '../../../shared/i18n/runtime'
import { useSyncExternalStore } from 'react'
import { setWorkspaceNotice } from '../../../shared/feedback/notice'
import { assetKey, type Asset } from '../types'
import { assetSelected, setSelectedAsset, subscribeSelection } from './selection-store'

export function InstanceSelection({ asset }: { asset: Asset }) {
  const key = assetKey(asset)
  const checked = useSyncExternalStore(subscribeSelection, () => assetSelected(key))

  return <input type="checkbox" aria-label={(translate('ui.selection') + ' ') + (asset.name || asset.id)}
    checked={checked} onChange={(event) => {
      const input = event.currentTarget
      if (!setSelectedAsset(key, asset, input.checked)) {
        input.checked = false
        setWorkspaceNotice(translate('ui.select_a_maximum_of_25_instances_per_batch'), true)
      }
    }}
  />
}
