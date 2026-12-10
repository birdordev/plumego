import { useMemo, useState } from 'react'
import { translate } from '@/shared/i18n/runtime'
import { workspaceTextDiff, type WorkspaceChange } from './workspace-diff'

const pageSize = 100
const endingName: Readonly<Record<string, string>> = { '\r\n': 'CRLF', '\n': 'LF', '\r': 'CR' }

export function WorkspaceDiffPreview({ original, draft }: { original: string; draft: string }) {
  const [open, setOpen] = useState(false)
  return <details onToggle={(event) => setOpen(event.currentTarget.open)}>
    <summary>{translate('workspace_files.diff_title')}</summary>
    {open ? <DiffBody original={original} draft={draft} /> : null}
  </details>
}

function DiffBody({ original, draft }: { original: string; draft: string }) {
  const changes = useMemo(() => workspaceTextDiff(original, draft), [original, draft])
  const [page, setPage] = useState(0)
  if (!changes) return <section>
    <p>{translate('workspace_files.diff_large')}</p>
    <h5>{translate('workspace_files.diff_original')}</h5>
    <pre className="workspace-file-preview">{original}</pre>
    <h5>{translate('workspace_files.diff_draft')}</h5>
    <pre className="workspace-file-preview">{draft}</pre>
  </section>
  if (changes.length === 0) return <p>{translate('workspace_files.edit_unchanged')}</p>
  const total = Math.ceil(changes.length / pageSize)
  const current = Math.min(page, total - 1)
  return <>
    <ul className="workspace-file-diff" aria-label={translate('workspace_files.diff_title')}>
      {changes.slice(current * pageSize, (current + 1) * pageSize).map((change) =>
        <DiffLine key={change.kind + ':' + change.line} change={change} />)}
    </ul>
    {total > 1 ? <div className="row-actions">
      <button type="button" disabled={current === 0} onClick={() => setPage(current - 1)}>{translate('ui.local_previous_page')}</button>
      <span>{translate('workspace_files.diff_page', current + 1, total)}</span>
      <button type="button" disabled={current + 1 >= total} onClick={() => setPage(current + 1)}>{translate('ui.next_page')}</button>
    </div> : null}
  </>
}

function DiffLine({ change }: { change: WorkspaceChange }) {
  const added = change.kind === 'added'
  const ending = change.content.match(/(?:\r\n|\r|\n)$/u)?.[0]
  const content = ending ? change.content.slice(0, -ending.length) : change.content
  const description = added ? translate('workspace_files.diff_added', change.line) : translate('workspace_files.diff_removed', change.line)
  return <li data-kind={change.kind}>
    <span className="sr-only">{description}</span>
    <span aria-hidden="true">{added ? '+' : '−'}{change.line}</span>
    <code>{content}</code>
    <small>{ending ? endingName[ending] : translate('workspace_files.diff_without_newline')}</small>
  </li>
}
