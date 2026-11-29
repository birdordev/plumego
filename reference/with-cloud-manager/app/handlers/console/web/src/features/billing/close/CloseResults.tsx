import { useState } from 'react'
import { downloadBlob } from '../../../shared/api/download'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { DetailFields } from '../../../shared/components/DetailFields'
import { formatList } from '../../../shared/display/list'
import { timestamp } from '../../../shared/display/time'
import { translate } from '../../../shared/i18n/runtime'
import type { CloseEvidence } from './schema'

const labels = new Map([
  ['account_not_approved', translate('ui.billing_close_account_not_approved')],
  ['account_not_eligible', translate('ui.billing_close_account_not_eligible')],
  ['provider_mismatch', translate('ui.billing_close_provider_mismatch')],
  ['current_report_missing', translate('ui.billing_close_current_report_missing')],
  ['current_revision_mismatch', translate('ui.billing_close_revision_mismatch')],
  ['report_superseded', translate('ui.billing_close_revision_mismatch')],
  ['report_digest_mismatch', translate('ui.billing_close_digest_mismatch')],
  ['archive_unverified', translate('ui.billing_close_archive_unverified')],
  ['currency_unapproved', translate('ui.billing_close_currency_unapproved')],
  ['currency_missing', translate('ui.billing_close_currency_missing')],
  ['billed_cost_mismatch', translate('ui.billing_close_billed_mismatch')],
  ['effective_cost_unavailable', translate('ui.billing_close_effective_unavailable')],
  ['effective_cost_mismatch', translate('ui.billing_close_effective_mismatch')],
])

function issueText(issues: readonly string[]) {
  return formatList(issues.map((issue) => labels.get(issue) ?? translate('ui.billing_close_unknown_issue', issue)))
}

export function CloseResults({ evidence }: { evidence: CloseEvidence }) {
  const [account, setAccount] = useState<string>()
  const selected = evidence.accounts.find((item) => item.account === account)
  function download() {
    downloadBlob(new Blob([JSON.stringify(evidence, null, 2) + '\n'], { type: 'application/json' }), 'project-billing-close.json')
  }

  return <>
    <p className="notice" role="status" data-error={!evidence.passed}>
      {evidence.passed ? translate('ui.billing_close_passed') : translate('ui.billing_close_differences')}
    </p>
    <DetailFields fields={[
      [translate('ui.term'), evidence.period],
      [translate('ui.source_of_bill'), evidence.source === 'native' ? translate('ui.vendor_s_bills') : translate('ui.focus_billing_source')],
      [translate('ui.statistics_time'), timestamp(evidence.as_of)],
      [translate('ui.billing_close_eligible_accounts'), evidence.eligible_accounts],
      [translate('ui.billing_close_manifest_digest'), <code>{evidence.manifest_sha256}</code>],
    ]} />
    <div className="row-actions"><button type="button" onClick={download}>{translate('ui.billing_close_download')}</button></div>
    <ConsoleTable columns={[translate('ui.cloud_account'), translate('ui.source_version'), translate('ui.result'), translate('ui.details')]}
      rows={evidence.accounts.map((item) => ({ key: item.account, cells: [
        item.account, item.current_report?.revision, item.issue ? issueText([item.issue])
          : item.report?.passed ? translate('ui.succeeded') : issueText(item.report?.issues ?? []) || translate('ui.failed'),
        <button type="button" aria-label={translate('ui.billing_close_account_details', item.account)}
          aria-expanded={selected === item} aria-controls="billing-close-account"
          onClick={() => setAccount(selected === item ? undefined : item.account)}>{translate('ui.details')}</button>,
      ] }))} />
    <div id="billing-close-account">{selected && <CloseAccountResult result={selected} />}</div>
  </>
}

function CloseAccountResult({ result }: { result: CloseEvidence['accounts'][number] }) {
  const report = result.report
  const approved = new Map(report?.approved.totals.map((row) => [row.currency, row]))
  const verifiedPull = report?.verified_pull_evidence
  return <section aria-labelledby="billing-close-account-title">
    <h2 id="billing-close-account-title">{translate('ui.billing_close_account_details', result.account)}</h2>
    <DetailFields fields={[
      [translate('ui.source_version'), result.current_report?.revision],
      [translate('ui.billing_close_report_digest'), result.current_report && <code>{result.current_report.sha256}</code>],
      ...(verifiedPull ? [
        [translate('ui.billing_close_pull_observation_digest'), <code>{verifiedPull.observation_sha256}</code>],
      ] as const : []),
      ...(verifiedPull?.completion_sha256 ? [
        [translate('ui.billing_close_pull_completion_digest'), <code>{verifiedPull.completion_sha256}</code>],
      ] as const : []),
      ...(verifiedPull?.archive_sha256 ? [
        [translate('ui.billing_close_pull_archive_digest'), <code>{verifiedPull.archive_sha256}</code>],
      ] as const : []),
    ]} />
    {result.issue && <p>{issueText([result.issue])}</p>}
    {report && <ConsoleTable columns={[translate('ui.original_currency'), translate('ui.billing_close_expected_billed'),
      translate('ui.bill_amount'), translate('ui.billing_close_expected_effective'), translate('ui.amortized_costs'), translate('ui.result')]}
      rows={report.currencies.map((row) => ({ key: row.currency, cells: [
        row.currency, approved.get(row.currency)?.billed_cost, row.billed_cost, approved.get(row.currency)?.effective_cost,
        row.effective_cost, issueText(row.issues) || translate('ui.succeeded'),
      ] }))} />}
  </section>
}
