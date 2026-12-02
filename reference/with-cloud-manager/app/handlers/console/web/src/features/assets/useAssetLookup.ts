import { translate } from '../../shared/i18n/runtime'
import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '../../shared/api/requests'
import { setDetailNotice } from '../../shared/detail/store'
import type { Asset } from './types'
import { findEditableAsset } from './lookup-api'

export type LookupAssetKind = 'instance' | 'cache-instance' | 'database-instance'

type Options = {
  asset: Asset
  kind?: LookupAssetKind
  stamp: number
  signal: AbortSignal
  onVerified: (instance: Asset | undefined) => void
}

export function useAssetLookup({ asset, kind = 'instance', stamp, signal, onVerified }: Options) {
  const [value, setValue] = useState('')
  const [verified, setVerified] = useState<Asset>()
  const [busy, setBusy] = useState(false)
  const lookup = useRef<AbortController>(undefined)

  useEffect(() => () => lookup.current?.abort(), [])

  function reset() {
    lookup.current?.abort()
    lookup.current = undefined
    setBusy(false)
    setVerified(undefined)
    onVerified(undefined)
    setDetailNotice(stamp)
  }

  async function verify() {
    reset()
    const id = value.trim()
    if (!id) {
      setDetailNotice(stamp, translate('ui.please_fill_in_the_instance_id'), true)
      return
    }

    const controller = new AbortController()
    const readSignal = AbortSignal.any([signal, controller.signal])
    lookup.current = controller
    setBusy(true)
    try {
      const instance = await findEditableAsset(asset, id, kind, readSignal)
      if (readSignal.aborted) return
      if (!instance) {
        setDetailNotice(stamp, translate('ui.no_actionable_instances_can_be_found_in_current_projects_and_acco'), true)
        return
      }
      setVerified(instance)
      onVerified(instance)
    } catch (error) {
      if (!readSignal.aborted) setDetailNotice(stamp, requestErrorMessage(error), true)
    } finally {
      if (!readSignal.aborted) setBusy(false)
      if (lookup.current === controller) lookup.current = undefined
    }
  }

  function edit(next: string) {
    setValue(next)
    reset()
  }

  return { value, verified, busy, edit, verify }
}
