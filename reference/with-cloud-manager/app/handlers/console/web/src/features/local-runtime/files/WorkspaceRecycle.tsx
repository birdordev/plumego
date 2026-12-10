import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { submitWorkspaceRecycle, type LocalOperation, type WorkspaceRecycleBatch } from '../delivery/api'
import { readWorkspaceDigest, type WorkspaceSource } from './api'

export const workspaceRecycleLimit = 20

export function WorkspaceRecycle({ target, site, paths, close }: {
  target: string; site: WorkspaceSource; paths: string[]; close: () => void
}) {
  const [draft, setDraft] = useState<WorkspaceRecycleBatch>()
  const [results, setResults] = useState<LocalOperation[]>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const active = useRef<AbortController>(null)
  useEffect(() => () => active.current?.abort(), [])

  async function prepare(signal: AbortSignal) {
    const items = []
    for (const path of paths) {
      items.push({ id: crypto.randomUUID(), path, sha256: await readWorkspaceDigest(target, site, path, signal) })
    }
    setDraft({ workspace: site.name, generation: site.generation, action: 'trash', items })
  }

  async function submit(batch: WorkspaceRecycleBatch, signal: AbortSignal) {
    const result = await submitWorkspaceRecycle(target, batch, signal)
    if (result.items.length !== batch.items.length || !result.items.every((entry, index) => entry.id === batch.items[index].id)) {
      throw new Error(translate('workspace_files.invalid_result'))
    }
    setResults(result.items)
  }

  async function run(operation: (signal: AbortSignal) => Promise<void>) {
    if (active.current) return
    const job = new AbortController()
    active.current = job
    setBusy(true)
    setError('')
    try {
      await operation(job.signal)
    } catch (reason) {
      if (!job.signal.aborted) setError(requestErrorMessage(reason))
    } finally {
      active.current = null
      setBusy(false)
    }
  }

  return <section>
    <h4>{translate('workspace_files.recycle_title')}</h4>
    <p>{translate('workspace_files.recycle_note')}</p>
    <ul>
      {paths.map((path, index) => <li key={path}>
        <bdi>{path}</bdi>
        {draft ? <> <code>{draft.items[index].sha256}</code></> : null}
        {results ? <> <code>{results[index].id}</code></> : null}
      </li>)}
    </ul>
    {error ? <p role="alert">{error}</p> : null}
    {results ? <p role="status">{translate('workspace_files.recycle_submitted', results.length)}</p> : null}
    <div className="row-actions">
      {!draft ? <button type="button" disabled={busy} onClick={() => void run(prepare)}>
        {translate('workspace_files.recycle_prepare')}
      </button> : null}
      {draft && !results ? <button type="button" disabled={busy} onClick={() => void run((signal) => submit(draft, signal))}>
        {translate('workspace_files.edit_submit')}
      </button> : null}
      <button type="button" disabled={busy && !!draft} onClick={close}>{translate('workspace_files.recycle_close')}</button>
    </div>
  </section>
}
