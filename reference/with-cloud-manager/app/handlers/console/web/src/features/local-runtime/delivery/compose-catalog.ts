import { z } from 'zod'
import { composeConfigDiff } from './compose/config-diff'
import { composeDraft, validDraftTemplate } from './compose/configuration-draft'
import { composeUninstall } from './compose/uninstall'
import { validRegistryAuthority } from './registry-authority'

const hash = z.string().regex(/^[a-f0-9]{64}$/u)
const label = z.string().min(1).max(128)
const version = label.max(64)
const runtime = z.enum(['docker', 'podman'])
export type ManagedContainerRuntime = z.infer<typeof runtime>
export type ComposeProjectScope = { project: string; runtime: ManagedContainerRuntime; engine_sha256: string }
const action = z.enum(['install', 'start', 'stop', 'recreate', 'rollback', 'uninstall'])
const template = z.enum(['web', 'static-site', 'web-postgres', 'lnmp'])
const image = z.string().regex(/^[a-z0-9][a-z0-9._:/-]{0,220}@sha256:[a-f0-9]{64}$/u)

const targetFields = {
  project: label, version, template, runtime, bundle_sha256: hash, generation: hash,
  engine_sha256: hash.optional(),
  key_version: z.literal(2).optional(),
  loopback_port: z.number().int().min(1024).max(65535),
}
const target = z.strictObject({
  ...targetFields, action,
  editable: z.literal(true).optional(),
}).refine((item) => (!item.key_version || !!item.engine_sha256) &&
  (!item.editable || (item.action === 'recreate' && !/^cfg-[a-f0-9]{60}$/u.test(item.version))))

const volumeLabel = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/u)
const volumeTarget = z.strictObject({
  ...targetFields, action: z.literal('remove-volume'), volume: volumeLabel,
}).refine((item) => (!item.key_version || !!item.engine_sha256) && !/^cfg-[a-f0-9]{60}$/u.test(item.version))
const volumeManifest = z.strictObject({ target: volumeTarget, name: volumeLabel, engine_sha256: hash })
  .refine(({ target, engine_sha256 }) => !target.engine_sha256 || target.engine_sha256 === engine_sha256)

export const composeCatalogTargets = z.record(hash, z.union([target, volumeTarget]))

export function readComposeVolumeCatalogManifest(raw: string | undefined) {
  if (!raw || raw.length > 2048) return undefined
  try {
    const result = volumeManifest.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}

const manifest = z.strictObject({
  readiness_version: z.string().regex(/^[a-z0-9][a-z0-9._-]{0,63}$/u).optional(),
  target,
  resolved: z.strictObject({
    runtime: z.literal('podman').optional(), project: label, version, action,
    services: z.array(label).min(1).max(3),
    engine_sha256: hash, config_sha256: hash, plan_sha256: hash,
  }),
  instances_sha256: hash,
  current_config_sha256: hash.optional(),
  dependencies_sha256: hash,
  images: z.array(z.strictObject({ service: label, reference: image })).min(1).max(3),
  pull_images: z.array(label).min(1).max(3).optional(),
  config_diff: composeConfigDiff.optional(),
  configuration_edit: z.strictObject({ anchor: target, draft: composeDraft }).optional(),
  external_volumes: z.array(label).max(4).optional(),
  uninstall: composeUninstall.optional(),
}).refine(({ readiness_version, target, resolved, images, current_config_sha256, pull_images, config_diff, configuration_edit, uninstall, external_volumes }) =>
  (!readiness_version || (config_diff && ['web', 'web-postgres'].includes(target.template) &&
    resolved.services.includes('web') && (readiness_version === target.version || /^cfg-[a-f0-9]{60}$/u.test(target.version)))) &&
  target.project === resolved.project && target.version === resolved.version && target.action === resolved.action &&
  (!target.engine_sha256 || target.engine_sha256 === resolved.engine_sha256) &&
  target.runtime === (resolved.runtime ?? 'docker') && resolved.services.length === images.length &&
  new Set(resolved.services).size === resolved.services.length &&
  resolved.services.every((service, index) => images[index]?.service === service) &&
  (!pull_images || (target.action !== 'start' && target.action !== 'stop' &&
    pull_images.length === new Set(pull_images).size &&
    pull_images.every((service, index) => (index === 0 || pull_images[index - 1] < service) &&
      images.some((item) => item.service === service && validRegistryAuthority(item.reference.split('/', 1)[0]))))) &&
  (!config_diff || ((config_diff.baseline === 'initial') === (target.action === 'install') &&
    (target.action !== 'start' && target.action !== 'stop' || config_diff.changes.length === 0))) &&
  (!configuration_edit || (configuration_edit.anchor.editable && target.action === 'recreate' &&
    !target.editable && /^cfg-[a-f0-9]{60}$/u.test(target.version) && config_diff?.baseline === 'verified' &&
    configuration_edit.anchor.project === target.project && configuration_edit.anchor.template === target.template &&
    configuration_edit.anchor.engine_sha256 === target.engine_sha256 &&
    configuration_edit.anchor.key_version === target.key_version &&
    configuration_edit.anchor.runtime === target.runtime && configuration_edit.anchor.loopback_port === target.loopback_port &&
    validDraftTemplate(configuration_edit.draft, target.template))) &&
  ((target.action === 'uninstall') === Boolean(uninstall)) &&
  (!uninstall || (!config_diff && !configuration_edit && !pull_images && !external_volumes?.length &&
    current_config_sha256 === resolved.config_sha256 && uninstall.containers?.every((container) =>
      resolved.services.includes(container.name)) !== false)) &&
  (target.action === 'install' ? !current_config_sha256 : Boolean(current_config_sha256)))

export function readComposeCatalogManifest(raw: string | undefined) {
  if (!raw || raw.length > 8192) return undefined
  try {
    const result = manifest.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}
