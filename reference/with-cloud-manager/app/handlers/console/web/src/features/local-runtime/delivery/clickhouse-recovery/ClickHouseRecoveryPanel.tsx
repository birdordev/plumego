import { z } from 'zod'
import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import { readClickHouseRestorePlan } from '../clickHouseRestore'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { defineConnectorPreflight } from '../connector-preflight-api'
import { readKeeperPlan } from '../keeper'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const object = z.string().regex(/^[a-z][a-z0-9_]{0,62}(\.[a-z][a-z0-9_]{0,62})?$/u)
const targets = z.record(digest, z.strictObject({
  mode: z.enum(['backup', 'keeper']),
  name: z.string().regex(/^[0-9a-zA-Z][0-9a-zA-Z._-]{0,127}$/u),
  source: object,
  destination: object,
  generation: digest,
}).refine(({ mode, source, destination }) => mode === 'backup' || source === destination))

const api = defineConnectorPreflight('clickhouse', targets, (plan) => {
  if (plan.kind === 'site-clickhouse-restore') return Boolean(readClickHouseRestorePlan(plan.manifest)?.catalog_generation)
  if (plan.kind === 'site-clickhouse-keeper') return Boolean(readKeeperPlan(plan.manifest)?.catalog_generation)
  return false
})

export function ClickHouseRecoveryPanel({ connector, saved }: { connector: string; saved: (operation: LocalOperation) => void }) {
  return <ConnectorPreflightPanel connector={connector} saved={saved} api={api}
    labels={{
      title: translate('delivery.clickhouse_console'),
      empty: translate('delivery.clickhouse_console_empty'),
      target: translate('delivery.pitr_console_target'),
      prepare: translate('delivery.pitr_console_prepare'),
      waiting: translate('delivery.clickhouse_console_waiting'),
      ineligible: translate('delivery.pitr_console_ineligible'),
      unavailable: translate('delivery.clickhouse_console_unavailable'),
    }}
    option={({ mode, name, source, destination }) => mode === 'keeper'
      ? translate('delivery.clickhouse_console_keeper_option', name, source)
      : translate('delivery.clickhouse_console_backup_option', name, source, destination)} />
}
