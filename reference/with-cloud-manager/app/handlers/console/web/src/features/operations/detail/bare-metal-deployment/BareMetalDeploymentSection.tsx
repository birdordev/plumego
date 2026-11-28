import { translate } from '../../../../shared/i18n/runtime'
import type { OperationDetail } from '../schema'
import { DeploymentRegistration } from './DeploymentRegistration'
import { DeploymentSummary } from './DeploymentSummary'

type Props = { operation: OperationDetail; project: string; stamp: number; reload: () => void }

export function BareMetalDeploymentSection({ operation, project, stamp, reload }: Props) {
  const view = operation.bare_metal_deployment
  if (!view) return null

  return <section aria-label={translate('ui.naked_metal_deployment')}>
    <h3>{translate('ui.naked_metal_deployment')}</h3>
    {view.deployment ? <>
      <DeploymentSummary deployment={view.deployment} bootStatus={operation.status} />
      <button type="button" onClick={reload}>{translate('ui.refresh_deployment_status')}</button>
    </> : <DeploymentRegistration project={project} stage={view.stage_operation} boot={operation.id}
      stamp={stamp} reload={reload} />}
  </section>
}
