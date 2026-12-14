import { z } from 'zod'

const object = z.strictObject({
  name: z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/u),
  id: z.string().regex(/^[a-f0-9]{64}$/u),
})

const list = (limit: number) => z.array(object).min(1).max(limit).refine((items) =>
  new Set(items.map(({ id }) => id)).size === items.length &&
  items.every(({ name }, index) => index === 0 || items[index - 1].name < name),
)

export const composeUninstall = z.strictObject({
  containers: list(3).optional(),
  networks: list(4).optional(),
  retained_volumes: list(16).optional(),
  external_networks: list(4).optional(),
}).refine((plan) => Boolean(plan.containers || plan.networks) && !(plan.networks ?? []).some((network) =>
  plan.external_networks?.some((other) => other.id === network.id || other.name === network.name)))

export type ComposeUninstall = z.infer<typeof composeUninstall>

export function sameComposeUninstall(expected: ComposeUninstall, observed: ComposeUninstall) {
  return (['containers', 'networks', 'retained_volumes', 'external_networks'] as const).every((key) => {
    const first = expected[key] ?? []
    const second = observed[key] ?? []
    return first.length === second.length && first.every(({ name, id }, index) =>
      name === second[index].name && id === second[index].id)
  })
}
