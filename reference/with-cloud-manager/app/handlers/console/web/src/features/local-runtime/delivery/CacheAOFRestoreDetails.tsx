import { DetailFields } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from '../format'
import type { CacheAOFRestorePlan } from './cacheAOFRestore'

export function CacheAOFRestoreDetails({ plan }: { plan: CacheAOFRestorePlan }) {
  return <DetailFields fields={[
    [translate('delivery.cache_engine'), plan.engine],
    [translate('delivery.cache_isolation'), plan.network ? <code>{plan.network}</code> : translate('delivery.cache_standalone')],
    [translate('delivery.recovery_point'), <><bdi>{plan.recovery_point}</bdi> <code>{plan.manifest_sha256}</code></>],
    [translate('delivery.recovery_data_time'), <time dateTime={plan.window_start}>{dateText(plan.window_start)}</time>],
    [translate('delivery.ch_restore_window_end'), <time dateTime={plan.window_end}>{dateText(plan.window_end)}</time>],
    [translate('delivery.recovery_failure_time'), dateText(plan.failure_at)],
    [translate('delivery.recovery_objectives'), translate('delivery.recovery_objective_values', plan.max_rpo_ms, plan.max_rto_ms)],
    [translate('delivery.cache_shards'), <ul>{plan.shards.map((shard) => <li key={shard.name}>
      <bdi>{shard.name}</bdi> {plan.network && translate('delivery.cache_slot_count', shard.slots)} <code>{shard.artifact}</code>
    </li>)}</ul>],
  ]} />
}
