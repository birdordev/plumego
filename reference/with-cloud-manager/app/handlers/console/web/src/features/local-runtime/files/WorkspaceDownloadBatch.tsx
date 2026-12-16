import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { workspaceBufferedDownloadLimit, type WorkspaceSource } from './api'
import { downloadWorkspaceBatch, zipFilename, zipSizeLimit, type DownloadItem } from './workspace-download-batch'
import { withDownloadManifest } from './workspace-download-manifests'
import { workspaceSaveFilePicker } from './workspace-download-transfer'

export function WorkspaceDownloadBatch({ target, site, items, close, manifestID }: {
  target: string; site: WorkspaceSource; items: DownloadItem[]; close: () => void; manifestID?: string
}) {
  const manifest = useRef(manifestID)
  const job = useRef<AbortController>(undefined)
  const [busy, setBusy] = useState(false)
  const [done, setDone] = useState(false)
  const [error, setError] = useState('')
  const [warning, warn] = useState(false)
  const [progress, update] = useState({ path: '', bytes: 0 })
  const picker = workspaceSaveFilePicker()
  const size = items.reduce((sum, item) => sum + item.size, 0)
  const limit = picker ? zipSizeLimit : workspaceBufferedDownloadLimit
  useEffect(() => () => job.current?.abort(), [])

  async function run() {
    if (job.current) return
    const task = new AbortController()
    job.current = task
    setBusy(true)
    setError('')
    warn(false)
    update({ path: '', bytes: 0 })
    let choosing = Boolean(picker)
    try {
      const file = await picker?.({ suggestedName: zipFilename })
      choosing = false
      await withDownloadManifest(target, site, items, task.signal, {
        id: manifest.current, saved: (id) => { manifest.current = id }, warning: () => warn(true),
        transfer: () => downloadWorkspaceBatch({ target, site, items, file, signal: task.signal,
          progress: (path, bytes) => update({ path, bytes }), cacheWarning: () => warn(true) }),
      })
      setDone(true)
    } catch (failure) {
      if (!task.signal.aborted && !(choosing && failure instanceof DOMException && failure.name === 'AbortError')) {
        setError(requestErrorMessage(failure))
      }
    } finally {
      job.current = undefined
      setBusy(false)
    }
  }
  return <section>
    <p>{translate('workspace_files.zip_note', items.length, limit / 1024 / 1024)}</p>
    <ul>{items.map(({ path }) => <li key={path}><bdi>{path}</bdi></li>)}</ul>
    {progress.path && <p><bdi>{progress.path}</bdi> <progress max={size || 1} value={progress.bytes}
      aria-label={translate('workspace_files.download_progress')} /></p>}
    {warning && <p role="status">{translate('workspace_files.download_checkpoint_warning')}</p>}
    {error && <p role="alert">{error}</p>}
    {done && <p role="status">{translate('workspace_files.zip_done')}</p>}
    {size > limit && <p role="alert">{translate('workspace_files.zip_limit')}</p>}
    <div className="row-actions">
      {!done && !busy && <button type="button" disabled={size > limit} onClick={() => void run()}>
        {translate('workspace_files.download_start')}</button>}
      {busy && <button type="button" onClick={() => job.current?.abort()}>{translate('workspace_files.download_pause')}</button>}
      <button type="button" onClick={close}>{translate('workspace_files.download_close')}</button>
    </div>
  </section>
}
