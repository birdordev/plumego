import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { submitWorkspaceCopy, submitWorkspaceRecycle, type LocalOperation, type WorkspaceCopyBatch, type WorkspaceRecycleBatch } from '../delivery/api'
import { readWorkspaceDigest, type WorkspaceSource } from './api'

export const workspaceFileBatchLimit = 20
export type WorkspaceFileBatchAction = 'copy' | 'trash'
type Draft = { action: 'copy'; payload: WorkspaceCopyBatch } | { action: 'trash'; payload: WorkspaceRecycleBatch }

const encoder = new TextEncoder()

function validTarget(path: string) {
  return encoder.encode(path).byteLength <= 512 && path.split('/').every((part) =>
    part.length > 0 && !part.startsWith('.') && encoder.encode(part).byteLength <= 128 && !/[\\\r\n\u0000]/u.test(part))
}

function targetPath(directory: string, source: string) {
  const name = source.slice(source.lastIndexOf('/') + 1)
  return directory === '.' ? name : directory + '/' + name
}

export function WorkspaceFileBatch({ action, target, site, paths, close }: {
  action: WorkspaceFileBatchAction; target: string; site: WorkspaceSource; paths: string[]; close: () => void
}) {
  const [destination, setDestination] = useState('')
  const [draft, setDraft] = useState<Draft>()
  const [results, setResults] = useState<LocalOperation[]>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const active = useRef<AbortController>(null)
  useEffect(() => () => active.current?.abort(), [])
  const copying = action === 'copy'
  const destinations = paths.map((path) => targetPath(destination, path))
  const valid = !copying || (destination !== '' && destinations.every((path, index) => !paths.includes(path) &&
    validTarget(path) && destinations.indexOf(path) === index))

  async function prepare(signal: AbortSignal) {
    const items = []
    for (const path of paths) {
      items.push({ id: crypto.randomUUID(), path, sha256: await readWorkspaceDigest(target, site, path, signal) })
    }
    const scope = { workspace: site.name, generation: site.generation }
    setDraft(copying ? { action: 'copy', payload: { ...scope,
      items: items.map(({ path, ...item }, index) => ({ ...item, source: path, target: destinations[index] })) } } :
      { action: 'trash', payload: { ...scope, action: 'trash', items } })
  }

  async function submit(batch: Draft, signal: AbortSignal) {
    const result = batch.action === 'copy' ? await submitWorkspaceCopy(target, batch.payload, signal) :
      await submitWorkspaceRecycle(target, batch.payload, signal)
    if (result.items.length !== batch.payload.items.length || !result.items.every((entry, index) => entry.id === batch.payload.items[index].id)) {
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
    <h4>{copying ? translate('workspace_files.copy_title') : translate('workspace_files.recycle_title')}</h4>
    <p>{copying ? translate('workspace_files.copy_note') : translate('workspace_files.recycle_note')}</p>
    {copying ? <label>{translate('workspace_files.copy_directory')}
      <input type="text" value={destination} disabled={!!draft || busy} maxLength={512}
        onChange={({ target: { value } }) => setDestination(value)} />
    </label> : null}
    <ul>
      {paths.map((path, index) => <li key={path}>
        <bdi>{path}</bdi>
        {copying && valid ? <> → <bdi>{destinations[index]}</bdi></> : null}
        {draft ? <> <code>{draft.payload.items[index].sha256}</code></> : null}
        {results ? <> <code>{results[index].id}</code></> : null}
      </li>)}
    </ul>
    {error ? <p role="alert">{error}</p> : null}
    {results ? <p role="status">{translate('workspace_files.recycle_submitted', results.length)}</p> : null}
    <div className="row-actions">
      {!draft ? <button type="button" disabled={busy || !valid} onClick={() => void run(prepare)}>
        {translate('workspace_files.recycle_prepare')}
      </button> : null}
      {draft && !results ? <button type="button" disabled={busy} onClick={() => void run((signal) => submit(draft, signal))}>
        {translate('workspace_files.edit_submit')}
      </button> : null}
      <button type="button" disabled={busy && !!draft} onClick={close}>{translate('workspace_files.batch_close')}</button>
    </div>
  </section>
}
