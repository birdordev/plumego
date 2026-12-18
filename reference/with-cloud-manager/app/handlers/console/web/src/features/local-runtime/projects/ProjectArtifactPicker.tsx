import { GitRevision, matchesRevision } from './GitRelease'
import { useContext, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { readOperation } from '../delivery/api'
import { listWorkspaces } from '../files/api'
import { readWorkspaceOperationHistory } from '../files/history/api'
import { WorkspaceUpload } from '../files/WorkspaceUpload'
import { allowsWorkspaceWrite } from '../files/workspace-write-actions'
import { projectArtifactUpload, type ProjectArtifactIntake } from './release-schema'

function inIntake(path: string, intake: ProjectArtifactIntake) {
  return path.split('/').slice(0, -1).join('/') === intake.directory
}

export function ProjectArtifactPicker({ connector, intake, disabled }: {
  connector: string; intake: ProjectArtifactIntake; disabled: boolean;
}) {
  const [selected, select] = useState('')
  const [reference, setReference] = useState('')
  const [revision, refresh] = useState(0)
  const [uploading, setUploading] = useState(false)
  const root = connector + '/file-workspaces'
  const refreshReceipts = () => refresh((value) => value + 1)
  const query = new URLSearchParams({ workspace: intake.workspace, action: 'upload', status: 'succeeded' })
  return <fieldset disabled={disabled}>
    <legend>{translate('project_artifact_intake.file')}</legend>
    <p>{translate('project_artifact_intake.location', intake.workspace, intake.directory)}</p>
    <div className="row-actions">
      <button type="button" onClick={() => setUploading((value) => !value)} aria-expanded={uploading}>
        {translate('workspace_files.upload_title')}
      </button>
      <button type="button" onClick={refreshReceipts}>{translate('project_artifact_intake.refresh')}</button>
    </div>
    {uploading && <ArtifactUpload target={root} intake={intake} close={() => setUploading(false)}
      saved={(id) => { select(id); setReference(id); refreshReceipts() }} />}
    <RecentUploads key={revision} target={root + '/operations?' + query} intake={intake} select={select} />
    <label>{translate('project_artifact_intake.upload_id')}
      <input value={reference} maxLength={36} onChange={(event) => setReference(event.currentTarget.value)} />
    </label>
    <button type="button" disabled={!/^[a-f0-9-]{36}$/iu.test(reference)} onClick={() => { select(reference); refreshReceipts() }}>
      {translate('project_artifact_intake.check')}
    </button>
    {selected && <ApprovedUpload key={selected + ':' + revision} target={connector + '/operations/' + encodeURIComponent(selected)} intake={intake} />}
  </fieldset>
}

function ArtifactUpload({ target, intake, close, saved }: {
  target: string; intake: ProjectArtifactIntake; close: () => void; saved: (id: string) => void;
}) {
  const result = useResourceRead(target, listWorkspaces)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const site = result.data.items.find((item) => item.name === intake.workspace)
  if (!site || !allowsWorkspaceWrite(site, 'upload')) return <p role="alert">{translate('workspace_files.upload_unavailable')}</p>
  return <WorkspaceUpload target={target} site={site} directory={intake.directory} directoryBound close={close} submitted={saved} />
}

function RecentUploads({ target, intake, select }: {
  target: string; intake: ProjectArtifactIntake; select: (id: string) => void;
}) {
  const result = useResourceRead(target, readWorkspaceOperationHistory)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const items = result.data.items.filter((entry) => entry.kind === 'workspace-blob-upload' && entry.receipt_state === 'uploaded' &&
    inIntake(entry.resource, intake))
  return items.length ? <ul>{items.map((entry) => <li key={entry.id}>
    <button type="button" onClick={() => select(entry.id)}><bdi>{entry.resource}</bdi></button>
  </li>)}</ul> : <p>{translate('project_artifact_intake.no_uploads')}</p>
}

function ApprovedUpload({ target, intake }: { target: string; intake: ProjectArtifactIntake }) {
  const expected = useContext(GitRevision)
  const result = useResourceRead(target, readOperation)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { id, plan, receipt, status } = result.data
  if (status !== 'succeeded' || receipt?.state !== 'uploaded' || receipt.sha256 !== plan.sha256 ||
    plan.kind !== 'workspace-blob-upload' || plan.action !== 'upload' || plan.target !== intake.workspace ||
    !plan.resource || !inIntake(plan.resource, intake)) {
    return <p role="status">{translate('project_artifact_intake.approved_required')}</p>
  }
  const proof = projectArtifactUpload.safeParse({ id, workspace: intake.workspace, generation: plan.generation,
    path: plan.resource, sha256: plan.artifact_sha256, size: plan.size })
  if (!proof.success) return <p role="alert">{translate('workspace_files.invalid_result')}</p>
  if (expected && !matchesRevision(expected, proof.data)) return <p role="alert">{translate('site.mismatch')}</p>
  return <>
    <p role="status">{translate('project_artifact_intake.selected', plan.resource)}</p>
    <code>{plan.artifact_sha256}</code>
    <input type="hidden" name="project_artifact_upload" value={JSON.stringify(proof.data)} />
  </>
}
