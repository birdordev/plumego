import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { releaseDifferences, type SuccessfulRelease, type ReleaseField } from './release-comparison'

function fieldLabels(): Record<ReleaseField, string> {
  return {
    version: translate('pod.release_version'),
    host: translate('delivery.compare_host'),
    runtime: translate('delivery.project_runtime'),
    artifact: translate('delivery.artifact_digest'),
    fragment: translate('delivery.project_unit_digest'),
    cpu: translate('delivery.project_release_cpu_milli'),
    memory: translate('delivery.compare_memory'),
    timeout: translate('project_registration.stop_timeout_seconds'),
    readiness: translate('delivery.project_release_readiness'),
  }
}

function fieldValue({ values }: SuccessfulRelease, field: ReleaseField) {
  if (field === 'readiness') {
    if (values.readiness === 'versioned') return translate('delivery.project_release_versioned_readiness')
    return values.readiness === 'http' ? translate('delivery.project_release_http_readiness')
      : translate('delivery.project_release_process_readiness')
  }
  if (field === 'host' || field === 'artifact' || field === 'fragment') {
    return <code style={{ overflowWrap: 'anywhere' }}>{values[field]}</code>
  }
  return values[field] ?? '—'
}

export function ReleaseComparison({ base, candidate, clear }: {
  base: SuccessfulRelease; candidate?: SuccessfulRelease; clear: () => void;
}) {
  const labels = fieldLabels()
  const fields = candidate && releaseDifferences(base, candidate)
  return <section aria-live="polite">
    <h4>{translate('delivery.compare_title')}</h4>
    <p>{translate('delivery.compare_from')} · {base.values.version} · <code>{base.id}</code></p>
    {candidate && fields ? <>
      <p>{translate('delivery.compare_to')} · {candidate.values.version} · <code>{candidate.id}</code></p>
      {fields.length ? <ConsoleTable columns={[
        translate('delivery.compare_field'), translate('delivery.compare_from'), translate('delivery.compare_to'),
      ]} rows={fields.map((field) => ({
        key: field, cells: [labels[field], fieldValue(base, field), fieldValue(candidate, field)],
      }))} /> : <p>{translate('delivery.compare_equal')}</p>}
    </> : <p>{translate('delivery.compare_hint')}</p>}
    <button type="button" onClick={clear}>{translate('delivery.compare_clear')}</button>
  </section>
}
