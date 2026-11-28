import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { translate } from '../../../shared/i18n/runtime'
import { copyDirectionLabels } from './RolloutCopyFields'
import { rolloutRuleKey, type RolloutRule } from './schema'

export function RolloutRulesTable({ rules, disabled, remove }: { rules: RolloutRule[]; disabled: boolean; remove: (rule: RolloutRule) => void }) {
  const hasCopy = rules.some((rule) => rule.action === 'copy-image')
  const copyColumns = hasCopy ? [translate('ui.rollout_copy_direction'), translate('ui.rollout_peer_account'), translate('ui.rollout_peer_region')] : []
  const columns = [translate('ui.region'), translate('ui.action_code'), ...copyColumns, translate('ui.operation')]
  return <ConsoleTable columns={columns} rows={rules.map((rule) => {
    const direction = rule.copy_direction ? copyDirectionLabels[rule.copy_direction]
      : rule.action === 'copy-image' ? translate('ui.rollout_copy_legacy') : '—'
    const copyCells = hasCopy ? [direction, rule.peer_account ?? '—', rule.peer_region ?? '—'] : []
    const removeLabel = rule.copy_direction ? translate('ui.rollout_remove_copy_rule', rule.region, direction, rule.peer_account, rule.peer_region)
      : translate('ui.remove_0_1', rule.region, rule.action)
    return { key: rolloutRuleKey(rule), cells: [rule.region, rule.action, ...copyCells,
      <button type="button" disabled={disabled} aria-label={removeLabel} onClick={() => remove(rule)}>{translate('ui.remove')}</button>] }
  })} />
}
