import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../api'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { defineConnectorPreflight } from '../connector-preflight-api'
import { pvcRecoveryTargets, readPVCRecoveryPlan } from '../pvcRecovery'

const api = defineConnectorPreflight('pvc-recovery', pvcRecoveryTargets, (plan) => {
  const recovery = readPVCRecoveryPlan(plan.manifest)
  return plan.kind === 'site-pvc-recovery' && recovery?.archive_verified === true && Boolean(recovery.catalog_generation)
})

export function PVCRecoveryPanel({ connector, saved }: { connector: string; saved: (operation: LocalOperation) => void }) {
  return <ConnectorPreflightPanel connector={connector} saved={saved} api={api}
    labels={{
      title: translate('delivery.pvc_recovery'),
      empty: translate('delivery.pvc_recovery_no_targets'),
      target: translate('delivery.pvc_recovery_choose_target'),
      prepare: translate('delivery.pvc_recovery_preflight'),
      waiting: translate('delivery.pvc_recovery_waiting'),
      ineligible: translate('delivery.pvc_recovery_ineligible'),
      unavailable: translate('delivery.pvc_recovery_unavailable'),
    }}
    option={({ name, target, new_directory, backup_id }) =>
      translate('delivery.pvc_recovery_option', name, target.namespace, target.claim, new_directory, backup_id)} />
}
