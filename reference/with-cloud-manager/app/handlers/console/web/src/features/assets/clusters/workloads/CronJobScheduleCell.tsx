import { translate } from '../../../../shared/i18n/runtime'
import { timestamp } from '../../../../shared/display/time'
import type { Workload } from './schema'

const concurrencyLabels = {
  Allow: translate('kubernetes.cronjobs.allow'),
  Forbid: translate('kubernetes.cronjobs.forbid'),
  Replace: translate('kubernetes.cronjobs.replace'),
}

export const cronJobRunLabels = {
  unobserved: translate('kubernetes.cronjobs.unobserved'),
  observed: translate('kubernetes.cronjobs.observed'),
  complete: translate('ui.kubernetes_job_complete'),
  failed: translate('ui.kubernetes_job_failed'),
  ambiguous: translate('kubernetes.cronjobs.ambiguous'),
}

export function CronJobScheduleCell({ cron }: { cron: NonNullable<Workload['cron_job']> }) {
  return (
    <details>
      <summary><code>{cron.schedule}</code></summary>
      <dl>
        <dt>{translate('kubernetes.cronjobs.time_zone')}</dt>
        <dd>{cron.time_zone ?? translate('kubernetes.cronjobs.controller_default')}</dd>
        {cron.concurrency_policy && <>
          <dt>{translate('kubernetes.cronjobs.concurrency')}</dt>
          <dd>{concurrencyLabels[cron.concurrency_policy]}</dd>
        </>}
        {cron.starting_deadline_seconds !== undefined && <>
          <dt>{translate('kubernetes.cronjobs.startup_deadline')}</dt>
          <dd>{cron.starting_deadline_seconds}</dd>
        </>}
        <dt>{translate('kubernetes.cronjobs.last_scheduled')}</dt>
        <dd>{timestamp(cron.last_scheduled_at)}</dd>
        <dt>{translate('kubernetes.cronjobs.last_successful')}</dt>
        <dd>{timestamp(cron.last_successful_at)}</dd>
        {cron.latest_run?.job_uid && <>
          <dt>{translate('kubernetes.cronjobs.latest_job')}</dt>
          <dd>{cron.latest_run.job_uid}</dd>
        </>}
      </dl>
    </details>
  )
}
