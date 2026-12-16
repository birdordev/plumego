import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { readWorkspaceRange, type WorkspaceSource } from './api'
import { emptyDownloadCheckpoint, openDownloadCheckpoint, type DownloadCheckpointStore } from './workspace-download-checkpoint'
import { transferWorkspaceDownload } from './workspace-download-transfer'

export function WorkspaceDownload({ target, site, path, size, close }: {
  target: string; site: WorkspaceSource; path: string; size: number; close: () => void
}) {
  const checkpoint = useRef(emptyDownloadCheckpoint())
  const cache = useRef<DownloadCheckpointStore>(undefined)
  const active = useRef<AbortController>(null)
  const [restoring, setRestoring] = useState(true)
  const [busy, setBusy] = useState(false)
  const [progress, setProgress] = useState({ offset: 0, size: 0 })
  const [error, setError] = useState('')
  const [cacheWarning, setCacheWarning] = useState(false)
  const [blob, setBlob] = useState<Blob>()
  const [url, setURL] = useState('')
  const { name, generation } = site
  useEffect(() => {
    const job = new AbortController()
    async function restore() {
      const store = await openDownloadCheckpoint(target, { name, generation }, path, job.signal)
      if (job.signal.aborted) {
        store?.close()
        return
      }
      if (!store) {
        setCacheWarning(true)
        return
      }
      cache.current = store
      const state = await store.summary(job.signal)
      if (job.signal.aborted) return
      if (state) setProgress({ offset: state.offset, size: state.size })
    }
    void restore().catch(() => {
      if (!job.signal.aborted) disableCaching()
    }).finally(() => {
      if (!job.signal.aborted) setRestoring(false)
    })
    return () => { job.abort(); active.current?.abort(); stopCaching() }
  }, [target, name, generation, path])
  useEffect(() => {
    if (!blob) return
    const download = URL.createObjectURL(blob)
    setURL(download)
    return () => URL.revokeObjectURL(download)
  }, [blob])

  async function run(restart = false) {
    if (active.current || blob || restoring) return
    const job = new AbortController()
    active.current = job
    setBusy(true)
    setError('')
    try {
      const store = cache.current
      const transfer = () => receive(job.signal, restart)
      if (store) await store.exclusive(job.signal, transfer)
      else await transfer()
    } catch (failure) {
      if (!job.signal.aborted) setError(requestErrorMessage(failure))
    } finally {
      active.current = null
      setBusy(false)
    }
  }

  async function receive(signal: AbortSignal, restart: boolean) {
    if (restart) {
      await cache.current?.clear()
      checkpoint.current = emptyDownloadCheckpoint()
    } else if (cache.current) {
      checkpoint.current = emptyDownloadCheckpoint()
      const latest = await cache.current.load(signal)
      if (!latest) throw new Error(translate('workspace_files.download_checkpoint_invalid'))
      checkpoint.current = latest
    }
    signal.throwIfAborted()
    const state = checkpoint.current
    setProgress({ offset: state.offset, size: state.size ?? 0 })
    await transferWorkspaceDownload(state, size,
      (offset, revision, signal) => readWorkspaceRange(target, site, path, offset, revision, signal), async (part) => {
        if (cache.current) {
          const saved = await cache.current.append(part, part.body, state.expiresAt).catch(() => false)
          if (!saved) disableCaching()
        }
        state.parts.push(part.body)
        setProgress({ offset: part.offset + part.body.byteLength, size: part.size })
      }, signal)
    setBlob(new Blob(state.parts, { type: 'application/octet-stream' }))
    state.parts = []
  }

  function stopCaching() {
    cache.current?.close()
    cache.current = undefined
  }

  function disableCaching() {
    stopCaching()
    setCacheWarning(true)
  }

  return <section>
    <h4>{translate('workspace_files.path', '/' + path)}</h4>
    <p>{translate('workspace_files.download_note')}</p>
    {restoring ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {progress.size > 0 ? <progress max={progress.size} value={progress.offset}
      aria-label={translate('workspace_files.download_progress')} /> : null}
    {cacheWarning ? <p role="status">{translate('workspace_files.download_checkpoint_warning')}</p> : null}
    {error ? <p role="alert">{error}</p> : null}
    <div className="row-actions">
      {busy ? <button type="button" onClick={() => active.current?.abort()}>{translate('workspace_files.download_pause')}</button> : null}
      {!restoring && !busy && !blob ? <button type="button" onClick={() => void run()}>
        {progress.offset ? translate('workspace_files.download_resume') : translate('workspace_files.download_start')}
      </button> : null}
      {!restoring && !busy && !blob && (progress.offset > 0 || error || checkpoint.current.size !== undefined) ? <button type="button" onClick={() => void run(true)}>
        {translate('workspace_files.download_restart')}
      </button> : null}
      {url ? <a href={url} download={path.split('/').at(-1)}>{translate('workspace_files.download_save')}</a> : null}
      <button type="button" onClick={close}>{translate('workspace_files.download_close')}</button>
    </div>
  </section>
}
