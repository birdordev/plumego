import { translate } from '@/shared/i18n/runtime'
import { projectResourceLimits, type ProjectReleaseTarget } from './release-schema'

export function projectReleaseLimitInput(form: FormData, target: ProjectReleaseTarget) {
  if (!target.editable_limits || target.action !== 'deploy') return {}
  const limits = projectResourceLimits.parse({
    memory_mib: Number(form.get('memory_mib')),
    cpu_milli: Number(form.get('cpu_milli')),
  })
  return limits.memory_mib === target.memory_mib && limits.cpu_milli === target.cpu_milli ? {} : { limits }
}

export function ProjectReleaseLimits({ target, disabled }: { target: ProjectReleaseTarget; disabled: boolean }) {
  const ceiling = target.editable_limits
  if (!ceiling || target.action !== 'deploy') return null
  return <fieldset disabled={disabled}>
    <legend>{translate('delivery.project_release_limits')}</legend>
    <label>
      {translate('delivery.project_release_cpu_milli')}
      <input name="cpu_milli" type="number" required step={1} min={100} max={ceiling.cpu_milli} defaultValue={target.cpu_milli} />
    </label>
    <label>
      {translate('ui.memory_mib')}
      <input name="memory_mib" type="number" required step={1} min={16} max={ceiling.memory_mib} defaultValue={target.memory_mib} />
    </label>
  </fieldset>
}
