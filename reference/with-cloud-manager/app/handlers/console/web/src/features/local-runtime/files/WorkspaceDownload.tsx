import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { readWorkspaceRange, type WorkspaceSource } from './api'

type Checkpoint = { offset: number; size?: number; revision?: string; parts: Uint8Array<ArrayBuffer>[] }

export function WorkspaceDownload({ target, site, path, close }: {
  target: string; site: WorkspaceSource; path: string; close: () => void
}) {
  const checkpoint = useRef<Checkpoint>({ offset: 0, parts: [] })
  const active = useRef<AbortController>(null)
  const [busy, setBusy] = useState(false)
  const [progress, setProgress] = useState({ offset: 0, size: 0 })
  const [error, setError] = useState('')
  const [blob, setBlob] = useState<Blob>()
  const [url, setURL] = useState('')
  useEffect(() => () => active.current?.abort(), [])
  useEffect(() => {
    if (!blob) return
    const download = URL.createObjectURL(blob)
    setURL(download)
    return () => URL.revokeObjectURL(download)
  }, [blob])

  async function run(restart = false) {
    if (active.current || blob) return
    if (restart) {
      checkpoint.current = { offset: 0, parts: [] }
      setProgress({ offset: 0, size: 0 })
    }
    const job = new AbortController()
    active.current = job
    setBusy(true)
    setError('')
    const state = checkpoint.current
    try {
      do {
        const part = await readWorkspaceRange(target, site, path, state.offset, state.revision, job.signal)
        job.signal.throwIfAborted()
        if (state.size !== undefined && part.size !== state.size) throw new Error(translate('workspace_files.invalid_result'))
        state.parts.push(part.body)
        state.revision = part.revision
        state.size = part.size
        state.offset += part.body.byteLength
        setProgress({ offset: state.offset, size: part.size })
      } while (state.offset < state.size)
      setBlob(new Blob(state.parts, { type: 'application/octet-stream' }))
      state.parts = []
    } catch (failure) {
      if (!job.signal.aborted) setError(requestErrorMessage(failure))
    } finally {
      active.current = null
      setBusy(false)
    }
  }

  return <section>
    <h4>{translate('workspace_files.path', '/' + path)}</h4>
    <p>{translate('workspace_files.download_note')}</p>
    {progress.size > 0 ? <progress max={progress.size} value={progress.offset}
      aria-label={translate('workspace_files.download_progress')} /> : null}
    {error ? <p role="alert">{error}</p> : null}
    <div className="row-actions">
      {busy ? <button type="button" onClick={() => active.current?.abort()}>{translate('workspace_files.download_pause')}</button> : null}
      {!busy && !blob ? <button type="button" onClick={() => void run()}>
        {progress.offset ? translate('workspace_files.download_resume') : translate('workspace_files.download_start')}
      </button> : null}
      {!busy && !blob && progress.offset > 0 ? <button type="button" onClick={() => void run(true)}>
        {translate('workspace_files.download_restart')}
      </button> : null}
      {url ? <a href={url} download={path.split('/').at(-1)}>{translate('workspace_files.download_save')}</a> : null}
      <button type="button" onClick={close}>{translate('workspace_files.download_close')}</button>
    </div>
  </section>
}
