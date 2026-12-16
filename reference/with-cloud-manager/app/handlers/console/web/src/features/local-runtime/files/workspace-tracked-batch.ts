import { sessionSnapshot } from '@/features/session/store'
import { translate } from '@/shared/i18n/runtime'
import { submitWorkspaceRecycle, submitWorkspaceTransfer, type LocalOperation, type LocalPlan, type WorkspaceCopyBatch, type WorkspaceRecycleBatch } from '../delivery/api'
import { workspaceSHA256 } from './workspace-crypto'
import { forgetSubmissionReceipt, rememberSubmissionReceipt, type BatchReceiptTicket } from './workspace-submission-receipts'

export type WorkspaceBatchDraft = { action: 'copy' | 'move'; payload: WorkspaceCopyBatch } | { action: 'recycle'; payload: WorkspaceRecycleBatch }
type Binding = Pick<LocalPlan['plan'], 'kind' | 'action' | 'target' | 'generation' | 'source' | 'resource' | 'artifact_sha256' | 'origin' | 'size'>

function planBinding(plan: Binding) {
  return workspaceSHA256(new TextEncoder().encode(JSON.stringify([
    plan.kind, plan.action, plan.target, plan.generation, plan.source, plan.resource, plan.artifact_sha256, plan.origin, plan.size ?? 0,
  ])))
}

async function makeBatchReceipt(draft: WorkspaceBatchDraft): Promise<Omit<BatchReceiptTicket, 'expiresAt'>> {
  const { workspace: target, generation } = draft.payload
  const kind = draft.action === 'recycle' ? 'workspace-recycle' : draft.action === 'copy' ? 'workspace-copy' : 'workspace-move'
  const action = draft.action === 'recycle' ? draft.payload.action : draft.action
  const common = { kind, action, target, generation }
  const items = draft.action === 'recycle'
    ? await Promise.all(draft.payload.items.map(async ({ id, path, sha256, origin, size }) => ({
      id, binding: await planBinding({ ...common, resource: path, artifact_sha256: sha256, origin: action === 'trash' ? id : origin, size }),
    })))
    : await Promise.all(draft.payload.items.map(async ({ id, source, target, sha256, size }) => ({
      id, binding: await planBinding({ ...common, source, resource: target, artifact_sha256: sha256, size }),
    })))
  if (!items.length) throw new Error(translate('workspace_files.invalid_result'))
  return { id: items[0].id, kind, action, items }
}

export async function matchesBatchBinding(operation: LocalOperation, item: BatchReceiptTicket['items'][number], principal: string) {
  return operation.id === item.id && operation.requester === principal && await planBinding(operation.plan) === item.binding
}

export async function submitTrackedWorkspaceBatch(scope: string, draft: WorkspaceBatchDraft, signal: AbortSignal,
  saved: (items: LocalOperation[]) => void,
) {
  const session = sessionSnapshot()
  if (!session) throw new Error(translate('ui.your_session_has_expired_sign_in_again'))
  const ticket = await makeBatchReceipt(draft)
  signal.throwIfAborted()
  if (sessionSnapshot() !== session) throw new DOMException('Session changed', 'AbortError')
  await rememberSubmissionReceipt(scope, ticket, signal)
  signal.throwIfAborted()
  if (sessionSnapshot() !== session) throw new DOMException('Session changed', 'AbortError')
  const result = draft.action === 'recycle'
    ? await submitWorkspaceRecycle(scope, draft.payload, signal)
    : await submitWorkspaceTransfer(scope, draft.action, draft.payload, signal)
  if (result.items.length !== ticket.items.length || !(await Promise.all(result.items.map((operation, index) =>
    matchesBatchBinding(operation, ticket.items[index], session.profile.principal)))).every(Boolean)) {
    throw new Error(translate('workspace_files.invalid_result'))
  }
  signal.throwIfAborted()
  if (sessionSnapshot() !== session) throw new DOMException('Session changed', 'AbortError')
  try {
    await forgetSubmissionReceipt(scope, ticket.id, signal)
  } finally {
    if (!signal.aborted && sessionSnapshot() === session) saved(result.items)
  }
}
