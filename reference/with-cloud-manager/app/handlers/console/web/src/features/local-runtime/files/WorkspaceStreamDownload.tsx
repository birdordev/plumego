import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { readWorkspaceRange, workspaceStreamDownloadLimit, type WorkspaceSource } from './api'
import { emptyDownloadCursor, openDownloadCheckpoint, type DownloadCheckpointStore } from './workspace-download-checkpoint'
import { transferWorkspaceDownload, workspaceSaveFilePicker, writeWorkspaceDownload } from './workspace-download-transfer'

export function WorkspaceStreamDownload({ target, site, path, size, close }: {
  target: string; site: WorkspaceSource; path: string; size: number; close: () => void
}) {
  const active = useRef<AbortController>(null)
  const cache = useRef<DownloadCheckpointStore>(undefined)
  const [restoring, setRestoring] = useState(true)
  const [busy, setBusy] = useState(false)
  const [saved, setSaved] = useState(false)
  const [progress, setProgress] = useState({ offset: 0, size })
  const [savedOffset, setSavedOffset] = useState(0)
  const [cacheWarning, setCacheWarning] = useState(false)
  const [error, setError] = useState('')
  const picker = workspaceSaveFilePicker()
  const canSave = Boolean(picker)
  const { name, generation } = site

  useEffect(() => {
    const job = new AbortController()
    if (!canSave) return
    async function restore() {
      const store = await openDownloadCheckpoint(target, { name, generation }, path, job.signal)
      if (job.signal.aborted) {
        store?.close()
        return
      }
      cache.current = store
      if (!store) {
        setCacheWarning(true)
        return
      }
      const state = await store.scan(job.signal)
      if (job.signal.aborted) return
      if (!state) throw new Error(translate('workspace_files.download_checkpoint_invalid'))
      setSavedOffset(state.offset)
      setProgress({ offset: state.offset, size: state.size ?? size })
    }
    void restore().catch((failure: unknown) => {
      if (!job.signal.aborted) setError(requestErrorMessage(failure))
    }).finally(() => {
      if (!job.signal.aborted) setRestoring(false)
    })
    return () => {
      job.abort()
      active.current?.abort()
      cache.current?.close()
      cache.current = undefined
    }
  }, [target, name, generation, path, size, canSave])

  async function run(restart = false) {
    if (active.current || !picker || restoring) return
    const job = new AbortController()
    const { signal } = job
    active.current = job
    setBusy(true)
    setSaved(false)
    setError('')
    try {
      const file = await picker({ suggestedName: path.split('/').at(-1) ?? path })
      signal.throwIfAborted()
      const store = cache.current
      const transfer = () => saveFile(file, store, restart, signal)
      if (store) await store.exclusive(signal, transfer)
      else await transfer()
      if (!signal.aborted) setSaved(true)
    } catch (failure) {
      if (!signal.aborted && !(failure instanceof DOMException && failure.name === 'AbortError')) {
        setError(requestErrorMessage(failure))
      }
    } finally {
      active.current = null
      setBusy(false)
    }
  }

  async function saveFile(file: FileSystemFileHandle, store: DownloadCheckpointStore | undefined,
    restart: boolean, signal: AbortSignal,
  ) {
    let caching = Boolean(store)
    if (restart && store) await store.clear()
    setSavedOffset(0)
    setProgress({ offset: 0, size })
    setCacheWarning(!store)
    await writeWorkspaceDownload(file, signal, async (write) => {
      const state = store && !restart ? await store.scan(signal, write) : emptyDownloadCursor()
      if (!state) throw new Error(translate('workspace_files.download_checkpoint_invalid'))
      setSavedOffset(state.offset)
      setProgress({ offset: state.offset, size: state.size ?? size })
      await transferWorkspaceDownload(state, workspaceStreamDownloadLimit,
        (offset, revision, signal) => readWorkspaceRange(target, site, path, offset, revision, signal), async (part) => {
          await write(part.body)
          const offset = part.offset + part.body.byteLength
          if (store && caching) {
            caching = await store.append(part, part.body, state.expiresAt).catch(() => false)
            if (caching) setSavedOffset(offset)
            else setCacheWarning(true)
          }
          setProgress({ offset, size: part.size })
        }, signal)
    })
    if (store) {
      try {
        await store.clear()
        setSavedOffset(0)
      } catch (failure) {
        setError(requestErrorMessage(failure))
      }
    }
  }

  return <section>
    <h4>{translate('workspace_files.path', '/' + path)}</h4>
    <p>{picker ? translate('workspace_files.download_stream_note') : translate('workspace_files.download_stream_unsupported')}</p>
    {restoring && picker ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {cacheWarning ? <p role="status">{translate('workspace_files.download_checkpoint_warning')}</p> : null}
    {saved ? <p role="status">{translate('workspace_files.download_stream_saved')}</p> : null}
    {error ? <p role="alert">{error}</p> : null}
    {picker && progress.size > 0 ? <progress max={progress.size} value={progress.offset}
      aria-label={translate('workspace_files.download_progress')} /> : null}
    <div className="row-actions">
      {picker && !restoring && !busy && !saved ? <button type="button" onClick={() => void run()}>
        {savedOffset ? translate('workspace_files.download_resume') : translate('workspace_files.download_stream_start')}
      </button> : null}
      {picker && !restoring && !busy && !saved && cache.current && (savedOffset > 0 || error) ?
        <button type="button" onClick={() => void run(true)}>{translate('workspace_files.download_restart')}</button> : null}
      {busy ? <button type="button" onClick={() => active.current?.abort()}>{translate('workspace_files.download_pause')}</button> : null}
      <button type="button" onClick={close}>{translate('workspace_files.download_close')}</button>
    </div>
  </section>
}
