import { translate } from '../../../shared/i18n/runtime'
import type { FormEvent } from 'react'
import { kinds } from '../../assets/labels'
import { TagComplianceTable } from './TagComplianceTable'
import type { TagPolicy } from './schema'
import { useTagReport } from './useTagReport'

export function TagComplianceReport({ base, policy }: { base: string; policy: TagPolicy }) {
  const { report, loading, error, search, more } = useTagReport(base, policy.revision)

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const query = new URLSearchParams({ limit: '30' })
    for (const [name, value] of new FormData(event.currentTarget)) {
      if (typeof value === 'string' && value.trim()) query.set(name, value.trim())
    }
    search(query)
  }

  return <section aria-label={translate('ui.results_of_the_label_assessment')} aria-busy={loading}>
    <form className="filters" onSubmit={submit}>
      <label>{translate('ui.resource_type')}<select name="kind">
        {policy.rules.map((rule) => <option key={rule.kind} value={rule.kind}>{kinds[rule.kind] ?? rule.kind}</option>)}
      </select></label>
      <label>{translate('ui.compliance_64e9ab16')}<select name="state">
        <option value="">{translate('ui.all')}</option><option value="compliant">{translate('ui.compliance')}</option>
        <option value="noncompliant">{translate('ui.missing_required_tags')}</option><option value="unknown">{translate('ui.insufficient_evidence')}</option>
      </select></label>
      <label>{translate('ui.account')}<input name="account" maxLength={256} /></label>
      <label>{translate('ui.region')}<input name="region" maxLength={256} /></label>
      <button className="primary" type="submit">{translate('ui.query_compliance')}</button>
    </form>
    {loading ? <p role="status">{translate('ui.evaluating_labels')}</p> : null}
    {error ? <p className="notice" role="alert" data-error="true">{error}</p> : null}
    {report ? <TagComplianceTable items={report.items} /> : null}
    {report?.next ? <button type="button" onClick={more} disabled={loading}>{translate('ui.load_next_page')}</button> : null}
  </section>
}
