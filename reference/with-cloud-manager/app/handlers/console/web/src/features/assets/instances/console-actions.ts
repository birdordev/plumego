import { translate } from '@/shared/i18n/runtime'
import type { ListAssetActions } from '../row-action'
import { showNativeRequest } from '@/features/native-console/request/open'
import { isVNCInstance } from '@/features/native-console/labels'

export const nativeAssetActions: ListAssetActions = (asset, context) => {
  if (!context.canExecute || asset.inventory_state !== 'observed' || asset.ownership_revision <= 0) return []
  if (context.nativeConsole && isVNCInstance(asset.provider, asset.id)) {
    return [{ label: translate('ui.request_for_a_visit'), run: () => showNativeRequest(asset, false) }]
  }
  if (context.nativeSerial && asset.provider === 'aws-ec2' && /^i-(?:[a-f0-9]{8}|[a-f0-9]{17})$/.test(asset.id)) {
    return [{ label: translate('ui.request_for_a_visit'), run: () => showNativeRequest(asset, true) }]
  }
  return []
}
