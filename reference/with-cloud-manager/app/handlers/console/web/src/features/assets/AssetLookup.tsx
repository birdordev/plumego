import { translate } from '../../shared/i18n/runtime'
import type { Asset } from './types'
import { useAssetLookup, type LookupAssetKind } from './useAssetLookup'

type Props = {
  asset: Asset
  label: string
  field?: string
  kind?: LookupAssetKind
  stamp: number
  signal: AbortSignal
  onVerified: (instance: Asset | undefined) => void
}

export function AssetLookup({ label, field = 'instance_id', ...options }: Props) {
  const { value, verified, busy, edit, verify } = useAssetLookup(options)
  return <>
    <label>{label}<input name={field} value={value} required maxLength={128}
      onChange={(event) => edit(event.currentTarget.value)} /></label>
    <button type="button" disabled={busy} onClick={() => void verify()}>{translate('ui.check_instances')}</button>
    {verified ? <p className="hint" role="status">{translate('ui.instance_lookup_with_revision', verified.name || verified.id, verified.ownership_revision)}</p> : null}
  </>
}
