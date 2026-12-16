import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../delivery/api'
import { validWorkspaceTarget } from './workspace-path'
import type { WorkspaceSource } from './api'
import type { DownloadItem } from './workspace-download-batch'
import { verifySelectedFile } from './workspace-selection'
import { allowsWorkspacePath } from './workspace-write-actions'
import { submitTrackedWorkspaceBatch, type WorkspaceBatchDraft } from './workspace-tracked-batch'

const bytes = new Intl.NumberFormat(consoleLocale, { style: 'unit', unit: 'byte', unitDisplay: 'narrow' })
export type WorkspaceFileBatchAction = 'copy' | 'trash' | 'move' | 'rename'

function targetPath(directory: string, source: string) {
  const name = source.slice(source.lastIndexOf('/') + 1)
  return directory === '.' ? name : directory + '/' + name
}

export function WorkspaceFileBatch({ action, target, site, selection, close }: {
  action: WorkspaceFileBatchAction; target: string; site: WorkspaceSource; selection: DownloadItem[]; close: () => void
}) {
  const paths = selection.map((item) => item.path)
  const [destination, setDestination] = useState('')
  const [names, setNames] = useState(() => new Map<string, string>())
  const [draft, setDraft] = useState<WorkspaceBatchDraft>()
  const [results, setResults] = useState<LocalOperation[]>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const active = useRef<AbortController>(null)
  useEffect(() => () => active.current?.abort(), [])
  const transferring = action !== 'trash'
  const renaming = action === 'rename'
  const titles = { copy: translate('workspace_files.copy_title'), trash: translate('workspace_files.recycle_title'),
    move: translate('workspace_files.move_title'), rename: translate('workspace_files.rename_title') }
  const notes = { copy: translate('workspace_files.copy_note'), trash: translate('workspace_files.recycle_note'),
    move: translate('workspace_files.move_note'), rename: translate('workspace_files.move_note') }
  const destinations = paths.map((path) => renaming ? path.slice(0, path.lastIndexOf('/') + 1) + (names.get(path) ?? '') : targetPath(destination, path))
  const validNames = renaming ? paths.every((path) => {
    const name = names.get(path)
    return name && !name.includes('/')
  }) : destination !== ''
  const operation = renaming ? 'move' : action
  const pathsAllowed = paths.every((path) => allowsWorkspacePath(site, operation, path, transferring ? 'sources' : 'targets')) &&
    (!transferring || destinations.every((path) => allowsWorkspacePath(site, operation, path)))
  const targetsValid = validNames && destinations.every((path, index) => !paths.includes(path) &&
    validWorkspaceTarget(path) && destinations.indexOf(path) === index)
  const valid = pathsAllowed && (!transferring || targetsValid)

  async function prepare(signal: AbortSignal) {
    const items = []
    for (const file of selection) {
      items.push({ id: crypto.randomUUID(), path: file.path, ...(await verifySelectedFile(target, site, file, signal)) })
    }
    const scope = { workspace: site.name, generation: site.generation }
    setDraft(transferring ? { action: action === 'copy' ? 'copy' : 'move', payload: { ...scope,
      items: items.map(({ path, ...item }, index) => ({ ...item, source: path, target: destinations[index] })) } } :
      { action: 'recycle', payload: { ...scope, action: 'trash', items } })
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
    <h4>{titles[action]}</h4>
    <p>{notes[action]}</p>
    {transferring && !renaming ? <label>{translate('workspace_files.copy_directory')}
      <input type="text" value={destination} disabled={!!draft || busy} maxLength={512}
        onChange={({ target: { value } }) => setDestination(value)} />
    </label> : null}
    <ul>
      {paths.map((path, index) => <li key={path}>
        <bdi>{path}</bdi>
        {renaming && !draft ? <label>{translate('workspace_files.rename_input', path)}
          <input type="text" value={names.get(path) ?? ''} disabled={busy} maxLength={128}
            onChange={({ target: { value } }) => setNames((previous) => new Map(previous).set(path, value))} />
        </label> : null}
        {transferring && valid ? <> → <bdi>{destinations[index]}</bdi></> : null}
        {draft ? <> <code>{draft.payload.items[index].sha256}</code></> : null}
        {draft && draft.payload.items[index].size !== undefined
          ? <> <small>{bytes.format(draft.payload.items[index].size ?? 0)}</small></> : null}
        {results ? <> <code>{results[index].id}</code></> : null}
      </li>)}
    </ul>
    {site.write_paths && (!transferring || targetsValid) && !pathsAllowed ? <p role="status">{translate('workspace_files.path_denied')}</p> : null}
    {error ? <p role="alert">{error}</p> : null}
    {results ? <p role="status">{translate('workspace_files.recycle_submitted', results.length)}</p> : null}
    <div className="row-actions">
      {!draft ? <button type="button" disabled={busy || !valid} onClick={() => void run(prepare)}>
        {translate('workspace_files.recycle_prepare')}
      </button> : null}
      {draft && !results ? <button type="button" disabled={busy || !valid} onClick={() => void run((signal) =>
        submitTrackedWorkspaceBatch(target, draft, signal, setResults))}>
        {translate('workspace_files.edit_submit')}
      </button> : null}
      <button type="button" disabled={busy && !!draft} onClick={close}>{translate('workspace_files.batch_close')}</button>
    </div>
  </section>
}
