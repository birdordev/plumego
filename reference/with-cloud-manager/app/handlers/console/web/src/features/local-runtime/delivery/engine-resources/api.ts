import { z } from 'zod'
import { translate } from '@/shared/i18n/runtime'
import { defineConnectorPreflight, type ConnectorPreflight, type PreflightRequest } from '../connector-preflight-api'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const name = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/u)
const names = z.array(name).max(32).optional()
const catalog = z.record(name.max(64), z.strictObject({
  generation: digest, images: names, networks: names, volumes: names,
}))

export type EngineCatalog = z.infer<typeof catalog>
export type EnginePreflight = ConnectorPreflight
export type EngineResourceRequest = PreflightRequest & { action: string; resource: string }

export const resourceAPIs = {
  docker: {
    ...defineConnectorPreflight('docker-resources', catalog, (plan) => plan.kind === 'site-docker-resource'),
    kind: 'site-docker-resource',
    title: translate('docker.resources'),
    engine: translate('ui.local_docker_engine'),
    unavailable: translate('docker.catalog_unavailable'),
  },
  podman: {
    ...defineConnectorPreflight('podman', catalog, (plan) => plan.kind === 'site-podman-resource'),
    kind: 'site-podman-resource',
    title: translate('podman.operations'),
    engine: translate('podman.engine'),
    unavailable: translate('podman.catalog_unavailable'),
  },
} as const
