import { DetailFields } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import type { readKeeperPlan } from './keeper'

export function KeeperPlanDetails({ plan }: { plan: NonNullable<ReturnType<typeof readKeeperPlan>> }) {
  return <section>
    {plan.restart_read_only_replicas && <p>{translate('delivery.keeper_restart_read_only_replicas')}</p>}
    <DetailFields fields={[
      [translate('delivery.pitr_database'), plan.database],
      [translate('delivery.keeper_table'), plan.table],
      [translate('delivery.recovery_data_time'), <time dateTime={plan.recovery_point_at}>{plan.recovery_point_at}</time>],
      [translate('delivery.recovery_failure_time'), <time dateTime={plan.failure_at}>{plan.failure_at}</time>],
      [translate('delivery.recovery_objectives'), translate('delivery.recovery_objective_values', plan.max_rpo_ms, plan.max_rto_ms)],
    ]} />
    {plan.shards.map((shard) => <section key={shard.keeper + ':' + shard.path}>
      <h4><bdi>{shard.keeper} {shard.path}</bdi></h4>
      <DetailFields fields={[
        [translate('delivery.keeper_endpoints'), <ul>{shard.endpoints.map((endpoint) => <li key={endpoint}><code>{endpoint}</code></li>)}</ul>],
        [translate('delivery.keeper_row_count'), shard.rows],
        [translate('delivery.keeper_checksum'), <code>{shard.checksum}</code>],
        [translate('delivery.keeper_replicas'), <ul>{shard.replicas.map(({ replica, container_id }) =>
          <li key={replica}><bdi>{replica}</bdi> <code>{container_id}</code></li>)}</ul>],
      ]} />
    </section>)}
  </section>
}
