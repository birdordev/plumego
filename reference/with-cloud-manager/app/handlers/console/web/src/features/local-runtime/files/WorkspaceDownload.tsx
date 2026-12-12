import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { readWorkspaceRange, workspaceRangeSize, type WorkspaceSource } from './api'
import { emptyDownloadCheckpoint, openDownloadCheckpoint, type DownloadCheckpointStore } from './workspace-download-checkpoint'

const downloadWindow = 4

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
      const store = await openDownloadCheckpoint(target, site, path, job.signal)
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
      await cache.current?.clear().catch(stopCaching)
      checkpoint.current = emptyDownloadCheckpoint()
    } else if (cache.current) {
      const latest = await cache.current.load(true).catch(() => { stopCaching(); return undefined })
      if (latest) checkpoint.current = latest
    }
    signal.throwIfAborted()
    const state = checkpoint.current
    setProgress({ offset: state.offset, size: state.size ?? 0 })
    if (state.offset === state.size) {
      const check = await readWorkspaceRange(target, site, path, 0, state.revision, signal)
      if (check.size !== state.size || check.revision !== state.revision) throw new Error(translate('workspace_files.invalid_result'))
    }
    while (state.size === undefined || state.offset < state.size) {
      const { offset, size, revision } = state
      const count = size === undefined ? 1 : Math.min(downloadWindow, Math.ceil((size - offset) / workspaceRangeSize))
      const parts = await Promise.allSettled(Array.from({ length: count }, (_, i) =>
        readWorkspaceRange(target, site, path, offset + i * workspaceRangeSize, revision, signal)))
      for (const result of parts) {
        signal.throwIfAborted()
        if (result.status === 'rejected') throw result.reason
        const part = result.value
        if (part.offset !== state.offset || state.size !== undefined && (part.size !== state.size || part.revision !== state.revision)) {
          throw new Error(translate('workspace_files.invalid_result'))
        }
        if (cache.current) {
          const saved = await cache.current.append(part, part.body, state.expiresAt).catch(() => false)
          if (!saved) stopCaching()
        }
        state.parts.push(part.body)
        state.revision = part.revision
        state.size = part.size
        state.offset += part.body.byteLength
        setProgress({ offset: state.offset, size: part.size })
      }
    }
    signal.throwIfAborted()
    setBlob(new Blob(state.parts, { type: 'application/octet-stream' }))
    state.parts = []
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
