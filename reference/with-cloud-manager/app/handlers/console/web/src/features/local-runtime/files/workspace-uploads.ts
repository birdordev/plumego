import { z } from 'zod'
import { request } from '@/features/session/client'
import { ConsoleRequestError } from '@/shared/api/requests'
import { time } from '@/shared/api/fields'
import { translate } from '@/shared/i18n/runtime'
import { workspaceUploadLimit, workspaceRangeSize, type WorkspaceSource } from './api'
import { decodeBase64, sealWorkspaceBody, workspaceScope, workspaceSHA256, type WorkspaceEnvelope } from './workspace-crypto'
import { workspaceFileSHA256 } from './workspace-file-digest'
import type { UploadCheckpoint } from './workspace-upload-checkpoint'
import { allowsWorkspacePath, allowsWorkspaceWrite } from './workspace-write-actions'

const stateSchema = z.object({
  queued: z.boolean().optional(),
  id: z.uuid(), next_offset: z.number().int().min(0).max(workspaceUploadLimit), submitted: z.boolean(), expires_at: time,
})
const readStateSchema = stateSchema.extend({ expires_at: time.optional() }).refine((state) =>
  state.submitted || state.expires_at !== undefined)
const operation = z.object({ id: z.uuid() })
const encode = (value: string) => new TextEncoder().encode(value)
type Chunk = { offset: number; sealed: WorkspaceEnvelope }
type UploadManifest = UploadCheckpoint['manifest']
export type UploadDraft = { target: string; file: File; recipient: Uint8Array<ArrayBuffer>; scope: string[];
  manifest: UploadManifest; part?: Chunk }

export async function prepareWorkspaceUpload(target: string, site: WorkspaceSource, directory: string, file: File,
  signal: AbortSignal, previous?: UploadManifest, onHash?: (bytes: number) => void,
) {
  const scope = workspaceScope(target)
  if (!globalThis.crypto?.subtle || !scope || !allowsWorkspaceWrite(site, 'upload') || !site.write_public_key) {
    throw new Error(translate('workspace_files.upload_unavailable'))
  }
  const path = directory === '.' ? file.name : directory + '/' + file.name
  if (!file.name || file.name.startsWith('.') || /[/\\\r\n\u0000]/u.test(file.name) ||
    encode(file.name).length > 128 || encode(path).length > 512 || file.size > workspaceUploadLimit) {
    throw new Error(translate('workspace_files.upload_invalid', workspaceUploadLimit / (1024 * 1024)))
  }
  if (previous && (previous.workspace !== site.name || previous.generation !== site.generation ||
    previous.path !== path || previous.size !== file.size)) {
    throw new Error(translate('workspace_files.upload_resume_mismatch'))
  }
  if (!allowsWorkspacePath(site, 'upload', path)) throw new Error(translate('workspace_files.path_denied'))
  const recipient = decodeBase64(site.write_public_key)
  const [sha256, keyHash] = await Promise.all([
    workspaceFileSHA256(file, signal, onHash), workspaceSHA256(recipient),
  ])
  signal.throwIfAborted()
  if (previous && (previous.sha256 !== sha256 || previous.key_sha256 !== keyHash)) {
    throw new Error(translate('workspace_files.upload_resume_mismatch'))
  }
  const manifest: UploadManifest = { id: previous?.id ?? crypto.randomUUID(), workspace: site.name, generation: site.generation, path,
    sha256, key_sha256: keyHash, size: file.size }
  return { target, file, recipient, scope, manifest } satisfies UploadDraft
}

export async function registerUploadQueue(target: string, items: UploadManifest[], signal: AbortSignal) {
  const result = await request(target + '/upload-queue', { method: 'POST', body: JSON.stringify({ items }), signal },
    z.strictObject({ count: z.number().int().positive() }))
  if (result.count !== items.length) throw new Error(translate('workspace_files.invalid_result'))
}

