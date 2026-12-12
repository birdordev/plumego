import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { defineConnectorPreflight } from '../connector-preflight-api'
import { pitrTargets, readMySQLPITRPlan, readPostgresPITRPlan } from '../pitr'

const api = defineConnectorPreflight('pitr', pitrTargets, (plan) => {
  if (plan.kind === 'site-postgres-pitr') return Boolean(readPostgresPITRPlan(plan.manifest)?.catalog_generation)
  if (plan.kind === 'site-mysql-pitr') return Boolean(readMySQLPITRPlan(plan.manifest)?.catalog_generation)
  return false
})

export function PITRPanel({ connector, saved }: { connector: string; saved: (operation: LocalOperation) => void }) {
  return <ConnectorPreflightPanel connector={connector} saved={saved} api={api}
    labels={{
      title: translate('delivery.pitr_console'),
      empty: translate('delivery.pitr_console_empty'),
      target: translate('delivery.pitr_console_target'),
      prepare: translate('delivery.pitr_console_prepare'),
      waiting: translate('delivery.pitr_console_waiting'),
      ineligible: translate('delivery.pitr_console_ineligible'),
      unavailable: translate('delivery.pitr_console_unavailable'),
    }}
    option={({ engine, name, database, target }) =>
      translate('delivery.pitr_console_option', engine === 'postgresql' ? 'PostgreSQL' : 'MySQL', name, database, target)} />
}
