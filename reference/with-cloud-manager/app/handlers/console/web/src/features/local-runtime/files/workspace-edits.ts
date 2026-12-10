import { z } from 'zod'
import { request } from '@/features/session/client'
import { translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { decodeBase64, sealWorkspaceBody, workspaceScope, workspaceSHA256 } from './workspace-crypto'

const operation = z.object({ id: z.uuid() })
export const workspaceEditMaxBytes = 128 * 1024

export async function prepareWorkspaceEdit(target: string, site: WorkspaceSource, path: string, baseline: string, text: string) {
  const scope = workspaceScope(target)
  if (!globalThis.crypto?.subtle || !scope || !site.write_public_key) {
    throw new Error(translate('workspace_files.edit_unavailable'))
  }
  const encoder = new TextEncoder()
  const body = encoder.encode(text)
  if (body.byteLength > workspaceEditMaxBytes || text.includes('\x00')) throw new Error(translate('workspace_files.edit_invalid'))
  const replacement = await workspaceSHA256(body)
  if (replacement === baseline) throw new Error(translate('workspace_files.edit_unchanged'))

  const id = crypto.randomUUID()
  const recipient = decodeBase64(site.write_public_key)
  const keyHash = await workspaceSHA256(recipient)
  const info = encoder.encode(['plumego.workspace.edit.v1', ...scope, id, site.name, site.generation, path, baseline, replacement, keyHash].join('\x00'))
  const sealed = await sealWorkspaceBody(recipient, info, body)
  return { id, workspace: site.name, generation: site.generation, path, baseline_sha256: baseline,
    replacement_sha256: replacement, key_sha256: keyHash, sealed }
}

export async function submitWorkspaceEdit(target: string, input: Awaited<ReturnType<typeof prepareWorkspaceEdit>>) {
  const result = await request(target + '/edits', { method: 'POST', body: JSON.stringify(input) }, operation)
  if (result.id !== input.id) throw new Error(translate('workspace_files.invalid_result'))
  return result.id
}
