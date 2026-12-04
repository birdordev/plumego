import { translate } from '../../../shared/i18n/runtime'
import { useEffect, useRef, useState } from 'react'
import { downloadBlob } from '../../../shared/api/download'
import { requestErrorMessage } from '../../../shared/api/requests'
import type { CollectionScope } from '../../../shared/collection/store'
import { setWorkspaceNotice } from '../../../shared/feedback/notice'
import { request } from '../../session/client'
import { assetsCollection } from './collection'
import { AssetBulkExport } from './export/AssetBulkExport'
import { assetCSVQuery } from './export/api'
import { showAssetHistory, showAssetTopology } from './inspection/drawers'

export function AssetInspectionActions({ scope, filters }: { scope: CollectionScope; filters: string }) {
  const [downloading, setDownloading] = useState(false)
  const active = useRef<AbortController>(undefined)
  useEffect(() => () => active.current?.abort(), [])

  function inspect(show: (base: string, filters: string) => void) {
    show(scope.base, filters)
  }

  async function exportAssets() {
    if (active.current) return
    const controller = new AbortController()
    const { signal } = controller
    const isCurrent = () => {
      const current = assetsCollection.snapshot()
      return !signal.aborted && current.scope === scope && current.filters === filters
    }
    active.current = controller
    setDownloading(true)
    try {
      const blob = await request(scope.base + '/assets/export' + assetCSVQuery(filters), { csv: true, signal })
      if (isCurrent()) downloadBlob(blob, 'assets.csv')
    } catch (error) {
      if (isCurrent()) setWorkspaceNotice(requestErrorMessage(error), true)
    } finally {
      active.current = undefined
      if (!signal.aborted) setDownloading(false)
    }
  }

  return <>
    <button type="button" onClick={() => inspect(showAssetHistory)}>{translate('ui.recording_of_changes_in_assets')}</button>
    <button type="button" onClick={() => inspect(showAssetTopology)}>{translate('ui.assets_boom')}</button>
    <button type="button" disabled={downloading} onClick={() => void exportAssets()}>{translate('ui.download_assets_csv')}</button>
    <AssetBulkExport scope={scope} filters={filters} />
  </>
}
