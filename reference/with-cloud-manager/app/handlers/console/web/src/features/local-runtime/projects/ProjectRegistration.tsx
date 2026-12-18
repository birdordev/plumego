import { useContext } from 'react'
import { GitRevision } from './GitRelease'
import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from '../delivery/api'
import { ConnectorPreflightPanel } from '../delivery/ConnectorPreflightPanel'
import { defineConnectorPreflight } from '../delivery/connector-preflight-api'
import { ProjectArtifactPicker } from './ProjectArtifactPicker'
import { projectRegistrationDraft, projectReleaseTargets, type ProjectReleaseTarget } from './release-schema'

const registrationPreflight = defineConnectorPreflight('project-release', projectReleaseTargets,
  (plan) => plan.kind === 'site-project-release' && plan.action === 'register' && Boolean(plan.manifest))

function registrationInput(form: FormData, target: ProjectReleaseTarget) {
  const upload = form.get('project_artifact_upload')
  const timeout = form.get('stop_timeout_seconds')
  if (target.registration?.artifact_intake && typeof upload !== 'string') {
    throw new Error(translate('project_artifact_intake.approved_required'))
  }
  return { registration: projectRegistrationDraft.parse({
    name: form.get('name'),
    version: form.get('version'),
    stop_timeout_seconds: typeof timeout === 'string' && timeout !== '' ? Number(timeout) : undefined,
    upload: typeof upload === 'string' ? JSON.parse(upload) : undefined,
    limits: { memory_mib: Number(form.get('memory_mib')), cpu_milli: Number(form.get('cpu_milli')) },
  }) }
}

function RegistrationFields({ connector, target, disabled }: { connector: string; target: ProjectReleaseTarget; disabled: boolean }) {
  const revision = useContext(GitRevision)
  const policy = target.registration
  if (!policy) return null
  return <fieldset disabled={disabled}>
    <legend>{translate('project_registration.draft')}</legend>
    <label>{translate('ui.name')}
      <input name="name" autoComplete="off" required maxLength={52} pattern={policy.name_prefix + '[a-z0-9](?:[a-z0-9\\-]*[a-z0-9])?'}
        defaultValue={policy.name_prefix} />
    </label>
    <label>{translate('pod.release_version')}
      <input name="version" defaultValue={revision?.commit} autoComplete="off" required maxLength={64} pattern={'[a-z0-9][a-z0-9._\\-]{0,63}'} />
    </label>
    <label>{translate('delivery.project_release_cpu_milli')}
      <input name="cpu_milli" type="number" required step={1} min={100} max={policy.limits.cpu_milli} defaultValue={policy.limits.cpu_milli} />
    </label>
    <label>{translate('ui.memory_mib')}
      <input name="memory_mib" type="number" required step={1} min={16} max={policy.limits.memory_mib} defaultValue={policy.limits.memory_mib} />
    </label>
    {policy.max_stop_timeout_seconds && <label>{translate('project_registration.stop_timeout_seconds')}
      <input name="stop_timeout_seconds" type="number" step={1} min={1} max={policy.max_stop_timeout_seconds}
        placeholder={target.stop_timeout_seconds?.toString()} />
      <small>{translate('project_registration.stop_timeout_optional')}</small>
    </label>}
    {policy.artifact_intake && <ProjectArtifactPicker connector={connector} intake={policy.artifact_intake} disabled={disabled} />}
    <p>{translate('project_registration.register_only')}</p>
  </fieldset>
}

export function ProjectRegistration({ connector, saved }: { connector: string; saved: (operation: LocalOperation) => void }) {
  const revision = useContext(GitRevision)
  return <ConnectorPreflightPanel connector={connector} saved={saved} api={registrationPreflight}
    include={(target) => target.action === 'register' && (!revision || Boolean(target.registration?.artifact_intake))} extraInput={registrationInput}
    fields={(target, disabled) => <RegistrationFields connector={connector} target={target} disabled={disabled} />}
    labels={{
      title: translate('project_registration.title'),
      empty: translate('project_registration.empty'),
      target: translate('project_registration.template'),
      prepare: translate('project_registration.prepare'),
      waiting: translate('project_registration.waiting'),
      ineligible: translate('project_registration.ineligible'),
      unavailable: translate('delivery.project_release_unavailable'),
    }}
    option={(target) => target.name + ' · ' + target.version + ' · ' + target.registration?.name_prefix} />
}
