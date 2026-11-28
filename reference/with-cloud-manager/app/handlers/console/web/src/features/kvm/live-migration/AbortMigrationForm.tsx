import { translate } from '../../../shared/i18n/runtime'
import { useCallback, type FormEvent } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { setDetailNotice } from '../../../shared/detail/store'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import { readHost } from '../api'
import { evidenceSchema } from '../schema'
import { abortMigration } from './api'
import type { Migration } from './schema'

type Props = {
  item: Migration; sitePath: string; target: string; stamp: number; signal: AbortSignal
  cancel: () => void; onSaved: (updated: Migration) => void
}

export function AbortMigrationForm({ item, sitePath, target, stamp, signal, cancel, onSaved }: Props) {
  const { busy, run } = useDetailAction(stamp)
  const readHosts = useCallback((path: string, requestSignal: AbortSignal) => Promise.all([
    readHost(path + '/' + encodeURIComponent(item.source_host), requestSignal),
    readHost(path + '/' + encodeURIComponent(item.target_host), requestSignal),
  ]), [item.source_host, item.target_host])
  const result = useResourceRead(sitePath + '/hosts', readHosts, signal)
  const isolated = result.state === 'ready' && result.data[0].fence_state === 'fenced' &&
    result.data[0].generation > item.source_generation && result.data[1].fence_state === 'fenced' &&
    result.data[1].generation > item.target_generation

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!isolated) return
    const evidence = evidenceSchema.safeParse(new FormData(event.currentTarget).get('evidence'))
    if (!evidence.success) {
      setDetailNotice(stamp, translate('ui.please_enter_64_bit_lowercase_sha_256_summary'), true)
      return
    }
    void run(() => abortMigration(target, evidence.data, item.revision, signal), onSaved)
  }

  return <section aria-label={translate('ui.end_real_time_migration')}>
    {result.state === 'loading' && <p role="status">{translate('ui.checking_fencing_generations_on_both_hosts')}</p>}
    {result.state === 'error' && <p role="alert" className="notice" data-error="true">{requestErrorMessage(result.error)}</p>}
    {result.state === 'ready' && !isolated && <p role="status">{translate('ui.you_can_stop_the_migration_only_after_both_hosts_confirm_their_ne')}</p>}
    {isolated ? <form className="catalog-form" onSubmit={submit}>
      <p>{translate('ui.on_site_evidence_must_confirm_that_migration_has_ended_and_the_ta')}</p>
      <fieldset className="detail-form-fields" disabled={busy}>
        <label>{translate('ui.on_site_evidence_sha_256')}<input name="evidence" required maxLength={64} pattern="[a-f0-9]{64}" /></label>
        <label><input type="checkbox" required />{(' ' + translate('ui.i_ve_checked_both_sides_of_the_quarantine_and_target_clearance_ev'))}</label>
        <div className="row-actions">
          <button type="submit" className="primary">{translate('ui.confirm_termination_of_relocation')}</button>
          <button type="button" onClick={cancel}>{translate('ui.cancel')}</button>
        </div>
      </fieldset>
    </form> : <button type="button" onClick={cancel}>{translate('ui.return_migration_notifications')}</button>}
  </section>
}
