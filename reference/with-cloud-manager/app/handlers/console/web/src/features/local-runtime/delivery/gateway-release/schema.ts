import { z } from 'zod'

const hash = z.string().regex(/^[a-f0-9]{64}$/)
const label = z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/)
const target = z.strictObject({ name: label, version: label, generation: hash })
export const gatewayReleaseTargets = z.record(hash, target).refine((items) => Object.keys(items).length <= 16)

const ruleCount = z.number().int().min(0).max(22)
const access = z.strictObject({
  before: ruleCount,
  after: ruleCount,
  added: ruleCount,
  removed: ruleCount,
  reordered: z.literal(true).optional(),
}).refine(({ before, after, added, removed, reordered }) =>
  removed <= before && added <= after && before - removed === after - added &&
  (!reordered || before - removed >= 2) && Boolean(added || removed || reordered))

const diff = z.strictObject({
  backend: z.literal(true).optional(),
  routing: z.literal(true).optional(),
  access: access.optional(),
}).refine((item) => Boolean(item.backend || item.routing || item.access))

const change = z.strictObject({
  domain: z.string().max(253).regex(/^[a-z0-9-]+(?:\.[a-z0-9-]+)+$/),
  action: z.enum(['add', 'update', 'adopt']),
  diff: diff.optional(),
}).refine(({ action, diff }) => (action !== 'add' || !diff?.access?.before) && (action !== 'adopt' || !diff))
const origin = z.strictObject({
  domain: change.shape.domain,
  project: z.string().regex(/^[a-z0-9](?:[a-z0-9-]{0,50}[a-z0-9])?$/u),
  version: label,
  revision_sha256: hash,
})
const preview = z.strictObject({
  target, changes: z.array(change).min(1).max(24), project_origins: z.array(origin).min(1).max(24).optional(),
}).refine(({ changes, project_origins }) =>
  changes.every((item, index) => Boolean(changes[0].diff) === Boolean(item.diff) &&
    (changes[0].action === 'adopt') === (item.action === 'adopt') &&
    (index === 0 || changes[index - 1].domain < item.domain)) &&
  (!project_origins || changes[0]?.action !== 'adopt' &&
    project_origins.every((item, index) => index === 0 || project_origins[index - 1].domain < item.domain)))

export type GatewayReleasePreview = z.infer<typeof preview>

export function readGatewayReleasePlan(raw?: string) {
  if (!raw || raw.length > 24 * 1024) return undefined
  try {
    const result = preview.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}
