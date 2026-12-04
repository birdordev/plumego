import { useEffect, useRef, useState } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '../../../../shared/api/requests'
import type { CollectionScope } from '../../../../shared/collection/store'
import { setWorkspaceNotice } from '../../../../shared/feedback/notice'
import { translate } from '../../../../shared/i18n/runtime'
import { assetsCollection } from '../collection'
import { assetCSVQuery, saveLargeAssetCSV } from './api'
import './asset-export.css'

type SaveFileWindow = Window & {
  showSaveFilePicker?: (options: { suggestedName: string }) => Promise<FileSystemFileHandle>
}

export function AssetBulkExport({ scope, filters }: { scope: CollectionScope; filters: string }) {
  const [progress, setProgress] = useState<number | null>()
  const active = useRef<AbortController>(undefined)
  useEffect(() => () => active.current?.abort(), [])

  const path = scope.base + '/assets/export-large' + assetCSVQuery(filters)
  const picker = (window as SaveFileWindow).showSaveFilePicker
  const label = translate('ui.download_large_asset_csv')
  if (typeof picker !== 'function') {
    return <a className="asset-export-link" href={path} target="_blank" rel="noopener noreferrer">{label}</a>
  }

  async function download(selectFile: NonNullable<SaveFileWindow['showSaveFilePicker']>) {
    if (active.current) return
    const controller = new AbortController()
    const { signal } = controller
    active.current = controller
    setProgress(null)
    const isCurrent = () => {
      const current = assetsCollection.snapshot()
      return !signal.aborted && current.scope === scope && current.filters === filters
    }
    try {
      const file = await selectFile.call(window, { suggestedName: 'assets.csv' })
      if (!isCurrent()) return
      await saveLargeAssetCSV(path, file, signal, (ratio) => {
        if (isCurrent()) setProgress(ratio)
      })
      if (isCurrent()) setWorkspaceNotice(translate('ui.large_asset_csv_saved'))
    } catch (error) {
      if (!isCurrent() || (error instanceof DOMException && error.name === 'AbortError')) return
      if (error instanceof ConsoleRequestError && error.status === 401) scope.onUnauthorized()
      else setWorkspaceNotice(exportError(error), true)
    } finally {
      active.current = undefined
      const current = assetsCollection.snapshot()
      if (current.scope === scope && current.filters === filters) setProgress(undefined)
    }
  }

  const running = progress !== undefined
  return <>
    <button type="button" disabled={running} onClick={() => void download(picker)}>{label}</button>
    {running && <>
      <progress className="asset-export-progress" aria-label={translate('ui.large_asset_csv_progress')} value={progress ?? undefined} max={1} />
      <button type="button" onClick={() => active.current?.abort()}>{translate('ui.cancel_large_asset_csv')}</button>
    </>}
  </>
}

function exportError(error: unknown) {
  if (error instanceof ConsoleRequestError) {
    if (error.status === 422) return translate('ui.large_asset_csv_limit')
    if (error.status === 429) return translate('ui.large_asset_csv_busy')
  }
  if (error instanceof DOMException) return translate('ui.large_asset_csv_write_failed')
  return requestErrorMessage(error)
}
