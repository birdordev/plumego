import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { DetailFields } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import type { readClickHouseRestorePlan } from './clickHouseRestore'

export function ClickHouseRestoreDetails({ plan }: { plan: NonNullable<ReturnType<typeof readClickHouseRestorePlan>> }) {
  return <section>
    <DetailFields fields={[
      [translate('delivery.recovery_point'), plan.recovery_point],
      [translate('delivery.ch_restore_source'), plan.source],
      [translate('delivery.ch_restore_destination'), plan.destination],
      [translate('delivery.recovery_data_time'), <time dateTime={plan.window_start}>{plan.window_start}</time>],
      [translate('delivery.ch_restore_window_end'), <time dateTime={plan.window_end}>{plan.window_end}</time>],
      [translate('delivery.recovery_failure_time'), <time dateTime={plan.failure_at}>{plan.failure_at}</time>],
      [translate('delivery.recovery_objectives'), translate('delivery.recovery_objective_values', plan.max_rpo_ms, plan.max_rto_ms)],
    ]} />
    <ConsoleTable columns={[translate('delivery.ch_restore_shard'), translate('delivery.ch_restore_mode'),
      translate('delivery.ch_restore_container_prefix'), translate('delivery.ch_restore_artifact_prefix')]}
      rows={plan.shards.map((shard, i) => ({
        key: String(i + 1),
        cells: [i + 1, shard.mode === 'full' ? translate('delivery.ch_restore_full') : translate('delivery.ch_restore_incremental'),
          <code>{shard.target}</code>, <code>{shard.artifact}</code>],
      }))} />
  </section>
}
