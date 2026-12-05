import { formatNumber } from '@/shared/display/number'
import { translate } from '@/shared/i18n/runtime'
import { useState } from 'react'
import { maxRolloutRules, rolloutRule, rolloutRulesConflict, rolloutValueLength, type RolloutRule } from './schema'
import { RolloutCopyFields, type CopyFields } from './RolloutCopyFields'

const emptyCopy: CopyFields = { direction: '', account: '', region: '' }

export function RolloutRuleForm({ rules, disabled, add, siteWorkloads }: {
  rules: RolloutRule[]; disabled: boolean; add: (rule: RolloutRule) => void; siteWorkloads: boolean
}) {
  const [region, setRegion] = useState('')
  const [action, setAction] = useState('')
  const [copy, setCopy] = useState(emptyCopy)
  const isCopy = action === 'copy-image'
  const paired = isCopy && copy.direction !== ''
  const validated = rolloutRule.safeParse({ region, action,
    ...(paired ? { copy_direction: copy.direction, peer_account: copy.account, peer_region: copy.region } : {}),
  })
  const duplicate = validated.success && rules.some((rule) => rolloutRulesConflict(rule, validated.data))
  const full = rules.length >= maxRolloutRules
  return <form onSubmit={(event) => {
    event.preventDefault()
    if (disabled || full || duplicate || !validated.success) return
    add(validated.data)
    setRegion('')
    setAction('')
    setCopy(emptyCopy)
  }}>
    <fieldset className="detail-form-fields" disabled={disabled || full}>
      <div className="filters">
        <label>{translate('ui.region')}<input value={region} onChange={(event) => setRegion(event.target.value)}
          placeholder={translate('ui.for_example_ap_guangzhou')} maxLength={rolloutValueLength} autoComplete="off" required /></label>
        <label>{translate('ui.action_code')}{siteWorkloads
          ? <select value={action} onChange={(event) => setAction(event.target.value)} required>
              <option value="" />
              <option value="scale-workload">{translate('ui.adjust_working_load_copy')}</option>
              <option value="restart-workload">{translate('kubernetes.restart.title')}</option>
              <option value="set-cronjob-suspension">{translate('kubernetes.cronjobs.suspension')}</option>
              <option value="set-node-scheduling">{translate('kubernetes.nodes.scheduling_operation')}</option>
              <option value="drain-node">{translate('kubernetes.drain.action')}</option>
            </select>
          : <input value={action} onChange={(event) => setAction(event.target.value)}
            placeholder={translate('ui.for_example_start')} maxLength={rolloutValueLength} autoComplete="off" required />}</label>
        {isCopy && <RolloutCopyFields value={copy} onChange={setCopy} />}
        <button type="submit" disabled={!validated.success || duplicate}>{translate('ui.add_rules')}</button>
      </div>
    </fieldset>
    {region && action && !validated.success && <p role="status">{paired
      ? translate('ui.rollout_copy_fields_invalid')
      : translate('ui.use_lowercase_letters_digits_or_hyphens_regions_start_with_a_lett')}</p>}
    {duplicate && <p role="status">{isCopy ? translate('ui.rollout_copy_rule_conflict')
      : translate('ui.there_are_rules_of_the_same_geography_and_movement')}</p>}
    {full && <p role="status">{translate('ui.rollout_rule_limit_reached', formatNumber(maxRolloutRules))}</p>}
  </form>
}
