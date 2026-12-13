import { z } from 'zod'
import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import { readCacheAOFRestorePlan } from '../cacheAOFRestore'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { defineConnectorPreflight } from '../connector-preflight-api'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const name = z.string().regex(/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/u)
const targets = z.record(digest, z.strictObject({
  name: name.max(32),
  engine: z.enum(['redis', 'valkey']),
  recovery_point: name,
  shards: z.union([z.literal(1), z.number().int().min(3).max(32)]),
  generation: digest,
}))

const api = defineConnectorPreflight('cache-aof', targets, (plan) =>
  plan.kind === 'site-cache-aof-restore' && Boolean(readCacheAOFRestorePlan(plan.manifest)?.catalog_generation))

const engineLabels = { redis: 'Redis', valkey: 'Valkey' } as const

export function CacheAOFRecoveryPanel({ connector, saved }: { connector: string; saved: (operation: LocalOperation) => void }) {
  return <ConnectorPreflightPanel connector={connector} saved={saved} api={api}
    labels={{
      title: translate('delivery.cache_aof_restore'),
      empty: translate('delivery.cache_aof_console_empty'),
      target: translate('delivery.pitr_console_target'),
      prepare: translate('delivery.pitr_console_prepare'),
      waiting: translate('delivery.cache_aof_console_waiting'),
      ineligible: translate('delivery.cache_aof_console_ineligible'),
      unavailable: translate('delivery.cache_aof_console_unavailable'),
    }}
    option={(target) => translate('delivery.cache_aof_console_option',
      engineLabels[target.engine], target.name, target.recovery_point, target.shards)} />
}
