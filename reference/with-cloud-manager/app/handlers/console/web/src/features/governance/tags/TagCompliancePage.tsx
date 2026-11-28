import { translate } from '../../../shared/i18n/runtime'
import { formatList } from '../../../shared/display/list'
import { kinds } from '../../assets/labels'
import { TagComplianceReport } from './TagComplianceReport'
import { TagPolicyEditor } from './TagPolicyEditor'
import { useTagPolicy } from './useTagPolicy'

export default function TagCompliancePage({ base, admin }: { base: string; admin: boolean }) {
  const { result, save, reload } = useTagPolicy(base)
  const policy = result.state === 'ready' ? result.policy : undefined
  const canEdit = admin && (result.state === 'ready' || result.state === 'missing')

  return <section aria-labelledby="title" aria-busy={result.state === 'loading'}>
    <div className="row-actions">
      <button type="button" disabled={result.state === 'loading'} onClick={reload}>{translate('ui.reread_rules')}</button>
    </div>
    {result.state === 'loading' ? <p role="status">{translate('ui.reading_tag_rules')}</p> : null}
    {result.state === 'missing' ? <p>{translate('ui.there_are_no_tag_rules_for_the_current_item')}</p> : null}
    {result.state === 'error' ? <p role="alert" className="notice" data-error="true">{result.message}</p> : null}
    {canEdit ? <TagPolicyEditor key={policy?.revision ?? 0} policy={policy} save={save} /> : null}
    {policy ? <>
      <p className="hint">{(translate('ui.rule_version') + ' ')}{policy.revision}{(translate('ui.the_evidence_is_valid_53461b46') + ' ')}{policy.max_age_seconds}{(' ' + translate('ui.sec_label_alert'))}{policy.alert_on_noncompliance && policy.rules.length ? translate('ui.enabled_dfb80223') : translate('ui.closed_6744b4c6')}。</p>
      {policy.rules.length ? <ul>
        {policy.rules.map((rule) => <li key={rule.kind}>{kinds[rule.kind] ?? rule.kind} · {formatList(rule.required_keys)}</li>)}
      </ul> : <p>{translate('ui.label_assessment_is_disabled')}</p>}
      {policy.rules.length ? <TagComplianceReport key={policy.revision} base={base} policy={policy} /> : null}
    </> : null}
  </section>
}
