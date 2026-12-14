import { z } from 'zod'

export const workspaceWriteActions = ['edit', 'upload', 'copy', 'move', 'archive', 'extract', 'trash', 'restore'] as const
export const workspaceWriteActionList = z.array(z.enum(workspaceWriteActions)).max(workspaceWriteActions.length)
  .refine((actions) => new Set(actions).size === actions.length)

type Action = typeof workspaceWriteActions[number]
type Capabilities = {
  write_actions?: readonly Action[]
  write_public_key?: string
  upload?: boolean
  copy?: boolean
  move?: boolean
  archive?: boolean
  recycle?: boolean
}

export function allowsWorkspaceWrite(site: Capabilities, action: Action): boolean {
  if (site.write_actions) return site.write_actions.includes(action)
  switch (action) {
    case 'edit': return Boolean(site.write_public_key)
    case 'upload': return Boolean(site.upload)
    case 'copy': return Boolean(site.copy)
    case 'move': return Boolean(site.move)
    case 'archive':
    case 'extract': return Boolean(site.archive)
    case 'trash':
    case 'restore': return Boolean(site.recycle)
  }
}
