import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import { readArchiveManifest, submitWorkspaceArchive, validWorkspaceArchiveFiles, type WorkspaceArchiveInput } from '../delivery/api'
import { supportsWorkspaceArchive, workspaceArchiveFormat } from '../delivery/workspace-archive-format'
import { readWorkspaceDigestInfo, type WorkspaceSource } from './api'
import { validWorkspaceTarget } from './workspace-path'
import { allowsWorkspacePath } from './workspace-write-actions'
import { forgetSubmissionReceipt, rememberSubmissionReceipt } from './workspace-submission-receipts'

export type WorkspaceArchiveAction = 'archive' | 'extract'
const bytes = new Intl.NumberFormat(consoleLocale, { style: 'unit', unit: 'byte', unitDisplay: 'narrow' })

export function WorkspaceArchiveForm({ action, target, site, paths, directory, close }: {
  action: WorkspaceArchiveAction; target: string; site: WorkspaceSource; paths: string[]; directory: string; close: () => void
}) {
  const [destination, setDestination] = useState(directory === '.' ? '' : directory + '/')
  const [draft, setDraft] = useState<WorkspaceArchiveInput>()
  const [operationID, setOperationID] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const active = useRef<AbortController>(null)
  useEffect(() => () => active.current?.abort(), [])
  const creating = action === 'archive'
  const pathsAllowed = allowsWorkspacePath(site, action, destination) &&
    paths.every((source) => allowsWorkspacePath(site, action, source, 'sources'))
  const archivePath = creating ? destination : paths[0] ?? ''
  const format = workspaceArchiveFormat(archivePath)
  const valid = pathsAllowed && !paths.includes(destination) && supportsWorkspaceArchive(archivePath, site.archive_tar_gzip) &&
    (creating || paths.length === 1)

  async function run(task: (signal: AbortSignal) => Promise<void>) {
    if (active.current) return
    const job = new AbortController()
    active.current = job
    setBusy(true)
    setError('')
    try {
      await task(job.signal)
    } catch (reason) {
      if (!job.signal.aborted) setError(requestErrorMessage(reason))
    } finally {
      active.current = null
      if (!job.signal.aborted) setBusy(false)
    }
  }

  async function prepare(signal: AbortSignal) {
    const files = []
    for (const path of paths) files.push({ path, ...(await readWorkspaceDigestInfo(target, site, path, signal)) })
    if (!validWorkspaceArchiveFiles(files)) throw new Error(translate('workspace_files.archive_size_invalid'))
    setDraft({ id: crypto.randomUUID(), workspace: site.name, generation: site.generation, action, target: destination, files })
  }

  async function submit(input: WorkspaceArchiveInput, signal: AbortSignal) {
    await rememberSubmissionReceipt(target, { id: input.id, action: input.action }, signal)
    signal.throwIfAborted()
    const result = await submitWorkspaceArchive(target, input, signal)
    const bound = readArchiveManifest(result.plan.manifest ?? '')
    if (result.id !== input.id || result.plan.kind !== 'workspace-archive' || result.plan.target !== input.workspace ||
      result.plan.generation !== input.generation || result.plan.resource !== input.target || result.plan.action !== input.action ||
      !bound || bound.length !== input.files.length || !bound.every((file, index) => file.path === input.files[index].path &&
        file.sha256 === input.files[index].sha256 && file.size === input.files[index].size)) {
      throw new Error(translate('workspace_files.invalid_result'))
    }
    setOperationID(result.id)
    await forgetSubmissionReceipt(target, input.id, signal)
  }

  return <section>
    <h4>{creating ? translate('workspace_files.archive_title') : translate('workspace_files.extract_title')}</h4>
    <p>{creating ? translate('workspace_files.archive_note') : translate('workspace_files.extract_note')}</p>
    <label>{creating ? translate('workspace_files.archive_target') : translate('workspace_files.extract_target')}
      <input value={destination} onChange={({ target }) => setDestination(target.value)} maxLength={512} disabled={busy || !!draft}
        placeholder={creating ? site.archive_tar_gzip
          ? translate('workspace_files.archive_formats_example')
          : translate('workspace_files.archive_zip_example') : undefined} />
    </label>
    {format && <p>{translate('workspace_files.archive_format')} <bdi>{format}</bdi></p>}
    <ul>{paths.map((path, index) => {
      const file = draft?.files[index]
      return <li key={path}><bdi>{path}</bdi> {file && <code>{file.sha256}</code>}
        {file?.size !== undefined && <> <small>{bytes.format(file.size)}</small></>}
      </li>
    })}</ul>
    {site.write_paths && validWorkspaceTarget(destination) && !pathsAllowed ? <p role="status">{translate('workspace_files.path_denied')}</p> : null}
    {error ? <p role="alert">{error}</p> : null}
    {operationID ? <p role="status">{translate('workspace_files.archive_submitted', operationID)}</p> : null}
    <div className="row-actions">
      {draft ? !operationID && <button type="button" disabled={busy || !valid} onClick={() => void run((signal) => submit(draft, signal))}>
        {translate('workspace_files.edit_submit')}
      </button> : <button type="button" disabled={busy || !valid} onClick={() => void run(prepare)}>
        {translate('workspace_files.recycle_prepare')}
      </button>}
      <button type="button" disabled={busy && !!draft} onClick={close}>{translate('workspace_files.batch_close')}</button>
    </div>
  </section>
}
