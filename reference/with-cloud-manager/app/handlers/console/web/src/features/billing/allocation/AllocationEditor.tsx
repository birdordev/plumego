import { translate } from '../../../shared/i18n/runtime'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '../../../shared/api/requests'
import { DetailFields } from '../../../shared/components/DetailFields'
import { formText } from '../../../shared/detail/form-values'
import { AllocationResult, AllocationTotals } from './AllocationResult'
import { previewAllocation, publishAllocation } from './api'
import { allocationWriteQuerySchema, type Allocation, type AllocationPreview, type AllocationWriteQuery } from './schema'
import './styles.css'

type ReviewedPolicy = { key: AllocationWriteQuery; body: string; result: AllocationPreview }

const policyExample = '{"default":[{"center":"platform","weight":10000}]}'

export function AllocationEditor({ base }: { base: string }) {
  const active = useRef<AbortController>(undefined)
  const [reviewed, setReviewed] = useState<ReviewedPolicy>()
  const [published, setPublished] = useState<Allocation>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => () => active.current?.abort(), [])

  function clearResult() {
    setReviewed(undefined)
    setPublished(undefined)
    setError('')
  }

  async function run(action: (signal: AbortSignal) => Promise<void>) {
    if (active.current) return
    const controller = new AbortController()
    active.current = controller
    setBusy(true)
    setError('')
    try {
      await action(controller.signal)
    } catch (cause) {
      if (controller.signal.aborted) return
      if (cause instanceof ConsoleRequestError && cause.status === 412) {
        setReviewed(undefined)
        setError(translate('ui.the_billing_distribution_version_or_rules_have_been_changed'))
      } else {
        setError(requestErrorMessage(cause))
      }
    } finally {
      if (active.current === controller) {
        active.current = undefined
        if (!controller.signal.aborted) setBusy(false)
      }
    }
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    clearResult()
    const form = new FormData(event.currentTarget)
    const key = allocationWriteQuerySchema.safeParse({
      account: formText(form, 'account'), period: formText(form, 'period'), source: formText(form, 'source'),
      revision: formText(form, 'revision'),
    })
    const body = formText(form, 'policy')
    if (!key.success || !body) {
      setError(translate('ui.please_complete_the_account_the_period_the_exact_billing_version'))
      return
    }
    void run(async (signal) => {
      const result = await previewAllocation(base, key.data, body, signal)
      if (!signal.aborted) setReviewed({ key: key.data, body, result })
    })
  }

  function publish() {
    if (!reviewed) return
    void run(async (signal) => {
      const receipt = await publishAllocation(base, reviewed.key, reviewed.body, reviewed.result, signal)
      if (!signal.aborted) {
        setPublished(receipt)
        setReviewed(undefined)
      }
    })
  }

  return <>
    <form onChange={clearResult} onSubmit={submit}>
      <fieldset className="panel allocation-editor" disabled={busy}>
        <div className="filters">
          <label>{translate('ui.preview_cloud_accounts')}<input name="account" maxLength={128} required /></label>
          <label>{translate('ui.synchronising_folder_5e5f656f')}<input name="period" type="month" required /></label>
          <label>{translate('ui.preview_of_billing_sources')}<select name="source"><option value="native">{translate('ui.vendor_s_bills')}</option><option value="focus-1.0">{translate('ui.focus_billing_source')}</option></select></label>
          <label>{translate('ui.preview_of_billing_version')}<input name="revision" inputMode="numeric" pattern="[1-9][0-9]{0,18}" required /></label>
        </div>
        <label>{translate('ui.rules_of_assessment_json')}<textarea name="policy" rows={6} maxLength={65536}
          placeholder={policyExample} required /></label>
        <button type="submit" className="primary">{translate('ui.preview_share')}</button>
      </fieldset>
    </form>
    {busy ? <p role="status">{translate('ui.processing_assessment')}</p> : null}
    {error ? <p role="alert" className="notice" data-error="true">{error}</p> : null}
    {reviewed ? <section aria-label={translate('ui.share_preview')}>
      <DetailFields fields={[
        [translate('ui.bill_version'), reviewed.result.report_current ? translate('ui.billing_current_revision', reviewed.result.report_revision_text) : translate('ui.billing_historical_revision', reviewed.result.report_revision_text)],
        [translate('ui.current_distribution_version'), reviewed.result.current_revision_text],
        [translate('ui.rule_sha_256'), <code>{reviewed.result.policy_sha256}</code>],
        [translate('ui.bill_lines'), reviewed.result.source_rows],
        [translate('ui.number_of_rows_that_cannot_match_labels'), reviewed.result.invalid_tag_rows],
      ]} />
      <AllocationTotals totals={reviewed.result.totals} />
      <button type="button" className="primary" disabled={busy} onClick={publish}>
        {reviewed.result.matching_revision_text ? translate('ui.get_original_release_reply') : translate('ui.issue_this_assessment')}
      </button>
    </section> : null}
    {published ? <section aria-label={translate('ui.assessment_issue_notification')}><p role="status">{translate('ui.assessments_have_been_confirmed')}</p><AllocationResult value={published} /></section> : null}
  </>
}
