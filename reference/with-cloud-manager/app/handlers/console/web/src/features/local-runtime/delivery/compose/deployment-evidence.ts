import { z } from 'zod'
import { composeUninstall } from './uninstall'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
export const composeDeploymentEvidence = z.strictObject({
  configuration_sha256: digest,
  services: z.array(z.strictObject({
    service: z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/u),
    container_id: digest,
    image_id: digest,
    state: z.enum(['running', 'created', 'exited', 'dead']),
    health: z.enum(['none', 'healthy', 'unhealthy', 'starting', 'unknown']),
  })).max(3),
  uninstall: composeUninstall.optional(),
}).refine(({ services, uninstall }) => (uninstall ? services.length === 0 : services.length > 0) &&
  new Set(services.map((service) => service.container_id)).size === services.length &&
  services.every((service, i) => i === 0 || services[i - 1].service < service.service))

export type ComposeDeploymentEvidence = z.infer<typeof composeDeploymentEvidence>
