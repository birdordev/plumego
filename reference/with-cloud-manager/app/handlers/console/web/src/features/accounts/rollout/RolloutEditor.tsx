import { translate } from '../../../shared/i18n/runtime'
import { useEffect, useRef, useState } from 'react'
import { ConsoleRequestError } from '../../../shared/api/requests'
import { DetailFields } from '../../../shared/components/DetailFields'
import { setDetailNotice } from '../../../shared/detail/store'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import { replaceRollout } from './api'
import { rolloutRuleKey, type RolloutPolicy, type RolloutRule } from './schema'
import { RolloutRuleForm } from './RolloutRuleForm'
import { RolloutRulesTable } from './RolloutRulesTable'

type Props = {
  initial: RolloutPolicy; target: string; signal: AbortSignal; stamp: number; back: () => void; reload: () => void; siteWorkloads: boolean
}

export function RolloutEditor({ initial, target, signal, stamp, back, reload, siteWorkloads }: Props) {
  const [policy, setPolicy] = useState(initial)
  const [rules, setRules] = useState(initial.rules)
  const [stale, setStale] = useState(false)
  const [confirmFreeze, setConfirmFreeze] = useState(false)
  const cancelFreeze = useRef<HTMLButtonElement>(null)
  const { busy, run } = useDetailAction(stamp)
  const disabled = busy || stale
  const frozen = policy.rules.length === 0 && (policy.revision !== '0' || siteWorkloads)
  const active = new Set(policy.rules.map(rolloutRuleKey))
  const changed = active.size !== rules.length || rules.some((rule) => !active.has(rolloutRuleKey(rule)))

  useEffect(() => {
    if (confirmFreeze) cancelFreeze.current?.focus()
  }, [confirmFreeze])

  function replace(next: RolloutRule[]) {
    void run(async () => {
      try {
        return await replaceRollout(target, policy.revision, next, signal)
      } catch (error) {
        if (error instanceof ConsoleRequestError && error.status === 412) {
          setStale(true)
          throw new Error(translate('ui.the_rollout_policy_has_changed_reload_the_current_version_and_rev'))
        }
        throw error
      }
    }, (updated) => {
      setPolicy(updated)
      setRules(updated.rules)
      setConfirmFreeze(false)
      setDetailNotice(stamp, updated.rules.length === 0 ? translate('ui.the_cloud_distribution_of_the_account_has_been_frozen') : translate('ui.quantification_strategy_saved'))
    })
  }

  function edit(next: RolloutRule[]) {
    setDetailNotice(stamp)
    setRules(next)
  }

  return <>
    <DetailFields fields={[
      [translate('ui.current_policy'), frozen ? translate('ui.freezed') : policy.revision === '0'
        ? translate('ui.follow_account_writing_rules') : translate('ui.quantification_on_a_white_list')],
      [translate('ui.entry_into_force_version'), policy.revision],
      [translate('ui.rule_of_entry_into_force'), policy.rules.length],
    ]} />
    {confirmFreeze ? <section className="catalog-form" aria-labelledby="rollout-freeze-heading" aria-busy={busy}>
      <h4 id="rollout-freeze-heading">{translate('ui.confirming_the_freezing_of_clouds_distributions')}</h4>
      <p>{translate('ui.freezing_clears_this_account_s_allowlist_and_blocks_new_requests')}</p>
      <div className="row-actions">
        <button type="button" className="primary" disabled={disabled} onClick={() => replace([])}>{translate('ui.confirm_freeze')}</button>
        <button ref={cancelFreeze} type="button" disabled={busy} onClick={() => setConfirmFreeze(false)}>{translate('ui.cancel_freezing')}</button>
      </div>
    </section> : <section className="catalog-form" aria-labelledby="rollout-rules-heading" aria-busy={busy}>
      <h4 id="rollout-rules-heading">{changed ? translate('ui.draft_white_list_of_geography_and_actions') : translate('ui.white_list_of_geography_and_movement')}</h4>
      <p>{translate('ui.each_rule_allows_one_exact_region_and_action_after_saving_a_new_v')}</p>
      {rules.length > 0 && <RolloutRulesTable rules={rules} disabled={disabled}
        remove={(rule) => edit(rules.filter((item) => item !== rule))} />}
      <RolloutRuleForm key={policy.revision} rules={rules} disabled={disabled} siteWorkloads={siteWorkloads} add={(rule) => edit([...rules, rule])} />
      <div className="row-actions">
        {rules.length > 0 && <button type="button" className="primary" disabled={disabled || !changed}
          onClick={() => replace(rules)}>{translate('ui.save_release_policy')}</button>}
        {!frozen && <button type="button" disabled={disabled} onClick={() => {
          setDetailNotice(stamp)
          setConfirmFreeze(true)
        }}>{translate('ui.freezing_writing')}</button>}
      </div>
    </section>}
    <div className="row-actions">
      <button type="button" disabled={busy} onClick={back}>{translate('ui.return_cloud_account')}</button>
      <button type="button" disabled={busy} onClick={reload}>{changed ? translate('ui.drop_draft_and_read_again') : translate('ui.reread_policy')}</button>
    </div>
  </>
}
