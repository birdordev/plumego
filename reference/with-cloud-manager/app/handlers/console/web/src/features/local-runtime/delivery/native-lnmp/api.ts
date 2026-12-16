import { z } from 'zod'
import { defineConnectorPreflight } from '../connector-preflight-api'
import { nativeLNMPManifest, readNativeLNMPApproval } from '../native-lnmp'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const action = z.enum(['deploy', 'rollback'])
const target = z.strictObject({
  site: z.string().min(1).max(40),
  version: z.string().min(1).max(128),
  generation: digest,
  plan: nativeLNMPManifest,
  actions: z.array(action).min(1).max(2),
})
const catalog = z.record(digest, target)
export type NativeLNMPCatalog = z.infer<typeof catalog>

export const nativeLNMPAPI = defineConnectorPreflight('native-lnmp', catalog, (plan) =>
  plan.kind === 'site-native-lnmp-release' && Boolean(readNativeLNMPApproval(plan.manifest)?.catalog_generation))
