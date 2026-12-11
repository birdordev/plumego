import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { readWorkspaceRange, type WorkspaceSource } from './api'
import { emptyDownloadCheckpoint, openDownloadCheckpoint, type DownloadCheckpointStore } from './workspace-download-checkpoint'

export function WorkspaceDownload({ target, site, path, close }: {
  target: string; site: WorkspaceSource; path: string; close: () => void
}) {
  const checkpoint = useRef(emptyDownloadCheckpoint())
  const cache = useRef<DownloadCheckpointStore>(undefined)
  const active = useRef<AbortController>(null)
  const [restoring, setRestoring] = useState(true)
  const [busy, setBusy] = useState(false)
  const [progress, setProgress] = useState({ offset: 0, size: 0 })
  const [error, setError] = useState('')
  const [blob, setBlob] = useState<Blob>()
  const [url, setURL] = useState('')
  useEffect(() => {
    const job = new AbortController()
    async function restore() {
      const store = await openDownloadCheckpoint(target, site, path)
      if (job.signal.aborted) {
        store?.close()
        return
      }
      if (!store) return
      cache.current = store
      const state = await store.load()
      if (job.signal.aborted) return
      checkpoint.current = state
      setProgress({ offset: state.offset, size: state.size ?? 0 })
    }
    void restore().catch(() => {
      if (!job.signal.aborted) stopCaching()
    }).finally(() => {
      if (!job.signal.aborted) setRestoring(false)
    })
    return () => { job.abort(); active.current?.abort(); stopCaching() }
  }, [target, site, path])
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
      if (restart) {
        await cache.current?.clear().catch(stopCaching)
        checkpoint.current = emptyDownloadCheckpoint()
        setProgress({ offset: 0, size: 0 })
      }
      const state = checkpoint.current
      if (state.offset === state.size) {
        const check = await readWorkspaceRange(target, site, path, 0, state.revision, job.signal)
        if (check.size !== state.size) throw new Error(translate('workspace_files.invalid_result'))
      }
      while (state.size === undefined || state.offset < state.size) {
        const part = await readWorkspaceRange(target, site, path, state.offset, state.revision, job.signal)
        job.signal.throwIfAborted()
        if (state.size !== undefined && part.size !== state.size) throw new Error(translate('workspace_files.invalid_result'))
        if (cache.current) {
          const saved = await cache.current.append(part, part.body, state.expiresAt).catch(() => false)
          if (!saved) stopCaching()
        }
        state.parts.push(part.body)
        state.revision = part.revision
        state.size = part.size
        state.offset += part.body.byteLength
        setProgress({ offset: state.offset, size: part.size })
        job.signal.throwIfAborted()
      }
      job.signal.throwIfAborted()
      setBlob(new Blob(state.parts, { type: 'application/octet-stream' }))
      state.parts = []
    } catch (failure) {
      if (!job.signal.aborted) setError(requestErrorMessage(failure))
    } finally {
      active.current = null
      setBusy(false)
    }
  }

  function stopCaching() {
    cache.current?.close()
    cache.current = undefined
  }

  return <section>
    <h4>{translate('workspace_files.path', '/' + path)}</h4>
    <p>{translate('workspace_files.download_note')}</p>
    {restoring ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {progress.size > 0 ? <progress max={progress.size} value={progress.offset}
      aria-label={translate('workspace_files.download_progress')} /> : null}
    {error ? <p role="alert">{error}</p> : null}
    <div className="row-actions">
      {busy ? <button type="button" onClick={() => active.current?.abort()}>{translate('workspace_files.download_pause')}</button> : null}
      {!restoring && !busy && !blob ? <button type="button" onClick={() => void run()}>
        {progress.offset ? translate('workspace_files.download_resume') : translate('workspace_files.download_start')}
      </button> : null}
      {!restoring && !busy && !blob && checkpoint.current.size !== undefined ? <button type="button" onClick={() => void run(true)}>
        {translate('workspace_files.download_restart')}
      </button> : null}
      {url ? <a href={url} download={path.split('/').at(-1)}>{translate('workspace_files.download_save')}</a> : null}
      <button type="button" onClick={close}>{translate('workspace_files.download_close')}</button>
    </div>
  </section>
}