export async function sendWorkspaceUpload(draft: UploadDraft, progress: (offset: number, expiresAt: number) => Promise<void>, signal: AbortSignal) {
  const { manifest, target } = draft
  const route = target + '/uploads'
  const checkpoint = checkedState(manifest, await request(route, { method: 'POST', body: JSON.stringify(manifest), signal }, stateSchema))
  signal.throwIfAborted()
  if (checkpoint.queued || checkpoint.submitted) throw new Error(translate('workspace_files.upload_draft_changed'))
  const expiresAt = Date.parse(checkpoint.expires_at)
  let offset = checkpoint.next_offset
  await progress(offset, expiresAt)
  while (offset < manifest.size) {
    signal.throwIfAborted()
    const end = Math.min(offset + workspaceRangeSize, manifest.size)
    if (draft.part?.offset !== offset) {
      const raw = new Uint8Array(await draft.file.slice(offset, end).arrayBuffer())
      signal.throwIfAborted()
      const info = encode(['plumego.workspace.upload.v1', ...draft.scope, manifest.id, manifest.workspace,
        manifest.generation, manifest.path, manifest.sha256, manifest.key_sha256, String(manifest.size), String(offset)].join('\x00'))
      draft.part = { offset, sealed: await sealWorkspaceBody(draft.recipient, info, raw) }
    }
    signal.throwIfAborted()
    await sendPart(draft, draft.part, end, checkpoint.expires_at, signal)
    signal.throwIfAborted()
    offset = end
    draft.part = undefined
    await progress(end, expiresAt)
  }
}

async function sendPart({ manifest, target }: UploadDraft, part: Chunk, end: number, expires: string, signal: AbortSignal) {
  let state
  try {
    state = await request(target + '/uploads/' + manifest.id, { method: 'PUT', body: JSON.stringify(part), signal }, stateSchema)
  } catch (error) {
    signal.throwIfAborted()
    if (error instanceof ConsoleRequestError && error.status < 500) throw error
    // 回执丢失时只读核对，不重新加密或重发。保留服务端时间戳的全部精度。
    try {
      state = await getWorkspaceUpload(target, manifest, signal)
    } catch (failure) {
      signal.throwIfAborted()
      throw new AggregateError([error, failure], failure instanceof Error ? failure.message : translate('workspace_files.invalid_result'))
    }
    if (state.next_offset === part.offset) throw error
  }
  if (state.id !== manifest.id || state.next_offset !== end || state.queued || state.submitted || state.expires_at !== expires) {
    throw new Error(translate('workspace_files.upload_draft_changed'))
  }
}

function checkedState<T extends { id: string; next_offset: number; submitted: boolean }>(manifest: UploadManifest, state: T): T {
  if (state.id !== manifest.id || state.next_offset > manifest.size ||
      (state.next_offset !== manifest.size && (state.submitted || state.next_offset % workspaceRangeSize !== 0))) {
    throw new Error(translate('workspace_files.invalid_result'))
  }
  return state
}

export async function getWorkspaceUpload(target: string, manifest: UploadManifest, signal: AbortSignal) {
  return checkedState(manifest, await request(target + '/uploads/' + manifest.id, { signal }, readStateSchema))
}

export async function submitWorkspaceUpload(target: string, id: string, signal: AbortSignal) {
  const result = await request(target + '/uploads/' + id + '/submit', { method: 'POST', signal }, operation)
  if (result.id !== id) throw new Error(translate('workspace_files.invalid_result'))
  return id
}

export async function discardWorkspaceUpload(target: string, id: string, signal: AbortSignal,
  observed: Awaited<ReturnType<typeof getWorkspaceUpload>> | undefined,
) {
  if (observed && (observed.id !== id || observed.submitted || !observed.expires_at)) {
    throw new Error(translate('workspace_files.upload_draft_changed'))
  }
  // 保留服务端时间戳的完整精度，避免转换到毫秒后误判为其他上传会话。
  const checkpoint = observed ? observed.next_offset + '@' + observed.expires_at : 'missing'
  const url = target + '/uploads/' + id + '?' + new URLSearchParams({ checkpoint })
  const result = await request(url, { method: 'DELETE', signal }, operation)
  if (result.id !== id) throw new Error(translate('workspace_files.invalid_result'))
}
