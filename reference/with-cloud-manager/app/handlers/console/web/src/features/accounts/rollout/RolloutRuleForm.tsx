import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { maxRolloutRules, rolloutRule, rolloutRuleKey, rolloutValueLength, type RolloutRule } from './schema'

export function RolloutRuleForm({ rules, disabled, add }: { rules: RolloutRule[]; disabled: boolean; add: (rule: RolloutRule) => void }) {
  const [region, setRegion] = useState('')
  const [action, setAction] = useState('')
  const validated = rolloutRule.safeParse({ region, action })
  const duplicate = validated.success && rules.some((rule) => rolloutRuleKey(rule) === rolloutRuleKey(validated.data))
  const full = rules.length >= maxRolloutRules
  return <form onSubmit={(event) => {
    event.preventDefault()
    if (disabled || full || duplicate || !validated.success) return
    add(validated.data)
    setRegion('')
    setAction('')
  }}>
    <fieldset className="detail-form-fields" disabled={disabled || full}>
      <div className="filters">
        <label>{translate('ui.region')}<input value={region} onChange={(event) => setRegion(event.target.value)}
          placeholder={translate('ui.for_example_ap_guangzhou')} maxLength={rolloutValueLength} autoComplete="off" required /></label>
        <label>{translate('ui.action_code')}<input value={action} onChange={(event) => setAction(event.target.value)}
          placeholder={translate('ui.for_example_start')} maxLength={rolloutValueLength} autoComplete="off" required /></label>
        <button type="submit" disabled={!validated.success || duplicate}>{translate('ui.add_rules')}</button>
      </div>
    </fieldset>
    {region && action && !validated.success && <p role="status">{translate('ui.use_lowercase_letters_digits_or_hyphens_regions_start_with_a_lett')}</p>}
    {duplicate && <p role="status">{translate('ui.there_are_rules_of_the_same_geography_and_movement')}</p>}
    {full && <p role="status">{(translate('ui.achieved') + ' ')}{maxRolloutRules}{(' ' + translate('ui.maximum_rule'))}</p>}
  </form>
}
