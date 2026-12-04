import { z } from 'zod'
import type { ClusterNode } from './schema'
import type { NodeCluster } from './view'

const pod = z.object({
  namespace: z.string().min(1).max(63),
  name: z.string().min(1).max(253),
  uid: z.string().min(1).max(128),
  disposition: z.enum(['eligible', 'skipped', 'blocked']),
  reason: z.string().optional(),
  storage_fingerprint: z.string().regex(/^[0-9a-f]{64}$/).optional(),
})

const report = z.object({
  version: z.literal(1),
  tenant: z.string(),
  project: z.string(),
  account: z.string(),
  region: z.string(),
  cluster_id: z.string(),
  snapshot: z.guid(),
  ownership_revision: z.string(),
  preview: z.object({
    cordoned: z.literal(true),
    node: z.object({ uid: z.string(), name: z.string() }),
    fingerprint: z.string().regex(/^[0-9a-f]{64}$/),
    outside_scope: z.literal(0),
    pods: z.array(pod).max(512),
  }),
})

export const maxDrainReportLength = 768 << 10

export function parseDrainReport(value: FormDataEntryValue | null, base: string, cluster: NodeCluster, snapshot: string, node: ClusterNode) {
  if (typeof value !== 'string' || value.length > maxDrainReportLength) return
  let decoded: unknown
  try {
    decoded = JSON.parse(value)
  } catch {
    return
  }
  const result = report.safeParse(decoded)
  if (!result.success) return
  const source = result.data
  const sourceBase = '/v1/tenants/' + encodeURIComponent(source.tenant) + '/projects/' + encodeURIComponent(source.project)
  if (sourceBase !== base || source.account !== cluster.account || source.region !== cluster.region || source.cluster_id !== cluster.id ||
    source.snapshot !== snapshot || source.ownership_revision !== String(cluster.ownership_revision) ||
    source.preview.node.uid !== node.uid || source.preview.node.name !== node.name) return
  const candidates = source.preview.pods.filter((item) => item.disposition !== 'skipped')
  if (candidates.some((item) => item.disposition === 'blocked' && item.reason?.startsWith('persistent_volume_'))) {
    return { storageBlocked: true }
  }
  if (candidates.length === 0 || candidates.some((item) => item.disposition === 'blocked' && item.reason !== 'disruption_budget_exhausted')) return
  return {
    account: cluster.account, region: cluster.region, asset_id: cluster.id, snapshot,
    uid: node.uid, name: node.name, fingerprint: source.preview.fingerprint,
    pods: candidates.map(({ namespace, name, uid, storage_fingerprint }) => ({ namespace, name, uid, storage_fingerprint })),
  }
}
