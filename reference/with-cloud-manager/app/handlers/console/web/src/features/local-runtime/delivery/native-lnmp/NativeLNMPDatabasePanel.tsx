import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { defineConnectorPreflight } from '../connector-preflight-api'
import { nativeLNMPDatabaseTargets } from './database-schema'

const api = defineConnectorPreflight('lnmp-database', nativeLNMPDatabaseTargets,
  (plan) => plan.kind === 'site-native-lnmp-database-init')

export function NativeLNMPDatabasePanel({ connector, saved }: { connector: string; saved: (operation: LocalOperation) => void }) {
  return <ConnectorPreflightPanel connector={connector} saved={saved} api={api}
    labels={{
      title: translate('delivery.lnmp_database_init'),
      empty: translate('delivery.lnmp_database_no_targets'),
      target: translate('delivery.pitr_database'),
      prepare: translate('delivery.lnmp_database_preflight'),
      waiting: translate('delivery.lnmp_database_waiting'),
      ineligible: translate('delivery.lnmp_database_ineligible'),
      unavailable: translate('delivery.lnmp_database_unavailable'),
    }}
    option={(target) => `${target.site} · ${target.database} · ${target.target_sha256.slice(0, 12)}`} />
}
